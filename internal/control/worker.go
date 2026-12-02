package control

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	temporalworker "go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// Serve runs the original credential-free fixture poller.
func (c *Controller) Serve(ctx context.Context) error {
	if c.enrollment.Worker != nil || c.enrollment.Delivery != nil {
		return contracts.Reject(contracts.CodeInvalid, "worker-bound enrollment requires operator worker configuration")
	}
	return c.serve(ctx, activities.ProcessFixture{}, activities.Delivery{})
}

// ServeWithWorker independently checks the registered configuration. Task
// payloads and queued actions cannot select a supervisor or new generation.
func (c *Controller) ServeWithWorker(ctx context.Context, cfg lima.WorkerConfig) error {
	e := c.enrollment
	if err := cfg.Validate(); err != nil {
		return err
	}
	if e.Worker == nil || cfg.NativeProfileSHA256 != "" || (cfg.SyntheticGateway || cfg.ReviewedGateway) {
		return contracts.Reject(contracts.CodeConflict, "managed fixture requires an enrolled deterministic worker")
	}
	if err := lima.SeparateStateRoots(cfg.StateRoot, e.EvidenceRoot); err != nil {
		return err
	}
	if err := lima.SeparateStateRoots(cfg.StateRoot, e.RepositoryPath); err != nil {
		return err
	}
	if err := worker.ValidateCapacitySelection(cfg.StateRoot, cfg.CapacitySHA256); err != nil {
		return err
	}
	id, err := worker.JournalID(cfg.StateRoot)
	if err != nil {
		return err
	}
	runner := cfg.Runner()
	probe, cancel := context.WithTimeout(ctx, 15*time.Second)
	identity, err := runner.Identity(probe)
	cancel()
	if err != nil {
		return err
	}
	target := contracts.WorkerTarget{RunnerID: identity.RunnerID, BootID: identity.BootID, JournalID: id, CapacitySHA256: cfg.CapacitySHA256}
	if target != *e.Worker {
		return contracts.Reject(contracts.CodeConflict, "current runner, boot, journal or capacity differs from the enrolled worker")
	}
	return c.serve(ctx, activities.ProcessFixture{
		Worker: worker.Service{Root: cfg.StateRoot, Runner: runner, CapacitySHA256: cfg.CapacitySHA256}, Target: &target, Scope: e.Scope, TaskQueue: e.TaskQueue,
		JournalID: func() (string, error) { return worker.JournalID(cfg.StateRoot) },
	}, activities.Delivery{})
}

// ServeDelivery registers only the operator-enrolled delivery runner on its
// dedicated queue. Its configuration digest is independent of task inputs.
func (c *Controller) ServeDelivery(ctx context.Context, configSHA256 string, runner activities.DeliveryRunner) error {
	e := c.enrollment
	if e.Delivery == nil || e.Delivery.ConfigSHA256 != configSHA256 || runner == nil {
		return contracts.Reject(contracts.CodeConflict, "delivery runner differs from enrolled configuration")
	}
	return c.serve(ctx, activities.ProcessFixture{}, activities.Delivery{
		Runner: runner, Scope: e.Scope, BaseRevision: e.BaseRevision, ConfigSHA256: configSHA256,
	})
}

func (c *Controller) serve(ctx context.Context, process activities.ProcessFixture, delivery activities.Delivery) error {
	w := temporalworker.New(c.client, c.enrollment.TaskQueue, temporalworker.Options{
		WorkerStopTimeout:                      5 * time.Second,
		MaxConcurrentActivityExecutionSize:     4,
		MaxConcurrentWorkflowTaskExecutionSize: 4,
	})
	w.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	w.RegisterWorkflowWithOptions(workflows.Fixture, workflow.RegisterOptions{Name: workflows.FixtureWorkflow})
	a := activities.Activities{Store: evidence.Store{Root: c.enrollment.EvidenceRoot}, EvidenceRoot: c.enrollment.EvidenceRoot}
	w.RegisterActivityWithOptions(a.WriteEvidence, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	if process.Worker != nil {
		w.RegisterWorkflowWithOptions(workflows.ProcessFixture, workflow.RegisterOptions{Name: workflows.ProcessFixtureWorkflow})
		w.RegisterActivityWithOptions(process.Start, activity.RegisterOptions{Name: workflows.StartProcessActivity})
		w.RegisterActivityWithOptions(process.Observe, activity.RegisterOptions{Name: workflows.ObserveProcessActivity})
		w.RegisterActivityWithOptions(process.Stop, activity.RegisterOptions{Name: workflows.StopProcessActivity})
	}
	if delivery.Runner != nil {
		w.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
		w.RegisterActivityWithOptions(delivery.Advance, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	}
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()
	<-ctx.Done()
	return nil
}
