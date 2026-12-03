package control

import (
	"context"
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/temporal"
)

func (c *Controller) readDelivery(ctx context.Context, input contracts.FixtureInput, a *contracts.Admission) error {
	if a.Delivery != nil {
		return a.Delivery.Validate(input, a.Run)
	}
	if a.State == "UNKNOWN" {
		return nil
	}
	value, err := c.client.QueryWorkflow(ctx, a.Run.WorkflowID, a.Run.RunID, workflows.DeliveryStatusQuery)
	if err != nil {
		return lineageError(err)
	}
	var progress contracts.DeliveryProgress
	if err := value.Get(&progress); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "invalid delivery progress readback", err)
	}
	if err := progress.Validate(input, a.Run); err != nil {
		return err
	}
	a.Delivery, a.State = &progress, progress.State
	return nil
}

// DecideDelivery is available to the trusted operator boundary. The child
// independently validates current candidate and review evidence before recording.
func (c *Controller) DecideDelivery(ctx context.Context, enrollment contracts.EnrollmentReceipt,
	manifest contracts.Manifest, decision contracts.DeliveryDecision) (contracts.DeliveryDecision, error) {
	if !manifest.DeliverCandidate || decision.Validate() != nil {
		return contracts.DeliveryDecision{}, contracts.Reject(contracts.CodeInvalid, "invalid delivery decision")
	}
	if err := c.checkDeliveryDecisionMode(decision); err != nil {
		return contracts.DeliveryDecision{}, err
	}
	a, err := c.Status(ctx, enrollment, manifest)
	if err != nil {
		return contracts.DeliveryDecision{}, err
	}
	if a.Run.RunID == "" || decision.Run != a.Run || decision.RequestSHA256 != a.RequestDigest {
		return contracts.DeliveryDecision{}, contracts.Reject(contracts.CodeConflict, "delivery decision differs from the admitted run")
	}
	// Include the complete content digest so two distinct payloads that reuse
	// an operator decision ID reach the child validator instead of SDK dedupe.
	digest, _ := contracts.Digest(decision)
	handle, err := c.client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{
		UpdateID: digest, WorkflowID: a.Run.WorkflowID, RunID: a.Run.RunID,
		UpdateName: workflows.DeliveryDecisionUpdate, WaitForStage: client.WorkflowUpdateStageCompleted, Args: []any{decision},
	})
	if err != nil {
		return contracts.DeliveryDecision{}, deliveryDecisionError(err)
	}
	var accepted contracts.DeliveryDecision
	if err := handle.Get(ctx, &accepted); err != nil {
		return contracts.DeliveryDecision{}, deliveryDecisionError(err)
	}
	if accepted != decision {
		return contracts.DeliveryDecision{}, contracts.Reject(contracts.CodeConflict, "decision readback differs from the requested content")
	}
	return accepted, nil
}

func (c *Controller) checkDeliveryDecisionMode(decision contracts.DeliveryDecision) error {
	if decision.Action == contracts.DeliveryRepair && c.enrollment.Delivery != nil && c.enrollment.Delivery.FundedPublicTask {
		return contracts.Reject(contracts.CodeConflict, "funded public task admits only its initial delivery attempt")
	}
	return nil
}

func deliveryDecisionError(err error) error {
	var app *temporal.ApplicationError
	if errors.As(err, &app) {
		return contracts.Reject(app.Type(), app.Message())
	}
	return lineageError(err)
}

// SignalDelivery targets an exact enrolled run. The signal does not certify
// stop or recovery, which require a terminal stage receipt.
func (c *Controller) SignalDelivery(ctx context.Context, enrollment contracts.EnrollmentReceipt,
	manifest contracts.Manifest, action string) (contracts.Admission, error) {
	return c.signalDelivery(ctx, enrollment, manifest, "", action)
}

func (c *Controller) SignalOperatorDelivery(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID, action string) (contracts.Admission, error) {
	if runID == "" {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "missing expected delivery child")
	}
	return c.signalDelivery(ctx, r, m, runID, action)
}

func (c *Controller) signalDelivery(ctx context.Context, enrollment contracts.EnrollmentReceipt, manifest contracts.Manifest, runID, action string) (contracts.Admission, error) {
	if !manifest.DeliverCandidate || action != contracts.DeliveryCancel && action != contracts.DeliveryReconcile {
		return contracts.Admission{}, contracts.Reject(contracts.CodeInvalid, "invalid delivery control action")
	}
	a, err := c.Status(ctx, enrollment, manifest)
	if err != nil {
		return a, err
	}
	if runID != "" && runID != a.Run.RunID {
		return a, contracts.Reject(contracts.CodeConflict, "delivery control differs from the expected child")
	}
	switch a.State {
	case "SUCCEEDED", "FAILED", "STOPPED":
		return a, nil
	}
	if a.Run.RunID == "" {
		return a, contracts.Reject(contracts.CodeMissingLineage, "delivery control requires the pinned child")
	}
	if err := c.client.SignalWorkflow(ctx, a.Run.WorkflowID, a.Run.RunID, workflows.DeliveryControlSignal,
		contracts.DeliveryControl{RequestSHA256: a.RequestDigest, Action: action}); err != nil {
		return a, lineageError(err)
	}
	return c.Status(ctx, enrollment, manifest)
}
