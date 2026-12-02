package control

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/activities"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
)

// Serve runs only the deterministic fixture. It has no model or target-write
// credentials; the same trusted operator owns its loopback Temporal service.
func (c *Controller) Serve(ctx context.Context) error {
	w := worker.New(c.client, c.enrollment.TaskQueue, worker.Options{
		WorkerStopTimeout:                      5 * time.Second,
		MaxConcurrentActivityExecutionSize:     4,
		MaxConcurrentWorkflowTaskExecutionSize: 4,
	})
	w.RegisterWorkflowWithOptions(workflows.Admission, workflow.RegisterOptions{Name: workflows.AdmissionWorkflow})
	w.RegisterWorkflowWithOptions(workflows.Fixture, workflow.RegisterOptions{Name: workflows.FixtureWorkflow})
	a := activities.Activities{Store: evidence.Store{Root: c.enrollment.EvidenceRoot}, EvidenceRoot: c.enrollment.EvidenceRoot}
	w.RegisterActivityWithOptions(a.WriteEvidence, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	if err := w.Start(); err != nil {
		return err
	}
	defer w.Stop()
	<-ctx.Done()
	return nil
}
