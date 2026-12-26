package main

import (
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestCorrectionStatus(t *testing.T) {
	task := contracts.SHA256([]byte("task"))
	e := contracts.Enrollment{Delivery: &contracts.DeliveryTarget{TaskSHA256: task}}
	a := contracts.Admission{Run: contracts.RunRef{RunID: "child"}, Artifact: &contracts.Artifact{SHA256: contracts.SHA256([]byte("bundle"))},
		Delivery: &contracts.DeliveryProgress{Call: contracts.DeliveryCall{Attempt: 1, TaskSHA256: task, Candidate: "new", BaseRevision: "base"}}}
	f := github.Feedback{Run: a.Run, HandoffEvidenceSHA256: a.Artifact.SHA256, State: "check_failed",
		Observation: github.Observation{Target: github.Target{HeadSHA: "new", BaseSHA: "base"}, Check: &github.Check{HeadSHA: "new", Conclusion: "failure"}}}
	check := func(limit, signal string) correctionStatus {
		t.Helper()
		out := describeCorrection(e, a, true, &f)
		if out.Limit != limit || out.Signal != signal {
			t.Fatalf("got %+v, want %s / %s", out, limit, signal)
		}
		return out
	}
	const verify = "verify_remaining_slot_with_controller"
	check(verify, "verify_dedicated_code_check_and_annotation")
	f.Observation.Check.Conclusion = "cancelled"
	check(verify, "no_confirmed_correction_signal")
	f.Observation.Reviews = &github.Reviews{State: "conflicting_reviews"}
	check(verify, "resolve_conflicting_reviews")
	f.Observation.Reviews = &github.Reviews{State: "changes_requested", Exact: []github.Review{{ID: 1, State: "CHANGES_REQUESTED", CommitSHA: "old", BodySHA256: task}}}
	check(verify, "no_confirmed_correction_signal")
	f.Observation.Reviews.Exact[0].CommitSHA = "new"
	check(verify, "inspect_exact_change_request")
	for _, state := range []string{"check_setup_failure", "stale_check", "check_cancelled", "timed_out", "action_required", "inconclusive"} {
		f.State = state
		f.Observation.Reviews.State = "conflicting_reviews"
		check(verify, "resolve_conflicting_reviews")
		f.Observation.Reviews.State = "changes_requested"
		check(verify, "inspect_exact_change_request")
	}
	f.Observation.Target.HeadSHA = "other"
	check(verify, "draft_unconfirmed")
	f.Observation.Target.HeadSHA = "new"
	f.State = "stale_candidate"
	check(verify, "draft_unconfirmed")
	f.State = "check_succeeded"
	f.Observation.Reviews = nil
	f.HandoffEvidenceSHA256 = "different"
	e.Delivery.FundedPublicTask = true
	check("single_dispatch", "draft_unconfirmed")
	e.Delivery.FundedPublicTask = false
	a.Delivery.Call.Attempt = 2
	check("second_build_consumed", "draft_unconfirmed")
	a.DraftRepair = &contracts.DraftRepair{OriginalRun: contracts.RunRef{RunID: "original"}, OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: "old"}, HandoffEvidenceSHA256: task}
	out := check("correction_consumed", "draft_unconfirmed")
	if out.OriginalRun == nil || out.OriginalRun.RunID != "original" || out.OriginalCandidate != "old" || out.OriginalHandoff != task {
		t.Fatal("lost predecessor")
	}
}

func TestWorkflowGuidance(t *testing.T) {
	yes, n := true, 1
	w := github.DraftWorkflowReport{
		Push: github.WorkflowObservation{State: "success", Check: &github.Check{ID: 3, HeadSHA: "head"}},
		Pull: github.WorkflowObservation{State: "success", Check: &github.Check{ID: 4, HeadSHA: "merge"}},
		Base: &github.BaseRulesets{PinnedCheckRequired: &yes, PullRequestRule: &yes, MaxRequiredApprovalCount: &n},
	}
	f := github.Feedback{State: "check_succeeded", NextAction: "inspect_current_review", Observation: github.Observation{Check: &github.Check{ID: 4, HeadSHA: "merge"}}}
	if got := workflowGuidance(w, f); got != "inspect_current_review" {
		t.Fatal(got)
	}
	f.Observation.Reviews = &github.Reviews{State: "no_exact_review"}
	if got := workflowGuidance(w, f); got != "inspect_required_human_approval" {
		t.Fatal(got)
	}
	for state, want := range map[string]string{"pending": "wait_for_workflow", "failed": "inspect_workflow_failed", "future": "inspect_workflow_unconfirmed", "unconfirmed": "inspect_workflow_unconfirmed"} {
		v := w
		v.Push.State = state
		if got := workflowGuidance(v, f); got != want {
			t.Fatal(got)
		}
	}
	f.Observation.Check.HeadSHA = "head"
	if got := workflowGuidance(w, f); got != "reconcile_tested_revision" {
		t.Fatal(got)
	}
	f.Observation.Check.HeadSHA = "merge"
	w.Base = nil
	if got := workflowGuidance(w, f); got != "inspect_branch_requirements" {
		t.Fatal(got)
	}
	f.State, f.NextAction = "stale_candidate", "reconcile_draft_target"
	if got := workflowGuidance(w, f); got != f.NextAction {
		t.Fatal(got)
	}
}

