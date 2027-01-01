package main

import (
	"context"
	"errors"
	"sort"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

const reviewSummaryOperation = "review-summary"
const ownerDecisionCheck = "Owner decision"
const serviceDecisionCheck = "Service decision"
const behavioralVerifierCheck = "Isolated behavioral verifier"
const gitReviewCheck = "Git review evidence"
const gitReviewSourceCheck = "Git review source"
const ownerClarificationCheck = "Owner clarification"
const retainedHandoffDiff = "retained-handoff"

type taskReviewSummary struct {
	SchemaVersion         int               `json:"schema_version"`
	Scope                 contracts.Scope   `json:"scope"`
	Run                   contracts.RunRef  `json:"run"`
	TaskID                string            `json:"task_id"`
	RequestSHA256         string            `json:"request_sha256"`
	BaseRevision          string            `json:"base_revision"`
	CandidateRevision     string            `json:"candidate_revision,omitempty"`
	Attempt               int               `json:"attempt,omitempty"`
	Stage                 string            `json:"stage,omitempty"`
	RecordedState         string            `json:"recorded_state"`
	Decision              string            `json:"decision"`
	Checks                []taskReviewCheck `json:"checks"`
	Diff                  taskReviewDiff    `json:"diff"`
	HandoffEvidenceSHA256 string            `json:"handoff_evidence_sha256,omitempty"`
	UnifiedDiff           string            `json:"unified_diff,omitempty"`
	UnifiedDiffEscaped    bool              `json:"unified_diff_escaped,omitempty"`
	UnifiedDiffSHA256     string            `json:"unified_diff_sha256,omitempty"`
}

type taskReviewCheck struct {
	ServicePrincipal        string `json:"service_principal,omitempty"`
	SettingsRevision        string `json:"settings_revision,omitempty"`
	OwnerAction             string `json:"owner_action,omitempty"`
	Name                    string `json:"name"`
	Status                  string `json:"status"`
	RequiredForLocalHandoff bool   `json:"required_for_local_handoff,omitempty"`
	Detail                  string `json:"detail"`
	EvidenceSHA256          string `json:"evidence_sha256,omitempty"`
}

type taskReviewDiff struct {
	Access               string `json:"access"`
	File                 string `json:"file,omitempty"`
	ReviewEvidenceSHA256 string `json:"review_evidence_sha256,omitempty"`
	BundleSHA256         string `json:"bundle_sha256,omitempty"`
}

func readReviewSummary(ctx context.Context, socket string, request operator.Request, includeSource bool) (taskReviewSummary, error) {
	if !request.Manifest.DeliverCandidate {
		return taskReviewSummary{}, contracts.Reject(contracts.CodeInvalid, "review summary requires a candidate delivery task")
	}
	request.Operation = operator.Status
	admission, err := operator.Call(ctx, socket, request)
	if err != nil {
		return taskReviewSummary{}, err
	}
	out := summarizeReview(request.Manifest, admission)
	out.confirmVerificationRejection(ctx, socket, request)
	request.RetainedHandoff = out.Diff.Access == retainedHandoffDiff
	if out.Diff.Access != "review-source" && !request.RetainedHandoff {
		if includeSource {
			return taskReviewSummary{}, contracts.Reject(contracts.CodeConflict, "source requires a passing open review or a retained handoff")
		}
		return out, nil
	}
	// The daemon rechecks the owner window before and after verifying the
	// bundle. The status query alone cannot prove it is still open.
	request.Operation = operator.ReviewSource
	if !request.RetainedHandoff {
		request.Operation = operator.ReviewSummarySource
	}
	request.EvidenceSHA256 = out.Diff.ReviewEvidenceSHA256
	source, err := operator.CallReviewSource(ctx, socket, request)
	legacySource := false
	if failure, ok := errors.AsType[*contracts.Error](err); request.Operation == operator.ReviewSummarySource &&
		ok && failure.Code == contracts.CodeInvalid && failure.Message == "invalid bounded operator request" {
		// Earlier receivers support the exact source read, but cannot provide
		// the extra retained evidence required for a ready review decision.
		request.Operation = operator.ReviewSource
		source, err = operator.CallReviewSource(ctx, socket, request)
		legacySource = err == nil
	}
	if err == nil && source.Review.CandidateRevision != out.CandidateRevision {
		err = contracts.Reject(contracts.CodeConflict, "review source differs from the summarized candidate")
	}
	if err != nil {
		if includeSource {
			return taskReviewSummary{}, err
		}
		out.Diff.Access = "unavailable"
		if request.RetainedHandoff {
			out.addRetainedHandoffCheck("unconfirmed", "The recorded handoff could not be verified against its retained evidence and Git bundle.")
		} else {
			out.addGitReviewSourceCheck("unconfirmed", "The exact Git source could not be verified for the current review window.")
		}
		return out, nil
	}
	if request.RetainedHandoff {
		// The retained-source RPC verifies the authenticated completion,
		// signed pending record and exact bundle before attribution.
		if d := admission.Delivery.Call.ServiceHandoff; d != nil {
			for i := range out.Checks {
				check := &out.Checks[i]
				if check.Name == serviceDecisionCheck {
					check.Status = "passed"
					check.ServicePrincipal = d.Statement.Principal
					check.SettingsRevision = d.Statement.SettingsRevision
					check.Detail = check.ServicePrincipal + " approved this local handoff under the recorded settings."
					check.EvidenceSHA256, _ = contracts.Digest(*d)
				}
			}
		}
		out.addRetainedHandoffCheck("passed", "The completed handoff matches the retained evidence and Git bundle.")
	} else {
		out.addGitReviewSourceCheck("passed", "The Git bundle and both reviewed versions match the exact candidate.")
	}
	verifierEvidenceReady := true
	if !request.RetainedHandoff {
		verifierEvidenceReady = source.VerifierEvidenceReady != nil && *source.VerifierEvidenceReady
		check := taskReviewCheck{Name: "Retained verifier evidence", Status: "unconfirmed", RequiredForLocalHandoff: true,
			Detail:         "The retained passing verifier receipt or its exact applied candidate could not be verified.",
			EvidenceSHA256: source.Review.VerificationSHA256}
		if legacySource {
			check.Detail = "The installed daemon verifies the candidate source. Its operator protocol cannot confirm the retained verifier evidence."
		} else if verifierEvidenceReady {
			check.Status, check.Detail = "passed", "The retained passing verifier receipt matches the exact applied candidate."
		}
		out.Checks = append(out.Checks, check)
		out.rankChecks()
	}
	repairEvidenceReady := true
	if !request.RetainedHandoff && source.OriginalRun != nil {
		repairEvidenceReady = source.RepairEvidenceReady != nil && *source.RepairEvidenceReady
		check := taskReviewCheck{Name: "Draft repair evidence", Status: "unconfirmed", RequiredForLocalHandoff: true,
			Detail: "The retained correction or original handoff could not be verified."}
		if repairEvidenceReady {
			check.Status, check.Detail = "passed", "The retained correction and original handoff match this repair."
		}
		out.Checks = append(out.Checks, check)
		out.rankChecks()
	}
	clarificationEvidenceReady := true
	if admission.State == "WAITING_DECISION" && request.Manifest.RequireClarification {
		clarificationEvidenceReady = source.ClarificationEvidenceReady != nil && *source.ClarificationEvidenceReady
		check := taskReviewCheck{Name: "Retained clarification evidence", Status: "unconfirmed", RequiredForLocalHandoff: true,
			Detail: "The retained clarification records could not be verified."}
		if clarificationEvidenceReady {
			check.Status, check.Detail = "passed", "The retained clarification records match the accepted replies."
		}
		out.Checks = append(out.Checks, check)
		out.rankChecks()
	}
	if !request.RetainedHandoff && (legacySource || source.ReviewStateChanged || source.CurrentReviewState != admission.State) {
		detail := "The owner review state changed during this read. Refresh the report for the current state."
		if legacySource {
			detail = "The installed daemon does not report the current owner decision state with its verified diff."
		}
		for i := range out.Checks {
			check := &out.Checks[i]
			if check.Name == ownerDecisionCheck || check.Name == ownerClarificationCheck {
				check.Status, check.Detail = "unconfirmed", detail
				check.EvidenceSHA256 = ""
			}
		}
		out.rankChecks()
	} else if admission.State == "WAITING_DECISION" && verifierEvidenceReady && repairEvidenceReady && clarificationEvidenceReady {
		out.Decision = "awaiting_owner_review"
	}
	// Only annotate actions after rechecking retained evidence. An owner
	// receipt identifies a decision, never a count of human prompts.
	out.markOwnerActions(request.RetainedHandoff, clarificationEvidenceReady)
	if !includeSource {
		return out, nil
	}
	out.UnifiedDiff, out.UnifiedDiffEscaped, err = candidate.ReviewDiff(ctx, source)
	if err != nil {
		return taskReviewSummary{}, err
	}
	out.UnifiedDiffSHA256 = contracts.SHA256([]byte(out.UnifiedDiff))
	return out, nil
}

func (s *taskReviewSummary) markOwnerActions(retained, clarificationReady bool) {
	for i := range s.Checks {
		check := &s.Checks[i]
		if check.Status != "passed" || !contracts.IsDigest(check.EvidenceSHA256) {
			continue
		}
		switch check.Name {
		case ownerDecisionCheck:
			if retained && s.Decision == "local_handoff_recorded" {
				check.OwnerAction = "approve_handoff"
			}
		case ownerClarificationCheck:
			if retained || (s.RecordedState == "WAITING_DECISION" && clarificationReady) {
				check.OwnerAction = "answer_clarification"
			}
		}
	}
}

func summarizeReview(manifest contracts.Manifest, admission contracts.Admission) taskReviewSummary {
	out := taskReviewSummary{
		SchemaVersion: contracts.Version, Scope: admission.Scope, Run: admission.Run,
		TaskID: admission.TaskID, RequestSHA256: admission.RequestDigest,
		BaseRevision: manifest.BaseRevision, RecordedState: admission.State,
		Decision: "hold", Diff: taskReviewDiff{Access: "unavailable"},
	}
	verifier := taskReviewCheck{
		Name: behavioralVerifierCheck, Status: "unconfirmed", RequiredForLocalHandoff: true,
		Detail: "The current verification result is unavailable.",
	}
	authority := taskReviewCheck{
		Name: ownerDecisionCheck, Status: "pending", RequiredForLocalHandoff: true,
		Detail: "An accepted owner decision for this candidate has not been recorded.",
	}
	var buildRejection *taskReviewCheck
	handoffStageAccepted := false
	recordedGitReviewSHA := ""
	unresolved := admission.State == "UNKNOWN" || admission.State == "CANCEL_REQUESTED"
	expiredWithoutStart := admission.State == "FAILED" && admission.Delivery == nil && admission.DraftRepair != nil &&
		admission.Reason == contracts.DraftRepairExpiredReason
	if unresolved {
		authority.Status, authority.Detail = "unconfirmed", "No candidate approval is confirmed in the current status."
	}
	if admission.DraftRepair != nil {
		out.Attempt = 2
	}
	if expiredWithoutStart {
		verifier.Status, verifier.Detail = "not_run", "The reserved repair expired before its child started."
		authority.Status, authority.Detail = "unavailable", "The reserved repair expired before a candidate reached owner review."
	}
	if progress := admission.Delivery; progress != nil && admission.State == progress.State {
		call, receipt := progress.Call, progress.Receipt
		out.Attempt, out.Stage = call.Attempt, call.Stage
		// A repair build carries the previous candidate only as input.
		if call.Stage != contracts.DeliveryBuild {
			out.CandidateRevision = call.Candidate
		}
		if receipt != nil && call.CheckResult(*receipt) == nil {
			if receipt.Candidate != "" && call.Stage != contracts.DeliveryBuild {
				out.CandidateRevision = receipt.Candidate
			}
		} else {
			receipt = nil
		}
		approvedHandoff := call.Stage == contracts.DeliveryHandoff && call.Validate() == nil &&
			call.Scope == admission.Scope && call.Run == admission.Run &&
			call.RequestSHA256 == admission.RequestDigest && call.BaseRevision == manifest.BaseRevision
		verifier = summarizeVerifier(*progress, receipt, approvedHandoff, verifier)
		if call.Stage == contracts.DeliveryBuild && receipt != nil && receipt.Outcome == contracts.DeliveryRejected {
			buildRejection = &taskReviewCheck{Name: "Candidate build", Status: "failed", RequiredForLocalHandoff: true,
				Detail: "The build stage was rejected before a usable candidate was available.", EvidenceSHA256: receipt.EvidenceSHA256}
		}
		switch progress.State {
		case "WAITING_CLARIFICATION":
			authority.Detail = "The verified candidate is waiting for owner clarification."
		case "WAITING_DECISION":
			if receipt != nil && receipt.Review != nil {
				authority.Detail = "The candidate is waiting for an owner decision."
			} else {
				authority.Detail = "The candidate has no passing review input."
			}
		case "FAILED", "STOPPED":
			authority.Status, authority.Detail = "unavailable", "Delivery ended without an accepted local handoff."
		}
		if call.ServiceHandoff != nil {
			authority = taskReviewCheck{Name: serviceDecisionCheck, RequiredForLocalHandoff: true, Status: "unconfirmed",
				Detail: "The retained service decision has not been verified."}
		}
		if approvedHandoff {
			if call.Decision != nil {
				authority.Status, authority.Detail = "passed", "The owner accepted this exact candidate for local handoff."
				authority.EvidenceSHA256, _ = contracts.Digest(*call.Decision)
			}
			recordedGitReviewSHA = call.Predecessor
			handoffStageAccepted = receipt != nil && receipt.Review != nil && receipt.Outcome == contracts.DeliveryAccepted
			switch {
			case unresolved || (progress.CancellationRequested && progress.State == "RUNNING"):
				out.Decision = "owner_approved_handoff_unconfirmed"
				if call.ServiceHandoff != nil {
					out.Decision = "service_handoff_unconfirmed"
				}
			case progress.State == "RUNNING" || progress.State == "FINALIZING" && !progress.CancellationRequested:
				out.Decision = "owner_approved_handoff_pending"
				if call.ServiceHandoff != nil {
					out.Decision = "service_handoff_pending"
				}
			case progress.State == "SUCCEEDED" && !progress.CancellationRequested &&
				handoffStageAccepted &&
				admission.Artifact != nil && contracts.IsDigest(admission.Artifact.SHA256):
				out.Decision = "local_handoff_recorded"
				out.HandoffEvidenceSHA256 = admission.Artifact.SHA256
			}
		}
		if receipt != nil && receipt.Review != nil && receipt.Outcome == contracts.DeliveryAccepted {
			view := receipt.Review
			if call.Stage == contracts.DeliveryReview {
				recordedGitReviewSHA = receipt.EvidenceSHA256
			}
			switch {
			case call.Stage == contracts.DeliveryReview &&
				(progress.State == "WAITING_DECISION" || progress.State == "WAITING_CLARIFICATION") &&
				!progress.CancellationRequested:
				out.Diff.Access = "review-source"
			case out.Decision == "local_handoff_recorded":
				out.Diff.Access = retainedHandoffDiff
			}
			if out.Diff.Access != "unavailable" {
				out.Diff.File = view.File
				out.Diff.ReviewEvidenceSHA256 = receipt.EvidenceSHA256
				out.Diff.BundleSHA256 = view.Bundle.SHA256
			}
		}
	}
	out.Checks = []taskReviewCheck{verifier, authority, {
		Name: "External CI", Status: "unavailable",
		Detail: "This local record has no external CI or per-test inventory.",
	}}
	if buildRejection != nil {
		out.Checks = append(out.Checks, *buildRejection)
	}
	if manifest.RequireClarification {
		out.Checks = append(out.Checks, summarizeClarification(admission, recordedGitReviewSHA))
	}
	if recordedGitReviewSHA != "" {
		out.Checks = append(out.Checks, taskReviewCheck{Name: gitReviewCheck, Status: "passed", RequiredForLocalHandoff: true,
			Detail: "The exact candidate has a recorded passing Git review.", EvidenceSHA256: recordedGitReviewSHA})
	} else if recordedGitReviewSHA == "" {
		switch {
		case expiredWithoutStart || out.Stage == contracts.DeliveryBuild || out.Stage == contracts.DeliveryCommit || out.Stage == contracts.DeliveryVerify:
			out.addGitReviewCheck("not_run", "This attempt has not reached Git review.")
		case out.Stage == contracts.DeliveryReview && admission.State == "RUNNING" && !admission.Delivery.CancellationRequested:
			out.addGitReviewCheck("pending", "Git review has yet to accept an exact candidate bundle.")
		case out.Stage == contracts.DeliveryReview || out.Stage == contracts.DeliveryHandoff:
			out.addGitReviewCheck("unconfirmed", "No passing Git review receipt can be confirmed for this candidate.")
		case out.Stage == "" && unresolved:
			out.addGitReviewCheck("unconfirmed", "The current record lacks the delivery progress needed to confirm Git review.")
		}
	}
	unconfirmed := out.Decision == "owner_approved_handoff_unconfirmed" || out.Decision == "service_handoff_unconfirmed"
	switch {
	case out.Stage == contracts.DeliveryHandoff && recordedGitReviewSHA != "" && admission.State == "STOPPED":
		out.addRetainedHandoffCheck("stopped", "The approved candidate's local handoff stopped before completion.")
	case out.Stage == contracts.DeliveryHandoff && recordedGitReviewSHA != "" && admission.State == "FAILED":
		out.addRetainedHandoffCheck("failed", "The approved candidate's local handoff failed before completion.")
	case unconfirmed && handoffStageAccepted:
		out.addRetainedHandoffCheck("unconfirmed", "The exact candidate passed the handoff stage. Final evidence persistence is unresolved.")
	case unconfirmed:
		out.addRetainedHandoffCheck("unconfirmed", "Local handoff of the approved candidate is unresolved.")
	case out.Decision == "owner_approved_handoff_pending" || out.Decision == "service_handoff_pending":
		out.addRetainedHandoffCheck("pending", "The approved candidate's local handoff is incomplete.")
	default:
		out.rankChecks()
	}
	return out
}

func summarizeClarification(admission contracts.Admission, reviewSHA string) taskReviewCheck {
	check := taskReviewCheck{Name: ownerClarificationCheck, Status: "not_run", RequiredForLocalHandoff: true,
		Detail: "Owner clarification follows Git review for the exact candidate."}
	progress := admission.Delivery
	if (admission.State == "UNKNOWN" || admission.State == "CANCEL_REQUESTED") &&
		(progress == nil || progress.State != admission.State) {
		check.Status, check.Detail = "unconfirmed", "The current record lacks the delivery progress needed to confirm clarification."
		return check
	}
	if progress == nil || progress.State != admission.State || progress.Call.Run != admission.Run ||
		progress.Call.RequestSHA256 != admission.RequestDigest || !contracts.IsDigest(reviewSHA) {
		return check
	}
	call := progress.Call
	matches := func(q contracts.ClarificationQuestion) bool {
		return q.Run == call.Run && q.RequestSHA256 == call.RequestSHA256 && q.ConfigSHA256 == call.ConfigSHA256 &&
			q.Attempt == call.Attempt && q.Candidate == call.Candidate && q.ReviewSHA256 == reviewSHA
	}
	for _, reply := range progress.Clarifications {
		if reply.Validate() == nil && matches(reply.Question) {
			check.Status, check.EvidenceSHA256 = "passed", reply.RecordSHA256
			check.Detail = "The owner answered the clarification for this exact candidate and attempt."
			return check
		}
	}
	if progress.State == "WAITING_CLARIFICATION" && progress.Question != nil &&
		progress.Question.Validate() == nil && matches(*progress.Question) {
		digest, _ := contracts.Digest(*progress.Question)
		if digest == progress.QuestionSHA256 {
			check.Status, check.EvidenceSHA256 = "pending", digest
			check.Detail = "The exact candidate is waiting for the owner's clarification."
			return check
		}
	}
	check.Status, check.Detail = "unconfirmed", "No accepted clarification is recorded for this exact candidate and attempt."
	return check
}

func (s *taskReviewSummary) confirmVerificationRejection(ctx context.Context, socket string, request operator.Request) {
	if s.Stage != contracts.DeliveryVerify {
		return
	}
	for i := range s.Checks {
		check := &s.Checks[i]
		// Look up the exact Stage receipt when its outcome alone does not
		// establish whether the verifier launched.
		if check.Name != behavioralVerifierCheck || check.Status != "unconfirmed" || check.EvidenceSHA256 == "" {
			continue
		}
		request.Operation = operator.ExecutedVerification
		request.EvidenceSHA256 = check.EvidenceSHA256
		if admission, err := operator.CallVerificationRejection(ctx, socket, request); err == nil {
			if admission.Delivery.Receipt.Outcome == contracts.DeliveryStopped {
				check.Status = "stopped"
				check.Detail = "The retained receipt confirms that the isolated behavioral verifier launched and stopped."
			} else {
				check.Status = "failed"
				check.Detail = "The isolated behavioral verifier ran and rejected this candidate."
			}
		} else {
			request.Operation = operator.UnstartedVerification
			if _, err := operator.CallVerificationRejection(ctx, socket, request); err == nil {
				check.Status = "not_run"
				check.Detail = "The retained fence confirms that this verification did not launch."
			}
		}
		return
	}
}

func (s *taskReviewSummary) addRetainedHandoffCheck(status, detail string) {
	s.Checks = append(s.Checks, taskReviewCheck{Name: "Retained handoff", Status: status, Detail: detail,
		RequiredForLocalHandoff: true, EvidenceSHA256: s.HandoffEvidenceSHA256})
	s.rankChecks()
}

func (s *taskReviewSummary) addGitReviewCheck(status, detail string) {
	s.Checks = append(s.Checks, taskReviewCheck{Name: gitReviewCheck, Status: status, Detail: detail,
		RequiredForLocalHandoff: true, EvidenceSHA256: s.Diff.ReviewEvidenceSHA256})
	s.rankChecks()
}

func (s *taskReviewSummary) addGitReviewSourceCheck(status, detail string) {
	s.Checks = append(s.Checks, taskReviewCheck{Name: gitReviewSourceCheck, Status: status, Detail: detail,
		RequiredForLocalHandoff: true, EvidenceSHA256: s.Diff.BundleSHA256})
	s.rankChecks()
}

func (s *taskReviewSummary) rankChecks() {
	sort.SliceStable(s.Checks, func(i, j int) bool {
		return taskReviewPriority(s.Checks[i]) < taskReviewPriority(s.Checks[j])
	})
}

func summarizeVerifier(progress contracts.DeliveryProgress, receipt *contracts.DeliveryStageResult, approvedHandoff bool, check taskReviewCheck) taskReviewCheck {
	switch progress.Call.Stage {
	case contracts.DeliveryBuild, contracts.DeliveryCommit:
		check.Status, check.Detail = "not_run", "This attempt has not reached independent verification."
	case contracts.DeliveryVerify:
		switch {
		case receipt != nil && receipt.Outcome == contracts.DeliveryAccepted:
			check.Status, check.Detail = "passed", "The exact candidate passed isolated behavioral verification."
			check.EvidenceSHA256 = receipt.EvidenceSHA256
		case receipt != nil && receipt.FailureReason == contracts.PythonStdoutLimit:
			check.Status, check.Detail = "failed", "The verifier proved the candidate exceeded the stdout limit."
			check.EvidenceSHA256 = receipt.EvidenceSHA256
		case receipt != nil && receipt.Outcome == contracts.DeliveryRejected:
			check.Detail = "Verification did not pass. The current record does not establish whether the verifier ran."
			check.EvidenceSHA256 = receipt.EvidenceSHA256
		case receipt != nil && receipt.Outcome == contracts.DeliveryStopped:
			check.Detail = "Verification stopped. The current record does not establish whether the verifier ran."
			check.EvidenceSHA256 = receipt.EvidenceSHA256
		case progress.State == "RUNNING":
			check.Status, check.Detail = "pending", "The exact candidate is awaiting the isolated verifier result."
		}
	case contracts.DeliveryReview:
		check.Status, check.Detail = "passed", "The exact candidate passed isolated behavioral verification before review."
		check.EvidenceSHA256 = progress.Call.Predecessor
	case contracts.DeliveryHandoff:
		if receipt != nil && receipt.Review != nil {
			check.Status, check.Detail = "passed", "The handed-off candidate has a recorded passing verifier receipt."
			check.EvidenceSHA256 = receipt.Review.VerificationSHA256
		} else if approvedHandoff {
			check.Status, check.Detail = "passed", "The admitted handoff followed a passing review of this exact candidate."
		}
	}
	return check
}

func taskReviewPriority(check taskReviewCheck) int {
	if check.Status == "passed" {
		return 4
	}
	if !check.RequiredForLocalHandoff {
		return 3
	}
	switch check.Status {
	case "failed", "stopped":
		return 0
	case "pending":
		return 2
	default:
		return 1
	}
}
