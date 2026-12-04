package control

import (
	"context"
	"errors"
	"reflect"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/serviceerror"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/temporal"
)

func (c *Controller) readDelivery(ctx context.Context, input contracts.FixtureInput, a *contracts.Admission) error {
	if a.Delivery != nil {
		return a.Delivery.Validate(input, a.Run)
	}
	// The admission verified this child's pre-start failure. That child has
	// no progress query or stage receipts to corroborate.
	if a.State == "UNKNOWN" || (input.DraftRepair != nil && a.State == "FAILED" && a.Reason == workflows.DraftRepairExpiredReason) {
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
	a, err := c.OperatorStatus(ctx, enrollment, manifest, decision.Run.RunID)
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
		return contracts.DeliveryDecision{}, c.classifyDeliveryUpdateError(ctx, enrollment, manifest, a, err)
	}
	var accepted contracts.DeliveryDecision
	if err := handle.Get(ctx, &accepted); err != nil {
		return contracts.DeliveryDecision{}, c.classifyDeliveryUpdateError(ctx, enrollment, manifest, a, err)
	}
	if accepted != decision {
		return contracts.DeliveryDecision{}, contracts.Reject(contracts.CodeConflict, "decision readback differs from the requested content")
	}
	return accepted, nil
}

func (c *Controller) classifyDeliveryUpdateError(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest,
	a contracts.Admission, updateErr error) error {
	var app *temporal.ApplicationError
	var missing *serviceerror.NotFound
	if errors.As(updateErr, &app) || !errors.As(updateErr, &missing) {
		return deliveryDecisionError(updateErr)
	}
	// Temporal returns NotFound for a new update on a closed workflow as well
	// as for missing history. Let accepted retries return via the update ID,
	// and read the exact histories because the child may have closed since Status.
	unconfirmed := func(err error) error {
		return contracts.WithCause(contracts.CodeUnknown, "cannot confirm delivery completion after the decision update", err)
	}
	if err := ctx.Err(); err != nil {
		return unconfirmed(err)
	}
	parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
	result, err := c.completedChildResult(ctx, parent, a.Run)
	if err != nil {
		if errors.As(err, &missing) {
			return err
		}
		return unconfirmed(err)
	}
	var completed contracts.DeliveryResult
	input := contracts.FixtureInput{Enrollment: c.enrollment, Manifest: m, RequestDigest: a.RequestDigest,
		InstallationID: c.installationID(), Admission: &parent, DraftRepair: a.DraftRepair}
	if err := converter.GetDefaultDataConverter().FromPayloads(result, &completed); err != nil || completed.Evidence == nil ||
		completed.Evidence.Size <= 0 || !contracts.IsDigest(completed.Evidence.SHA256) ||
		completed.Progress.State != "SUCCEEDED" || completed.Progress.Validate(input, a.Run) != nil {
		return unconfirmed(err)
	}
	if a.State == "SUCCEEDED" && (a.Artifact == nil || a.Delivery == nil ||
		*completed.Evidence != *a.Artifact || !reflect.DeepEqual(completed.Progress, *a.Delivery)) {
		return unconfirmed(nil)
	}
	return contracts.WithCause(contracts.CodeConflict, contracts.ErrDeliveryHandoffComplete.Error(), contracts.ErrDeliveryHandoffComplete)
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
	status := func() (contracts.Admission, error) {
		if runID != "" {
			return c.OperatorStatus(ctx, enrollment, manifest, runID)
		}
		return c.Status(ctx, enrollment, manifest)
	}
	a, err := status()
	if err != nil {
		return a, err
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
	return status()
}
