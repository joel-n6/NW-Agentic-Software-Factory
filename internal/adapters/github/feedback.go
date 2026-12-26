package github

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Feedback keeps external observations separate from the verified handoff.
// NextAction is operator guidance and carries no effect authority.
type Feedback struct {
	SchemaVersion         int              `json:"schema_version"`
	Run                   contracts.RunRef `json:"run"`
	HandoffEvidenceSHA256 string           `json:"handoff_evidence_sha256"`
	Observation           Observation      `json:"observation"`
	State                 string           `json:"state"`
	NextAction            string           `json:"next_action"`
}

// ObserveFeedback associates an existing draft with a handoff already verified
// against local delivery history, approval, and retained Git bundle.
func ObserveFeedback(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, target Target, reviews bool) (Feedback, error) {
	return observeCurrentFeedback(ctx, e, handoff, target, reviews, target.HeadSHA)
}

// ObserveWorkflowFeedback rechecks the tested revision without changing the
// candidate identity used by the handoff, review inventory or repair path.
func ObserveWorkflowFeedback(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, target Target, pair DraftWorkflowReport) (Feedback, error) {
	tested := target.HeadSHA
	if pair.Pull.Run != nil {
		if pair.Pull.Target != target || pair.Pull.Workflow.Event != "pull_request" {
			return Feedback{}, contracts.Reject(contracts.CodeConflict, "workflow differs from feedback target")
		}
		tested = pair.Pull.Run.HeadSHA
	}
	return observeCurrentFeedback(ctx, e, handoff, target, true, tested)
}

func observeCurrentFeedback(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, target Target, reviews bool, tested string) (Feedback, error) {
	return observeFeedback(ctx, e, handoff, target, func(ctx context.Context, e contracts.Enrollment, target Target) (Observation, error) {
		client := anonymousClient()
		defer client.CloseIdleConnections()
		return observeDraftAt(ctx, e, target, client, apiOrigin, time.Now, reviews, tested)
	})
}

func observeFeedback(ctx context.Context, e contracts.Enrollment, handoff contracts.Admission, target Target,
	observe func(context.Context, contracts.Enrollment, Target) (Observation, error)) (Feedback, error) {
	if err := ValidateHandoffTarget(e, handoff, target); err != nil {
		return Feedback{}, err
	}
	observation, err := observe(ctx, e, target)
	if err != nil {
		return Feedback{}, err
	}
	state, next := feedbackAction(observation)
	return Feedback{SchemaVersion: contracts.Version, Run: handoff.Run, HandoffEvidenceSHA256: handoff.Artifact.SHA256,
		Observation: observation, State: state, NextAction: next}, nil
}

// ValidateHandoffTarget binds a GitHub target to the result of CheckRestore.
func ValidateHandoffTarget(e contracts.Enrollment, handoff contracts.Admission, target Target) error {
	if err := target.validateTarget(e); err != nil {
		return err
	}
	d := handoff.Delivery
	if handoff.State != "SUCCEEDED" || d == nil || d.State != "SUCCEEDED" || d.Call.Stage != contracts.DeliveryHandoff ||
		handoff.Scope != e.Scope || handoff.EpochID != e.EpochID || handoff.Run != d.Call.Run ||
		d.Call.BaseRevision != e.BaseRevision || d.Call.Candidate != target.HeadSHA || handoff.Artifact == nil ||
		!contracts.IsDigest(handoff.Artifact.SHA256) {
		return contracts.Reject(contracts.CodeConflict, "draft target requires the exact verified handoff candidate")
	}
	return nil
}

func feedbackAction(o Observation) (state, next string) {
	switch o.Reason {
	case "draft_head_changed", "draft_base_changed":
		return "stale_candidate", "reconcile_draft_target"
	case "check_head_not_exact", "check_draft_identity_changed":
		return "unconfirmed_check_identity", "inspect_check_identity"
	case "expected_check_not_observed_on_head", "deadline_without_expected_check":
		return "check_missing", "inspect_check_configuration"
	}
	if o.State == "check_failed" && o.Check != nil {
		switch o.Check.Conclusion {
		case "startup_failure":
			return "check_setup_failure", "inspect_check_configuration"
		case "stale":
			return "stale_check", "inspect_check_freshness"
		case "cancelled":
			return "check_cancelled", "inspect_check_run"
		}
	}
	if o.State == "pending" && o.Check != nil && o.Check.Status == "waiting" {
		return "protection_wait", "inspect_deployment_protection"
	}
	switch o.State {
	case "check_succeeded":
		if o.Reviews != nil {
			switch o.Reviews.State {
			case "changes_requested":
				return o.State, "inspect_review_changes"
			case "conflicting_reviews":
				return o.State, "inspect_conflicting_reviews"
			}
		}
		return o.State, "inspect_current_review"
	case "check_failed":
		return o.State, "inspect_check_failure"
	case "pending":
		return o.State, "wait_for_check"
	case "action_required":
		return o.State, "inspect_required_action"
	case "blocked":
		return o.State, "reconcile_draft_target"
	case "timed_out", "inconclusive":
		return o.State, "inspect_check_run"
	default:
		return o.State, "inspect_observation"
	}
}
