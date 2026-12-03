package workflows

import (
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	DraftRepairUpdate           = "draft-repair"
	DraftRepairStatusQuery      = "draft-repair-status"
	DraftRepairUnreservedReason = "original delivery has no draft repair reservation"
	DraftRepairExpiredReason    = "draft repair expired before child start"
)

func registerDraftRepair(ctx workflow.Context, in EnrollmentInput, lookup func(contracts.Manifest) (contracts.Admission, error),
	repairs map[contracts.RunRef]*contracts.Admission, inFlight *int) error {
	if err := workflow.SetQueryHandler(ctx, DraftRepairStatusQuery, func(m contracts.Manifest, original contracts.RunRef) (StatusResult, error) {
		indexed, err := lookup(m)
		if err != nil || indexed.Run != original {
			return StatusResult{Error: contracts.Reject(contracts.CodeMissingLineage, "draft repair requires an exact original delivery run")}, nil
		}
		if r := repairs[original]; r != nil {
			return StatusResult{Admission: *r}, nil
		}
		return StatusResult{Error: contracts.Reject(contracts.CodeMissingLineage, DraftRepairUnreservedReason)}, nil
	}); err != nil {
		return err
	}
	validate := func(req contracts.DraftRepairRequest) error {
		repair := req.Repair
		original, err := lookup(req.Manifest)
		if err != nil {
			return err
		}
		if err := repair.ValidateInput(in.Enrollment, req.Manifest, original.RequestDigest); err != nil {
			return rejected(err)
		}
		if err := repair.CheckOriginal(original); err != nil {
			return rejected(err)
		}
		if prior := repairs[repair.OriginalRun]; prior != nil {
			if !prior.DraftRepair.SameDecision(repair) {
				return rejected(contracts.Reject(contracts.CodeConflict, "original delivery already reserved a different draft repair"))
			}
			return nil
		}
		now := workflow.Now(ctx)
		if now.Before(repair.AuthorizedAt) || !now.Before(repair.Deadline) || !now.Before(in.Enrollment.ExpiresAt) {
			return rejected(contracts.Reject(contracts.CodeExpired, "draft repair approval is outside its dispatch window"))
		}
		if in.InstallationID == "" {
			return rejected(contracts.Reject(contracts.CodeConflict, "draft repair requires an installed owner route"))
		}
		return nil
	}
	start := func(ctx workflow.Context, req contracts.DraftRepairRequest) (contracts.Admission, error) {
		if err := validate(req); err != nil {
			return contracts.Admission{}, err
		}
		repair := req.Repair
		if prior := repairs[repair.OriginalRun]; prior != nil {
			if err := workflow.Await(ctx, func() bool { return prior.State != "ADMITTED" }); err != nil {
				return contracts.Admission{}, err
			}
			return *prior, nil
		}
		m := req.Manifest
		r := &contracts.Admission{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: m.EpochID,
			TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: repair.OriginalRequestSHA256,
			AttemptID: contracts.DeliveryAttemptID, State: "ADMITTED", Run: contracts.RunRef{WorkflowID: repair.WorkflowID()}, DraftRepair: &repair}
		repairs[repair.OriginalRun] = r
		(*inFlight)++
		parent := workflow.GetInfo(ctx).WorkflowExecution
		input := contracts.FixtureInput{Enrollment: in.Enrollment, Manifest: m, RequestDigest: r.RequestDigest,
			Admission: &contracts.RunRef{WorkflowID: parent.ID, RunID: parent.RunID}, InstallationID: in.InstallationID, DraftRepair: &repair}
		childCtx := workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
			WorkflowID: r.Run.WorkflowID, TaskQueue: in.Enrollment.PollQueue(in.InstallationID),
			WorkflowIDReusePolicy: enums.WORKFLOW_ID_REUSE_POLICY_REJECT_DUPLICATE,
			ParentClosePolicy:     enums.PARENT_CLOSE_POLICY_TERMINATE,
		})
		child := workflow.ExecuteChildWorkflow(childCtx, DeliveryWorkflow, input)
		var execution workflow.Execution
		if err := child.GetChildWorkflowExecution().Get(ctx, &execution); err != nil {
			(*inFlight)--
			r.State, r.Reason = "UNKNOWN", "draft repair start was not confirmed; reconciliation required"
			return *r, nil
		}
		r.Run.RunID, r.State = execution.RunID, "RUNNING"
		workflow.Go(ctx, func(ctx workflow.Context) {
			defer func() { (*inFlight)-- }()
			recordDeliveryResult(ctx, child, input, r)
		})
		return *r, nil
	}
	return workflow.SetUpdateHandlerWithOptions(ctx, DraftRepairUpdate, start, workflow.UpdateHandlerOptions{Validator: validate})
}

func recordDeliveryResult(ctx workflow.Context, child workflow.ChildWorkflowFuture, input contracts.FixtureInput, r *contracts.Admission) {
	var result contracts.DeliveryResult
	err := child.Get(ctx, &result)
	var expired *temporal.ApplicationError
	// This exact non-retryable rejection can only come from the repair gate,
	// before Delivery starts activities. Keep the reservation terminal.
	if input.DraftRepair != nil && errors.As(err, &expired) && expired.Type() == contracts.CodeExpired &&
		expired.NonRetryable() && expired.Message() == DraftRepairExpiredReason {
		r.State, r.Reason = "FAILED", DraftRepairExpiredReason
		return
	}
	if err != nil || result.Progress.Validate(input, r.Run) != nil ||
		(result.Evidence != nil) != (result.Progress.State == "SUCCEEDED") {
		r.State, r.Reason = "UNKNOWN", "delivery ended without accepted stage proof"
		return
	}
	r.Delivery, r.Artifact, r.State = &result.Progress, result.Evidence, result.Progress.State
}

func deliveryChildStart(ctx workflow.Context, in contracts.FixtureInput, normalID string) (string, error) {
	if in.DraftRepair == nil {
		return normalID, nil
	}
	if err := in.DraftRepair.ValidateInput(in.Enrollment, in.Manifest, in.RequestDigest); err != nil {
		return "", err
	}
	// The repair is reserved before the deadline. Queue latency can consume
	// part of the normal delivery window, so gate the child start as well.
	now := workflow.Now(ctx)
	if now.Before(in.DraftRepair.AuthorizedAt) || !now.Before(in.DraftRepair.Deadline) {
		return "", contracts.Reject(contracts.CodeExpired, DraftRepairExpiredReason)
	}
	return in.DraftRepair.WorkflowID(), nil
}
