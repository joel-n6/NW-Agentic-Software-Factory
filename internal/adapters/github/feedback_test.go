package github

import (
	"context"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func reviewedHandoff(e contracts.Enrollment) contracts.Admission {
	run := contracts.RunRef{WorkflowID: "fixture", RunID: "completed"}
	return contracts.Admission{
		State: "SUCCEEDED", Scope: e.Scope, EpochID: e.EpochID, Run: run,
		Artifact: &contracts.Artifact{SHA256: contracts.SHA256([]byte("local handoff evidence"))},
		Delivery: &contracts.DeliveryProgress{State: "SUCCEEDED", Call: contracts.DeliveryCall{
			Run: run, Stage: contracts.DeliveryHandoff, BaseRevision: e.BaseRevision, Candidate: headSHA,
		}},
	}
}

func TestFeedbackForReviewedCandidate(t *testing.T) {
	e, target := inputs(t)
	handoff := reviewedHandoff(e)
	completed := `"2026-12-02T11:59:00Z"`
	for _, tt := range []struct {
		name, state, next string
		remote            wireScenario
	}{
		{"failure", "check_failed", "inspect_check_failure", wireScenario{pages: []testReply{{body: checks(1,
			wireCheck(1, 20, "completed", "failure", completed, wirePR()))}}}},
		{"startup", "check_setup_failure", "inspect_check_configuration", wireScenario{pages: []testReply{{body: checks(1,
			wireCheck(1, 20, "completed", "startup_failure", completed, wirePR()))}}}},
		{"missing", "check_missing", "inspect_check_configuration", wireScenario{pages: []testReply{{body: checks(0)}}}},
		{"stale check", "stale_check", "inspect_check_freshness", wireScenario{pages: []testReply{{body: checks(1,
			wireCheck(1, 20, "completed", "stale", completed, wirePR()))}}}},
		{"moved candidate", "stale_candidate", "reconcile_draft_target", wireScenario{headRef: newSHA,
			pages: []testReply{{body: checks(0)}}}},
		{"waiting protection", "protection_wait", "inspect_deployment_protection", wireScenario{pages: []testReply{{body: checks(1,
			wireCheck(1, 20, "waiting", "", "null", wirePR()))}}}},
		{"required action", "action_required", "inspect_required_action", wireScenario{pages: []testReply{{body: checks(1,
			wireCheck(1, 20, "completed", "action_required", completed, wirePR()))}}}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			got, err := observeFeedback(t.Context(), e, handoff, target,
				func(_ context.Context, e contracts.Enrollment, x Target) (Observation, error) {
					return simulate(t, e, x, tt.remote, observedTime)
				})
			if err != nil || got.State != tt.state || got.NextAction != tt.next || got.Run != handoff.Run ||
				got.HandoffEvidenceSHA256 != handoff.Artifact.SHA256 || got.Observation.Target != target ||
				got.Observation.APIRequests < 5 {
				t.Fatalf("incorrect read-only feedback: %+v %v", got, err)
			}
		})
	}
}

func TestFeedbackRefusesForeignCandidateBeforeReadingGitHub(t *testing.T) {
	e, target := inputs(t)
	handoff := reviewedHandoff(e)
	for _, change := range []func(*contracts.Admission){
		func(a *contracts.Admission) { a.Delivery.Call.Candidate = newSHA },
		func(a *contracts.Admission) { a.State = "FAILED" },
		func(a *contracts.Admission) { a.EpochID = "different" },
		func(a *contracts.Admission) { a.Scope.RepositoryID = "other" },
		func(a *contracts.Admission) { a.Run.RunID = "other" },
	} {
		copy := handoff
		stage := *copy.Delivery
		copy.Delivery = &stage
		change(&copy)
		_, err := observeFeedback(t.Context(), e, copy, target,
			func(context.Context, contracts.Enrollment, Target) (Observation, error) {
				t.Fatal("unbound input reached the GitHub read")
				return Observation{}, nil
			})
		if err == nil {
			t.Fatal("unbound handoff was accepted")
		}
	}
}