func TestEarlierPendingRunCannotHideCurrentFeedback(t *testing.T) {
	for _, tc := range []struct{ state, next string }{
		{"check_failed", "inspect_check_failure"},
		{"check_setup_failure", "inspect_check_configuration"},
		{"stale_check", "inspect_check_freshness"},
		{"check_cancelled", "inspect_check_run"},
		{"timed_out", "inspect_check_run"},
		{"action_required", "inspect_required_action"},
		{"protection_wait", "inspect_deployment_protection"},
		{"check_succeeded", "inspect_review_changes"},
		{"check_succeeded", "inspect_conflicting_reviews"},
		{"stale_candidate", "reconcile_draft_target"},
	} {
		t.Run(tc.next, func(t *testing.T) {
			f := github.Feedback{State: tc.state, NextAction: tc.next}
			for _, states := range [][2]string{{"pending", "success"}, {"success", "pending"}, {"pending", "pending"}} {
				w := github.DraftWorkflowReport{Push: github.WorkflowObservation{State: states[0]}, Pull: github.WorkflowObservation{State: states[1]}}
				if got := workflowGuidance(w, f); got != tc.next {
					t.Errorf("%v with %s: got %s", states, tc.state, got)
				}
			}
		})
	}
}

func TestPendingWorkflowAndMissingCurrentCheck(t *testing.T) {
	w := github.DraftWorkflowReport{Push: github.WorkflowObservation{State: "success"}, Pull: github.WorkflowObservation{State: "pending"}}
	f := github.Feedback{State: "check_missing", NextAction: "inspect_check_configuration", Observation: github.Observation{Reason: "expected_check_not_observed_on_head"}}
	if got := workflowGuidance(w, f); got != "wait_for_workflow" {
		t.Fatal(got)
	}
	w.Pull.Check = &github.Check{ID: 5, Status: "in_progress"}
	if got := workflowGuidance(w, f); got != f.NextAction {
		t.Fatalf("previously seen check disappeared: %s", got)
	}
	w.Pull.Check = nil
	f.Observation.Reason = "deadline_without_expected_check"
	if got := workflowGuidance(w, f); got != f.NextAction {
		t.Fatal(got)
	}
	w.Push.State, w.Pull.State = "pending", "success"
	f.Observation.Reason = "expected_check_not_observed_on_head"
	if got := workflowGuidance(w, f); got != f.NextAction {
		t.Fatal(got)
	}
	w.Push.State = "failed"
	if got := workflowGuidance(w, github.Feedback{State: "pending", NextAction: "wait_for_check"}); got != "inspect_workflow_failed" {
		t.Fatal(got)
	}
}

func TestPendingWorkflowWithCurrentReviews(t *testing.T) {
	w := github.DraftWorkflowReport{Push: github.WorkflowObservation{State: "success"}, Pull: github.WorkflowObservation{State: "pending"}}
	for _, state := range []string{"pending", "check_missing"} {
		for review, want := range map[string]string{"changes_requested": "inspect_review_changes", "conflicting_reviews": "inspect_conflicting_reviews", "unconfirmed": "inspect_current_review", "no_exact_review": "wait_for_workflow"} {
			f := github.Feedback{State: state, NextAction: "wait_for_check", Observation: github.Observation{Reviews: &github.Reviews{State: review}}}
			if state == "check_missing" {
				f.NextAction = "inspect_check_configuration"
				f.Observation.Reason = "expected_check_not_observed_on_head"
			}
			if got := workflowGuidance(w, f); got != want {
				t.Errorf("%s with %s: got %s, want %s", state, review, got, want)
			}
		}
	}
}
