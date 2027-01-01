package workflows

import (
	"errors"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

const (
	DeliveryWorkflow              = "factory.delivery.v1"
	DeliveryActivity              = "factory.delivery-step.v1"
	DeliveryStatusQuery           = "delivery-status"
	DeliveryDecisionUpdate        = "delivery-decision"
	DeliveryServiceHandoffUpdate  = "delivery-service-handoff"
	DeliveryControlSignal         = "delivery-control"
	DeliveryDecisionDeadlineQuery = "delivery-decision-deadline"
	DeliveryClarificationUpdate   = "delivery-clarification"
	DeliveryPlanWaitChange        = "public-file-plan-wait"
)

// Delivery drives a bounded attempt followed by at most one explicitly
// authorized repair. Activities own all effects and must reconcile exact calls.
func Delivery(ctx workflow.Context, in contracts.FixtureInput) (contracts.DeliveryResult, error) {
	m := in.Manifest
	digest, err := contracts.Digest(m)
	if err != nil || digest != in.RequestDigest || !m.DeliverCandidate || m.Validate(in.Enrollment, m.IssuedAt) != nil {
		return contracts.DeliveryResult{}, rejected(contracts.Reject(contracts.CodeConflict, "invalid admitted delivery"))
	}
	childID, err := deliveryChildStart(ctx, in, m.WorkflowID())
	if err != nil {
		return contracts.DeliveryResult{}, rejected(err)
	}
	info := workflow.GetInfo(ctx)
	parent := info.ParentWorkflowExecution
	if in.Admission == nil || parent == nil || parent.ID != in.Enrollment.WorkflowID() ||
		parent.ID != in.Admission.WorkflowID || parent.RunID == "" || parent.RunID != in.Admission.RunID ||
		info.TaskQueueName != in.Enrollment.PollQueue(in.InstallationID) || info.WorkflowExecution.ID != childID ||
		(info.FirstRunID != "" && info.FirstRunID != info.WorkflowExecution.RunID) {
		return contracts.DeliveryResult{}, rejected(contracts.Reject(contracts.CodeConflict, "delivery is outside its pinned initial admission"))
	}
	run := contracts.RunRef{WorkflowID: info.WorkflowExecution.ID, RunID: info.WorkflowExecution.RunID}
	deadline := minTime(workflow.Now(ctx).Add(contracts.DeliveryWindow), in.Enrollment.ExpiresAt)
	if !workflow.Now(ctx).Before(deadline) {
		return contracts.DeliveryResult{}, rejected(contracts.Reject(contracts.CodeExpired, "delivery admission expired before dispatch"))
	}
	progress := contracts.DeliveryProgress{}
	var decision *contracts.DeliveryDecision
	var serviceDecision *contracts.LocalHandoffDecision
	decided := func() bool { return decision != nil || serviceDecision != nil }
	decisions := make(map[string]contracts.DeliveryDecision, 2)
	signal := workflow.GetSignalChannel(ctx, DeliveryControlSignal)
	cancelled, reconcile, finalizing := false, false, false
	receive := func(value contracts.DeliveryControl) {
		if value.RequestSHA256 != in.RequestDigest {
			return
		}
		switch value.Action {
		case contracts.DeliveryCancel:
			if finalizing {
				return
			}
			cancelled, reconcile = true, true
			progress.State = "CANCEL_REQUESTED"
			progress.CancellationRequested = true
		case contracts.DeliveryReconcile:
			reconcile = true
		}
	}
	drain := func() {
		var value contracts.DeliveryControl
		for signal.ReceiveAsync(&value) {
			receive(value)
		}
	}
	workflow.Go(ctx, func(ctx workflow.Context) {
		for {
			var value contracts.DeliveryControl
			if !signal.Receive(ctx, &value) {
				return
			}
			receive(value)
		}
	})
	if err := workflow.SetQueryHandler(ctx, DeliveryStatusQuery, func() (contracts.DeliveryProgress, error) {
		return progress, nil
	}); err != nil {
		return contracts.DeliveryResult{}, err
	}
	if err := workflow.SetQueryHandler(ctx, DeliveryDecisionDeadlineQuery, func(callSHA256, evidenceSHA256 string) (time.Time, error) {
		if progress.State != "WAITING_DECISION" || decided() || cancelled || progress.Receipt == nil ||
			progress.Receipt.CallSHA256 != callSHA256 || progress.Receipt.EvidenceSHA256 != evidenceSHA256 {
			return time.Time{}, nil
		}
		return deadline, nil
	}); err != nil {
		return contracts.DeliveryResult{}, err
	}
	validateDecision := func(next contracts.DeliveryDecision) error {
		if prior, ok := decisions[next.ID]; ok {
			if prior == next {
				return nil
			}
			return rejected(contracts.Reject(contracts.CodeConflict, "delivery decision ID was already used"))
		}
		c, result := progress.Call, progress.Receipt
		if next.Validate() != nil || cancelled || !workflow.Now(ctx).Before(deadline) ||
			progress.State != "WAITING_DECISION" || decided() || result == nil ||
			next.Run != run || next.RequestSHA256 != in.RequestDigest || next.Candidate != result.Candidate ||
			next.EvidenceSHA256 != result.EvidenceSHA256 {
			return rejected(contracts.Reject(contracts.CodeConflict, "delivery decision differs from the pending candidate"))
		}
		if next.Action == contracts.DeliveryApprove && (c.Stage != contracts.DeliveryReview || result.Outcome != contracts.DeliveryAccepted) ||
			next.Action == contracts.DeliveryRepair && (c.Attempt != 1 || in.Enrollment.Delivery.FundedPublicTask) {
			return rejected(contracts.Reject(contracts.CodeConflict, "delivery decision is not allowed after this stage"))
		}
		return nil
	}
	recordDecision := func(ctx workflow.Context, next contracts.DeliveryDecision) (contracts.DeliveryDecision, error) {
		drain()
		if err := validateDecision(next); err != nil {
			return contracts.DeliveryDecision{}, err
		}
		if _, exists := decisions[next.ID]; !exists {
			decisions[next.ID] = next
			decision = &next
		}
		return next, nil
	}
	if err := workflow.SetUpdateHandlerWithOptions(ctx, DeliveryDecisionUpdate, recordDecision,
		workflow.UpdateHandlerOptions{Validator: validateDecision}); err != nil {
		return contracts.DeliveryResult{}, err
	}
	if in.Enrollment.Delivery.RepairGrant.LocalHandoff != (contracts.LocalHandoffOptIn{}) {
		validateService := func(next contracts.LocalHandoffDecision) error {
			// Acknowledge a lost reply without reopening the decision window.
			if serviceDecision != nil && *serviceDecision == next {
				return nil
			}
			if cancelled || decided() {
				return rejected(contracts.Reject(contracts.CodeConflict, "local handoff no longer awaits a decision"))
			}
			if err := next.VerifyPending(in, progress, deadline.UTC(), workflow.Now(ctx).UTC()); err != nil {
				return rejected(err)
			}
			return nil
		}
		recordService := func(ctx workflow.Context, next contracts.LocalHandoffDecision) (contracts.LocalHandoffDecision, error) {
			// Two updates can pass validation before either handler runs. As
			// on the owner path, recheck and record without yielding.
			drain()
			if err := validateService(next); err != nil {
				return contracts.LocalHandoffDecision{}, err
			}
			if serviceDecision == nil {
				serviceDecision = &next
			}
			return *serviceDecision, nil
		}
		if err := workflow.SetUpdateHandlerWithOptions(ctx, DeliveryServiceHandoffUpdate, recordService,
			workflow.UpdateHandlerOptions{Validator: validateService}); err != nil {
			return contracts.DeliveryResult{}, err
		}
	}
	if m.RequireClarification {
		validateReply := func(reply contracts.ClarificationReceipt) error {
			for _, prior := range progress.Clarifications {
				if prior.Reply.ID == reply.Reply.ID {
					if prior == reply {
						return nil
					}
					return rejected(contracts.Reject(contracts.CodeConflict, "clarification reply ID was already used"))
				}
			}
			if !workflow.Now(ctx).Before(deadline) {
				return rejected(contracts.Reject(contracts.CodeExpired, "clarification deadline has passed"))
			}
			if reply.Validate() != nil || cancelled || progress.State != "WAITING_CLARIFICATION" ||
				progress.Question == nil || reply.Question != *progress.Question {
				return rejected(contracts.Reject(contracts.CodeConflict, "clarification differs from the pending candidate"))
			}
			return nil
		}
		recordReply := func(ctx workflow.Context, reply contracts.ClarificationReceipt) (contracts.ClarificationReceipt, error) {
			drain()
			if err := validateReply(reply); err != nil {
				return contracts.ClarificationReceipt{}, err
			}
			for _, prior := range progress.Clarifications {
				if prior == reply {
					return prior, nil
				}
			}
			progress.Clarifications = append(progress.Clarifications, reply)
			progress.Question, progress.QuestionSHA256 = nil, ""
			progress.State = "WAITING_DECISION"
			return reply, nil
		}
		if err := workflow.SetUpdateHandlerWithOptions(ctx, DeliveryClarificationUpdate, recordReply,
			workflow.UpdateHandlerOptions{Validator: validateReply}); err != nil {
			return contracts.DeliveryResult{}, err
		}
	}
	activityCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 25 * time.Second, ScheduleToCloseTimeout: 80 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{InitialInterval: time.Second, MaximumInterval: 3 * time.Second, MaximumAttempts: 3},
	})
	next := func(stage string, attempt int, predecessor, candidate string, authority *contracts.DeliveryDecision) contracts.DeliveryCall {
		now := workflow.Now(ctx).UTC()
		return contracts.DeliveryCall{Scope: m.Scope, Run: run, RequestSHA256: in.RequestDigest,
			ConfigSHA256: in.Enrollment.Delivery.ConfigSHA256, BaseRevision: m.BaseRevision,
			File: in.Enrollment.Delivery.File, TaskSHA256: in.Enrollment.Delivery.TaskSHA256,
			Stage: stage, Attempt: attempt, IssuedAt: now, Deadline: minTime(now.Add(contracts.DeliveryStageWindow), deadline),
			Predecessor: predecessor, Candidate: candidate, Decision: authority, DraftRepair: in.DraftRepair}
	}
	planWait := in.Enrollment.Delivery.TaskSHA256 != "" &&
		workflow.GetVersion(ctx, DeliveryPlanWaitChange, workflow.DefaultVersion, 1) == 1
	startCtx := workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 25 * time.Second, ScheduleToCloseTimeout: 80 * time.Second,
		RetryPolicy: &temporal.RetryPolicy{MaximumAttempts: 1},
	})
	finishWithoutDispatch := func(call contracts.DeliveryCall, cancel bool) {
		digest, _ := contracts.Digest(call)
		outcome, reason := contracts.DeliveryRejected, "plan window elapsed before dispatch:"
		progress.State = "FAILED"
		if cancel {
			outcome, reason = contracts.DeliveryStopped, "cancel recorded before dispatch:"
			progress.State, progress.CancellationRequested = "STOPPED", true
		}
		if call.ServiceHandoff != nil {
			reason = "service handoff denied before evidence publication:"
			if cancel {
				reason = "service handoff cancelled before evidence publication:"
			}
		}
		progress.Receipt = &contracts.DeliveryStageResult{CallSHA256: digest, Outcome: outcome,
			EvidenceSHA256: contracts.SHA256([]byte(reason + digest)), Candidate: call.Candidate}
		if call.Stage == contracts.DeliveryBuild {
			progress.Receipt.Candidate = ""
		}
	}
	execute := func(call contracts.DeliveryCall) error {
		progress = contracts.DeliveryProgress{Call: call, State: "RUNNING", Clarifications: progress.Clarifications}
		drain()
		if cancelled {
			finishWithoutDispatch(call, true)
			return nil
		}
		planSHA256 := ""
		if planWait && call.Stage == contracts.DeliveryBuild {
			progress.State = contracts.DeliveryWaitingPlan
			var err error
			planSHA256, err = awaitDeliveryPlan(ctx, call, func() bool { return cancelled })
			if err != nil {
				return err
			}
			drain()
			if cancelled || !workflow.Now(ctx).Before(call.Deadline) || planSHA256 == "" {
				finishWithoutDispatch(call, cancelled)
				return nil
			}
			progress.State = "RUNNING"
		}
		action := contracts.DeliveryStart
		fenceable := call.Stage == contracts.DeliveryBuild || call.Stage == contracts.DeliveryVerify
		for i := 0; ; i++ {
			if call.ServiceHandoff != nil && cancelled {
				finishWithoutDispatch(call, true)
				return nil
			}
			var result contracts.DeliveryStageResult
			reconcile = false
			startedBeforeDeadline := workflow.Now(ctx).Before(call.Deadline)
			stepCtx := activityCtx
			step := contracts.DeliveryStep{Call: call, Action: action}
			if action == contracts.DeliveryStart && planSHA256 != "" {
				stepCtx, step.PlanSHA256 = startCtx, planSHA256
			}
			future := workflow.ExecuteActivity(stepCtx, DeliveryActivity, step)
			if action == contracts.DeliveryStart && fenceable {
				if err := workflow.Await(ctx, func() bool { return cancelled || future.IsReady() }); err != nil {
					return err
				}
				if cancelled && !future.IsReady() {
					// The exact Cancel must prove a durable no-dispatch fence
					// or stop an already reserved launch. Cancelling this
					// Activity alone says nothing about either outcome.
					action = contracts.DeliveryCancel
					continue
				}
			}
			err := future.Get(activityCtx, &result)
			drain()
			// This step only reads the existing bundle. There is no
			// external lease to cancel before the evidence write begins.
			if call.ServiceHandoff != nil && (cancelled || handoffDenied(err)) {
				finishWithoutDispatch(call, cancelled)
				return nil
			}
			if err == nil && call.CheckResult(result) == nil {
				progress.Receipt = &result
				if result.Outcome != contracts.DeliveryPending {
					if cancelled || result.Outcome == contracts.DeliveryStopped {
						progress.State = "STOPPED"
					}
					return nil
				}
			} else {
				progress.State = "UNKNOWN"
			}
			// Never dispatch another start after an ambiguous Activity outcome.
			// No timer history grows while an operator resolves a parked lease.
			if !reconcile && (i >= 12 || !workflow.Now(ctx).Before(call.Deadline)) {
				progress.State = "UNKNOWN"
				if fenceable && !cancelled && startedBeforeDeadline {
					// A single deadline readback can fence out a late
					// launch, even when automatic polling stopped early.
					if remaining := call.Deadline.Sub(workflow.Now(ctx)); remaining > 0 {
						if _, err := workflow.AwaitWithTimeout(ctx, remaining, func() bool { return reconcile }); err != nil {
							return err
						}
					}
				} else if err := workflow.Await(ctx, func() bool { return reconcile }); err != nil {
					return err
				}
			} else if !reconcile {
				if _, err := workflow.AwaitWithTimeout(ctx, 2*time.Second, func() bool { return reconcile }); err != nil {
					return err
				}
			}
			action = contracts.DeliveryObserve
			if cancelled {
				action = contracts.DeliveryCancel
			}
		}
	}
	attempt := 1
	previousCandidate := ""
	call := next(contracts.DeliveryBuild, attempt, "", "", nil)
	if repair := in.DraftRepair; repair != nil {
		attempt = 2
		previousCandidate = repair.OriginalReview.CandidateRevision
		reviewDigest, _ := contracts.Digest(repair.OriginalReview)
		call = next(contracts.DeliveryBuild, attempt, reviewDigest, previousCandidate, nil)
		call.RepairReason = contracts.RepairDraftFeedback
	}
	for {
		if err := execute(call); err != nil {
			return contracts.DeliveryResult{Progress: progress}, err
		}
		if progress.State == "STOPPED" {
			return contracts.DeliveryResult{Progress: progress}, nil
		}
		result := *progress.Receipt
		if result.Outcome == contracts.DeliveryRejected && call.Stage != contracts.DeliveryVerify && call.Stage != contracts.DeliveryReview {
			progress.State = "FAILED"
			return contracts.DeliveryResult{Progress: progress}, nil
		}
		if call.Stage == contracts.DeliveryHandoff {
			finalizing = true
			progress.State = "FINALIZING"
			final := progress
			final.State = "SUCCEEDED"
			doc := contracts.EvidenceDocument{SchemaVersion: contracts.Version, Scope: m.Scope,
				EpochID: m.EpochID, TaskID: m.TaskID, SubmissionID: m.SubmissionID,
				RequestDigest: in.RequestDigest, BaseRevision: m.BaseRevision, AttemptID: contracts.DeliveryAttemptID,
				Message: m.Message, Run: run, Delivery: &final}
			write := contracts.EvidenceWrite{EvidenceRoot: in.Enrollment.EvidenceRoot, Document: doc}
			for {
				reconcile = false
				progress.State = "FINALIZING"
				var receipt contracts.Artifact
				err := workflow.ExecuteActivity(activityCtx, WriteEvidenceActivity, write).Get(activityCtx, &receipt)
				drain()
				if err == nil {
					return contracts.DeliveryResult{Progress: final, Evidence: &receipt}, nil
				}
				if call.ServiceHandoff != nil && handoffDenied(err) {
					progress.State = "FAILED"
					return contracts.DeliveryResult{Progress: progress}, nil
				}
				progress.State = "UNKNOWN"
				if err := workflow.Await(ctx, func() bool { return reconcile }); err != nil {
					return contracts.DeliveryResult{Progress: progress}, err
				}
			}
		}
		if !workflow.Now(ctx).Before(deadline) {
			progress.State = "FAILED"
			return contracts.DeliveryResult{Progress: progress}, nil
		}
		switch {
		case call.Stage == contracts.DeliveryBuild:
			call = next(contracts.DeliveryCommit, attempt, result.EvidenceSHA256, "", nil)
		case call.Stage == contracts.DeliveryCommit:
			if result.Candidate == previousCandidate {
				progress.State = "FAILED"
				return contracts.DeliveryResult{Progress: progress}, nil
			}
			call = next(contracts.DeliveryVerify, attempt, result.EvidenceSHA256, result.Candidate, nil)
		case call.Stage == contracts.DeliveryVerify && result.Outcome == contracts.DeliveryAccepted:
			call = next(contracts.DeliveryReview, attempt, result.EvidenceSHA256, result.Candidate, nil)
		default:
			decision, serviceDecision = nil, nil
			if m.RequireClarification && call.Stage == contracts.DeliveryReview && result.Outcome == contracts.DeliveryAccepted {
				progress.State = "WAITING_CLARIFICATION"
				progress.Question = &contracts.ClarificationQuestion{
					Run: run, RequestSHA256: in.RequestDigest, ConfigSHA256: call.ConfigSHA256,
					Candidate: result.Candidate, ReviewSHA256: result.EvidenceSHA256, Attempt: attempt, ExpiresAt: deadline.UTC(),
				}
				progress.QuestionSHA256, _ = contracts.Digest(*progress.Question)
				got, err := workflow.AwaitWithTimeout(ctx, deadline.Sub(workflow.Now(ctx)), func() bool {
					return progress.Question == nil || cancelled
				})
				if err != nil {
					return contracts.DeliveryResult{Progress: progress}, err
				}
				drain()
				progress.Question, progress.QuestionSHA256 = nil, ""
				if cancelled {
					progress.State = "STOPPED"
					return contracts.DeliveryResult{Progress: progress}, nil
				}
				if !got || !workflow.Now(ctx).Before(deadline) {
					progress.State = "FAILED"
					return contracts.DeliveryResult{Progress: progress}, nil
				}
			}
			progress.State = "WAITING_DECISION"
			if (attempt == 2 || in.Enrollment.Delivery.FundedPublicTask) && result.Outcome == contracts.DeliveryRejected {
				progress.State = "FAILED"
				return contracts.DeliveryResult{Progress: progress}, nil
			}
			got, err := workflow.AwaitWithTimeout(ctx, deadline.Sub(workflow.Now(ctx)), func() bool { return decided() || cancelled })
			if err != nil {
				return contracts.DeliveryResult{Progress: progress}, err
			}
			drain()
			if cancelled {
				progress.State = "STOPPED"
				return contracts.DeliveryResult{Progress: progress}, nil
			}
			if !got || !decided() || !workflow.Now(ctx).Before(deadline) {
				progress.State = "FAILED"
				return contracts.DeliveryResult{Progress: progress}, nil
			}
			if serviceDecision != nil || decision.Action == contracts.DeliveryApprove {
				call = next(contracts.DeliveryHandoff, attempt, result.EvidenceSHA256, result.Candidate, decision)
				call.ServiceHandoff = serviceDecision
			} else {
				previousCandidate = result.Candidate
				attempt++
				repair := next(contracts.DeliveryBuild, attempt, result.EvidenceSHA256, result.Candidate, decision)
				if repair.TaskSHA256 != "" {
					switch {
					case call.Stage == contracts.DeliveryVerify && result.Outcome == contracts.DeliveryRejected:
						repair.RepairReason = contracts.RepairVerificationRejected
					case call.Stage == contracts.DeliveryReview && result.Outcome == contracts.DeliveryAccepted:
						repair.RepairReason = contracts.RepairOwnerRevision
					default:
						return contracts.DeliveryResult{Progress: progress}, rejected(contracts.Reject(contracts.CodeConflict, "no eligible public task repair evidence"))
					}
				}
				call = repair
			}
		}
	}
}

func handoffDenied(err error) bool {
	var app *temporal.ApplicationError
	return errors.As(err, &app) && app.NonRetryable() && app.Type() == contracts.CodeHandoffDenied
}

func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}
