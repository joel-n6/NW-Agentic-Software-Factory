package main

import (
	"context"
	"sort"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/operator"
)

const reviewSummaryOperation = "review-summary"
const ownerDecisionCheck = "Owner decision"
const behavioralVerifierCheck = "Isolated behavioral verifier"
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
	UnifiedDiffSHA256     string            `json:"unified_diff_sha256,omitempty"`
}

type taskReviewCheck struct {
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
	out.confirmFailedVerification(ctx, socket, request)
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
	request.EvidenceSHA256 = out.Diff.ReviewEvidenceSHA256
	source, err := operator.CallReviewSource(ctx, socket, request)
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
			for i := range out.Checks {
				if out.Checks[i].Name == ownerDecisionCheck {
					out.Checks[i].Status = "unconfirmed"
					out.Checks[i].Detail = "The open owner review window or its retained source could not be verified."
				}
			}
			out.rankChecks()
		}
		return out, nil
	}
	if request.RetainedHandoff {
		out.addRetainedHandoffCheck("passed", "The completed handoff matches the retained evidence and Git bundle.")
	}
	if admission.State == "WAITING_DECISION" {
		out.Decision = "awaiting_owner_review"
	}
	if !includeSource {
		return out, nil
	}
	out.UnifiedDiff, err = candidate.ReviewDiff(ctx, source)
	if err != nil {
		return taskReviewSummary{}, err
	}
	out.UnifiedDiffSHA256 = contracts.SHA256([]byte(out.UnifiedDiff))
	return out, nil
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
	owner := taskReviewCheck{
		Name: ownerDecisionCheck, Status: "pending", RequiredForLocalHandoff: true,
		Detail: "An accepted owner decision for this candidate has not been recorded.",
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
		verifier = summarizeVerifier(*progress, receipt, verifier)
		switch progress.State {
		case "WAITING_CLARIFICATION":
			owner.Detail = "The verified candidate is waiting for owner clarification."
		case "WAITING_DECISION":
			if receipt != nil && receipt.Review != nil {
				owner.Detail = "The candidate is waiting for an owner decision."
			} else {
				owner.Detail = "The candidate has no passing review input."
			}
		case "FAILED", "STOPPED":
			owner.Status, owner.Detail = "unavailable", "Delivery ended without an accepted local handoff."
		case "FINALIZING", "SUCCEEDED":
			if !progress.CancellationRequested && receipt != nil && receipt.Review != nil &&
				receipt.Outcome == contracts.DeliveryAccepted && call.Stage == contracts.DeliveryHandoff {
				owner.Status, owner.Detail = "passed", "The owner accepted this exact candidate for local handoff."
				owner.EvidenceSHA256 = receipt.EvidenceSHA256
				if admission.State == "SUCCEEDED" && admission.Artifact != nil && contracts.IsDigest(admission.Artifact.SHA256) {
					out.Decision = "local_handoff_recorded"
					out.HandoffEvidenceSHA256 = admission.Artifact.SHA256
				}
			}
		}
		if receipt != nil && receipt.Review != nil && receipt.Outcome == contracts.DeliveryAccepted {
			view := receipt.Review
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
	if admission.State == "UNKNOWN" || admission.State == "CANCEL_REQUESTED" {
		owner.Status, owner.Detail = "unconfirmed", "The run has no current review decision while its outcome is unresolved."
	}
	out.Checks = []taskReviewCheck{verifier, owner, {
		Name: "External CI", Status: "unavailable",
		Detail: "This local record has no external CI or per-test inventory.",
	}}
	out.rankChecks()
	return out
}

func (s *taskReviewSummary) confirmFailedVerification(ctx context.Context, socket string, request operator.Request) {
	if s.Stage != contracts.DeliveryVerify {
		return
	}
	for i := range s.Checks {
		check := &s.Checks[i]
		// Only a checked but unattributed Verify rejection has this digest
		// and an unconfirmed outcome. A timeout or stopped verifier has none.
		if check.Name != behavioralVerifierCheck || check.Status != "unconfirmed" || check.EvidenceSHA256 == "" {
			continue
		}
		request.Operation = operator.FailedVerification
		request.EvidenceSHA256 = check.EvidenceSHA256
		if err := operator.CallFailedVerification(ctx, socket, request); err == nil {
			check.Status = "failed"
			check.Detail = "The isolated behavioral verifier ran and rejected this candidate."
		}
		return
	}
}

func (s *taskReviewSummary) addRetainedHandoffCheck(status, detail string) {
	s.Checks = append(s.Checks, taskReviewCheck{Name: "Retained handoff", Status: status, Detail: detail,
		RequiredForLocalHandoff: true, EvidenceSHA256: s.HandoffEvidenceSHA256})
	s.rankChecks()
}

func (s *taskReviewSummary) rankChecks() {
	sort.SliceStable(s.Checks, func(i, j int) bool {
		return taskReviewPriority(s.Checks[i]) < taskReviewPriority(s.Checks[j])
	})
}

func summarizeVerifier(progress contracts.DeliveryProgress, receipt *contracts.DeliveryStageResult, check taskReviewCheck) taskReviewCheck {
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
		}
	}
	return check
}

func taskReviewPriority(check taskReviewCheck) int {
	if check.Status == "passed" {
		return 3
	}
	if !check.RequiredForLocalHandoff {
		return 2
	}
	if check.Status == "pending" {
		return 1
	}
	return 0
}
