package control

import (
	"context"
	"path/filepath"
	"sync"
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

// VerifyServing confirms installed workers use the original, active bootstrap
// receipt and its history before registering any task poll.
func (c *Controller) VerifyServing(ctx context.Context) error {
	if c.installation == nil {
		return nil
	}
	path := filepath.Join(c.enrollment.EvidenceRoot, "enrollments", c.enrollment.WorkflowID()+".json")
	receipt, err := LoadReceipt(path)
	if err != nil {
		return unavailableOwnership()
	}
	return c.VerifyOperatorReceipt(ctx, receipt)
}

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
	if e.Worker == nil || cfg.NativeProfileSHA256 != "" || (cfg.SyntheticGateway || cfg.ReviewedGateway || cfg.PublicTaskGateway || cfg.FundedPublicTaskGateway) {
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
		Worker: worker.Service{Root: cfg.StateRoot, Runner: runner, CapacitySHA256: cfg.CapacitySHA256}, Target: &target, Scope: e.Scope, TaskQueue: c.taskQueue(),
		JournalID: func() (string, error) { return worker.JournalID(cfg.StateRoot) },
	}, activities.Delivery{})
}

// ServeDelivery registers only the operator-enrolled delivery runner on its
// dedicated queue. Its configuration digest is independent of task inputs.
func (c *Controller) ServeDelivery(ctx context.Context, configSHA256 string, runner activities.DeliveryRunner) error {
	return c.serveDelivery(ctx, configSHA256, runner, nil)
}

func (c *Controller) serveDelivery(ctx context.Context, configSHA256 string, runner activities.DeliveryRunner, handoff activities.ServiceHandoff) error {
	e := c.enrollment
	if e.Delivery == nil || e.Delivery.ConfigSHA256 != configSHA256 || runner == nil {
		return contracts.Reject(contracts.CodeConflict, "delivery runner differs from enrolled configuration")
	}
	return c.serve(ctx, activities.ProcessFixture{}, activities.Delivery{
		Runner: runner, Handoff: handoff, Scope: e.Scope, BaseRevision: e.BaseRevision, ConfigSHA256: configSHA256,
		File: e.Delivery.File, TaskSHA256: e.Delivery.TaskSHA256,
	})
}

func (c *Controller) serve(ctx context.Context, process activities.ProcessFixture, delivery activities.Delivery) error {
	var drain *activityDrain
	if c.installation.GenerationSHA256() != "" {
		drain = &activityDrain{}
		defer func() {
			drain.stop()
			drain.running.Wait()
		}()
	}
	w := temporalworker.New(c.client, c.taskQueue(), temporalworker.Options{
		WorkerStopTimeout:                      5 * time.Second,
		MaxConcurrentActivityExecutionSize:     4,
		MaxConcurrentWorkflowTaskExecutionSize: 4,
	})
	w.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	w.RegisterWorkflowWithOptions(workflows.Fixture, workflow.RegisterOptions{Name: workflows.FixtureWorkflow})
	a := activities.Activities{Handoff: delivery.Handoff, Store: evidence.Store{Root: c.enrollment.EvidenceRoot}, EvidenceRoot: c.enrollment.EvidenceRoot}
	w.RegisterActivityWithOptions(drainedActivity(drain, ownedActivity(c, a.WriteEvidence)), activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	if process.Worker != nil {
		w.RegisterWorkflowWithOptions(workflows.ProcessFixture, workflow.RegisterOptions{Name: workflows.ProcessFixtureWorkflow})
		w.RegisterActivityWithOptions(drainedActivity(drain, ownedActivity(c, process.Start)), activity.RegisterOptions{Name: workflows.StartProcessActivity})
		w.RegisterActivityWithOptions(drainedActivity(drain, process.Observe), activity.RegisterOptions{Name: workflows.ObserveProcessActivity})
		w.RegisterActivityWithOptions(drainedActivity(drain, process.Stop), activity.RegisterOptions{Name: workflows.StopProcessActivity})
	}
	if delivery.Runner != nil {
		w.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
		w.RegisterActivityWithOptions(drainedActivity(drain, ownedActivity(c, delivery.Advance)), activity.RegisterOptions{Name: workflows.DeliveryActivity})
	}
	if err := w.Start(); err != nil {
		return err
	}
	<-ctx.Done()
	w.Stop()
	return nil
}

// The SDK bounds Stop independently of activity completion. Track callbacks
// so an installed daemon keeps its release pin until any effects have returned.
type activityDrain struct {
	mu      sync.Mutex
	stopped bool
	running sync.WaitGroup
}

func (d *activityDrain) stop() {
	d.mu.Lock()
	d.stopped = true
	d.mu.Unlock()
}

func drainedActivity[I, O any](d *activityDrain, run func(context.Context, I) (O, error)) func(context.Context, I) (O, error) {
	if d == nil {
		return run
	}
	return func(ctx context.Context, input I) (O, error) {
		d.mu.Lock()
		if d.stopped {
			d.mu.Unlock()
			var none O
			// A callback that enters after SDK Stop has no result. Temporal
			// retains control of the task's existing timeout and retry policy.
			return none, activity.ErrResultPending
		}
		d.running.Add(1)
		d.mu.Unlock()
		defer d.running.Done()
		return run(ctx, input)
	}
}

// Guard fresh activities at dispatch time in case registry state disappears
// after the installed poller starts. Observing and stopping a known process
// remain usable by its already admitted workflow.
func ownedActivity[I, O any](c *Controller, run func(context.Context, I) (O, error)) func(context.Context, I) (O, error) {
	if c.installation == nil {
		return run
	}
	return func(ctx context.Context, input I) (O, error) {
		if err := c.requireOwnership(ctx); err != nil {
			var none O
			return none, err
		}
		return run(ctx, input)
	}
}
