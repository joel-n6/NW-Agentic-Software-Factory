package control

import (
	"context"
	"slices"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
)

// OperatorWork reads the existing admission ledger and validates each selected
// child exactly as status does. Unavailable child proof cannot grant an action.
func (c *Controller) OperatorWork(ctx context.Context, r contracts.EnrollmentReceipt, after string, cfg ClampDeliveryConfig) (contracts.OperatorWorkPage, error) {
	if !contracts.ValidOperatorCursor(after) {
		return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeInvalid, "invalid operator page cursor")
	}
	if err := c.VerifyOperatorReceipt(ctx, r); err != nil {
		return contracts.OperatorWorkPage{}, err
	}
	value, err := c.client.QueryWorkflow(ctx, r.WorkflowID, r.RunID, workflows.AdmissionListQuery, after)
	if err != nil {
		return contracts.OperatorWorkPage{}, lineageError(err)
	}
	var result workflows.AdmissionListResult
	if err := value.Get(&result); err != nil || result.Items == nil || len(result.Items) > contracts.OperatorPageSize {
		return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeUnknown, "invalid admission page readback")
	}
	page := contracts.OperatorWorkPage{SchemaVersion: contracts.Version, Scope: c.enrollment.Scope, EpochID: c.enrollment.EpochID,
		Items: make([]contracts.OperatorWork, 0, len(result.Items)), NextAfter: result.NextAfter}
	funded := c.enrollment.Delivery != nil && c.enrollment.Delivery.FundedPublicTask
	for _, row := range result.Items {
		m, recorded := row.Manifest, row.Admission
		digest, err := contracts.Digest(m)
		if err != nil || m.Validate(c.enrollment, m.IssuedAt) != nil || !matchesAdmission(m, recorded, digest) {
			return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeConflict, "admission page differs from enrollment")
		}
		current, err := c.readAdmission(ctx, r, m, recorded)
		if err != nil {
			page.Items = append(page.Items, operatorWork(m, contracts.Admission{Run: recorded.Run, State: "UNKNOWN",
				RequestDigest: recorded.RequestDigest, Reason: "the recorded child is unavailable or its lineage could not be verified"}, c.now(), funded))
			continue
		}
		item := operatorWork(m, current, c.now(), funded)
		if d := current.Delivery; d != nil {
			if cfg.Native.CredentialBroker && d.Call.Scope == page.Scope && d.Call.Run == item.Run && (d.Call.Attempt == 1 || d.Call.Attempt == 2) {
				item.BuilderLaunchSHA256, err = contracts.Digest(deliveryLaunch(d.Call, "builder"))
				if err != nil {
					return contracts.OperatorWorkPage{}, err
				}
			}
			qualifyDeliveryView(&item, d, func(unstarted bool) bool {
				_, err := c.OperatorVerificationRejection(ctx, r, m, current.Run.RunID, item.EvidenceSHA256, cfg, unstarted)
				return err == nil
			})
		}
		if current.State == "WAITING_DECISION" && current.Delivery != nil && current.Delivery.Receipt != nil {
			deadline := c.decisionDeadline(ctx, current.Run, *current.Delivery.Receipt)
			if deadline.IsZero() {
				item.Reason = "the current owner decision window could not be confirmed"
				item.PermittedNextActions = []string{}
			} else {
				item.Deadline = &deadline
				if !c.now().Before(deadline) {
					item.Reason = "the owner decision window expired"
					item.PermittedNextActions = []string{}
				}
			}
		}
		page.Items = append(page.Items, item)
	}
	if err := ctx.Err(); err != nil {
		return contracts.OperatorWorkPage{}, err
	}
	if !page.CheckCursor(after) {
		return contracts.OperatorWorkPage{}, contracts.Reject(contracts.CodeConflict, "admission page is not ordered and bounded")
	}
	return page, nil
}

// decisionDeadline returns zero when the exact review decision is unavailable,
// was recorded, or is outside the enrollment window.
func (c *Controller) decisionDeadline(ctx context.Context, run contracts.RunRef, stage contracts.DeliveryStageResult) time.Time {
	value, err := c.client.QueryWorkflow(ctx, run.WorkflowID, run.RunID,
		workflows.DeliveryDecisionDeadlineQuery, stage.CallSHA256, stage.EvidenceSHA256)
	var deadline time.Time
	if err != nil || value.Get(&deadline) != nil || deadline.IsZero() || deadline.After(c.enrollment.ExpiresAt) {
		return time.Time{}
	}
	return deadline.UTC()
}

