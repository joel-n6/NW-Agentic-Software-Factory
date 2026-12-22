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