func operatorWork(m contracts.Manifest, a contracts.Admission, now time.Time, funded bool) contracts.OperatorWork {
	w := contracts.OperatorWork{TaskID: m.TaskID, SubmissionID: m.SubmissionID, Run: a.Run,
		IssuedAt: m.IssuedAt, RequestSHA256: a.RequestDigest, PermittedNextActions: []string{}}
	if repair := a.DraftRepair; repair != nil && m.CheckChildRun(a.Run, &repair.OriginalRun) {
		w.OriginalHandoff = &contracts.OperatorHandoffRef{Run: repair.OriginalRun, ArtifactSHA256: repair.HandoffEvidenceSHA256}
	}
	if a.Artifact != nil && contracts.IsDigest(a.Artifact.SHA256) {
		w.ArtifactSHA256 = a.Artifact.SHA256
	}
	switch a.State {
	case "ADMITTED", "STARTING":
		w.State, w.Reason = "queued", "admitted and awaiting confirmed start"
	case "RUNNING":
		w.State, w.Reason = "running", "the admitted workflow is active"
	case "CANCEL_REQUESTED":
		w.State, w.Reason = "stopping", "cancellation was requested; stop proof is pending"
	case "FINALIZING":
		w.State, w.Reason = "running", "the admitted workflow is recording the reviewed handoff"
	case contracts.DeliveryWaitingPlan:
		w.State, w.Reason = "waiting-for-input", "the public-file builder needs an approved launch plan"
	case "WAITING_CLARIFICATION":
		w.State, w.Reason = "waiting-for-input", "the verified candidate needs an owner clarification"
	case "WAITING_DECISION":
		w.State, w.Reason = "waiting-for-review", "the exact candidate and evidence await an owner decision"
	case "UNKNOWN":
		w.State, w.Reason = "quarantined", "the current outcome could not be proved"
	case "FAILED":
		w.State, w.Reason = "failed", "the admitted workflow ended without a successful outcome"
	case "STOPPED":
		w.State, w.Reason = "stopped", "the workflow confirmed the stop"
	case "SUCCEEDED":
		w.State, w.Reason = "succeeded", "the workflow accepted its output"
	default:
		w.State, w.Reason = "quarantined", "the workflow reported an unsupported state"
		return w
	}
	if a.Reason != "" {
		w.Reason = a.Reason
	}
	if p := a.Process; p != nil {
		w.Deadline = &p.Call.Request.Deadline
		if p.Receipt != nil {
			w.EvidenceSHA256, _ = contracts.Digest(p.Receipt)
		}
		switch a.State {
		case "STARTING", "RUNNING":
			if now.Before(p.Call.Request.Deadline) {
				w.PermittedNextActions = []string{"cancel"}
			}
		case "UNKNOWN", "CANCEL_REQUESTED":
			w.PermittedNextActions = []string{"reconcile"}
		}
	}
	if d := a.Delivery; d != nil {
		projectDeliveryWork(&w, d, now, funded)
	}
	return w
}

func projectDeliveryWork(w *contracts.OperatorWork, d *contracts.DeliveryProgress, now time.Time, funded bool) {
	w.DeliveryStage, w.BuildAttempt = d.Call.Stage, d.Call.Attempt
	if d.Call.Attempt == 1 || d.Call.Attempt == 2 {
		further := 2 - d.Call.Attempt
		if funded {
			further = 0
		}
		w.FurtherBuilds = &further
	}
	// On a corrective build this is the previous draft supplied to the
	// builder. The new candidate first appears in the commit receipt.
	if d.Call.Stage != contracts.DeliveryBuild {
		w.CandidateRevision = d.Call.Candidate
	}
	if d.Receipt != nil {
		if d.Receipt.Candidate != "" {
			w.CandidateRevision = d.Receipt.Candidate
		}
		w.EvidenceSHA256 = d.Receipt.EvidenceSHA256
	}
	switch d.State {
	case contracts.DeliveryWaitingPlan:
		w.Deadline = &d.Call.Deadline
		if now.Before(d.Call.Deadline) {
			w.PermittedNextActions = []string{"prepare-attempt", "cancel"}
		} else {
			w.Reason = "launch plan window elapsed; refresh status to confirm the outcome"
		}
	case "WAITING_CLARIFICATION":
		if d.Question == nil {
			return
		}
		w.QuestionSHA256, w.Deadline = d.QuestionSHA256, &d.Question.ExpiresAt
		if now.Before(d.Question.ExpiresAt) {
			w.PermittedNextActions = []string{"clarify", "cancel"}
		} else {
			w.Reason = "the clarification window expired"
		}
	case "RUNNING":
		w.Deadline = &d.Call.Deadline
		if d.Call.Stage == contracts.DeliveryVerify {
			w.Verification = "pending"
			w.State, w.Reason = "waiting-for-checks", "the isolated verifier is checking the exact candidate"
		}
		if now.Before(d.Call.Deadline) {
			w.PermittedNextActions = []string{"cancel"}
		}
	case "WAITING_DECISION":
		if d.Receipt != nil && d.Receipt.Outcome == contracts.DeliveryAccepted && d.Receipt.Review != nil {
			w.PermittedNextActions = append(w.PermittedNextActions, "approve")
		} else {
			w.Reason = "verification result requires confirmation"
		}
		if d.Call.Attempt == 1 && !funded {
			w.PermittedNextActions = append(w.PermittedNextActions, "request-changes")
		}
		w.PermittedNextActions = append(w.PermittedNextActions, "cancel")
	case "UNKNOWN", "CANCEL_REQUESTED":
		w.PermittedNextActions = []string{"reconcile"}
	case "SUCCEEDED":
		w.State, w.Reason = "handed-off", "Temporal recorded the reviewed handoff. Use evidence or restore-check to verify retained artifacts."
	}
	if d.Receipt != nil && d.Receipt.FailureReason == contracts.PythonStdoutLimit &&
		(d.State == "WAITING_DECISION" || d.State == "FAILED" && d.Call.Attempt == 2) {
		w.Reason = "candidate stdout exceeded the 256-byte limit"
	}
}

// qualifyDeliveryView refines the validated workflow snapshot before the
// decision deadline read. A rejected stage alone cannot prove a test ran.
func qualifyDeliveryView(w *contracts.OperatorWork, d *contracts.DeliveryProgress, proof func(bool) bool) {
	if d.State == "UNKNOWN" || d.State == "CANCEL_REQUESTED" {
		w.Reason = "outcome unconfirmed; reconcile the original operation before retrying"
		return
	}
	if d.Receipt == nil || d.Receipt.Outcome != contracts.DeliveryRejected {
		return
	}
	switch d.Call.Stage {
	case contracts.DeliveryBuild:
		if d.State == "FAILED" {
			w.Reason = "builder rejected the attempt; inspect the original launch and provider receipts"
			if d.Receipt.EvidenceSHA256 == contracts.SHA256([]byte("plan window elapsed before dispatch:"+d.Receipt.CallSHA256)) {
				w.Reason = "launch plan expired before dispatch"
			}
		}
	case contracts.DeliveryReview:
		w.Reason = "review input rejected; inspect the original review evidence"
		w.PermittedNextActions = slices.DeleteFunc(w.PermittedNextActions, func(s string) bool { return s == contracts.DeliveryRepair })
	case contracts.DeliveryVerify:
		if proof(false) {
			w.Verification = "failed"
			// A first rejection can also be followed by an expired owner
			// decision. Only report exhaustion when the build limit proves it.
			if d.State == "FAILED" && w.FurtherBuilds != nil && *w.FurtherBuilds == 0 {
				w.Reason = "the isolated verifier rejected the candidate; no builds remain"
				if d.Receipt.FailureReason == contracts.PythonStdoutLimit {
					w.Reason = "candidate stdout exceeded the 256-byte limit; no builds remain"
				}
			} else if d.State == "WAITING_DECISION" && d.Receipt.FailureReason == "" {
				w.Reason = "the isolated behavioral verifier ran and rejected this candidate"
			}
			return
		}
		w.Verification = "unconfirmed"
		w.Reason = "verification receipt unconfirmed; inspect the original operation"
		if proof(true) {
			w.Verification = "not_run"
			w.Reason = "the verifier did not launch; inspect the original operation"
		}
		w.PermittedNextActions = slices.DeleteFunc(w.PermittedNextActions, func(s string) bool { return s == contracts.DeliveryRepair })
	}
}
