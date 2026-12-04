package control

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/converter"
)

func TestPendingRepairEvidenceReservesTimeForFinalStatus(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), pendingReviewStatusReserve/2)
	defer cancel()
	proof, stopProof := pendingHandoffEvidenceContext(ctx)
	defer stopProof()
	if proof.Err() != context.DeadlineExceeded {
		t.Fatal("handoff proof did not reserve the short request budget for final status")
	}
	if err := ctx.Err(); err != nil {
		t.Fatalf("repair proof consumed the request time reserved for final status: %v", err)
	}
}

func passingReviewAdmission(state string, deadline time.Time) contracts.Admission {
	verifier := contracts.SHA256([]byte("accepted verifier receipt"))
	call := contracts.DeliveryCall{Stage: contracts.DeliveryReview, BaseRevision: "base", Candidate: "candidate", Predecessor: verifier}
	view := contracts.DeliveryReviewInput{BaseRevision: call.BaseRevision, CandidateRevision: call.Candidate, Tree: "tree",
		File: call.ApprovedFile(), VerificationSHA256: verifier, ObservedSHA256: verifier,
		BlobSHA256: verifier, ProposalSHA256: verifier, Bundle: contracts.Artifact{RelativePath: "snapshot/candidate.bundle", SHA256: verifier, Size: 100}}
	result := stageResult(call, contracts.DeliveryAccepted, call.Candidate, view)
	result.Review = &view
	a := contracts.Admission{Run: contracts.RunRef{WorkflowID: "exact-workflow", RunID: "exact-run"}, State: state,
		Delivery: &contracts.DeliveryProgress{State: state, Call: call, Receipt: &result}}
	if state == "WAITING_CLARIFICATION" {
		a.Delivery.Question = &contracts.ClarificationQuestion{ExpiresAt: deadline}
	}
	return a
}

type reviewDeadlineClient struct {
	client.Client
	query func(context.Context, string, string, string, ...interface{}) (converter.EncodedValue, error)
}

func (c reviewDeadlineClient) QueryWorkflow(ctx context.Context, workflowID, runID, queryType string, args ...interface{}) (converter.EncodedValue, error) {
	return c.query(ctx, workflowID, runID, queryType, args...)
}

func reviewDeadlineValue(t *testing.T, v any) converter.EncodedValue {
	t.Helper()
	payload, err := converter.GetDefaultDataConverter().ToPayloads(v)
	if err != nil {
		t.Fatal(err)
	}
	return client.NewValue(payload)
}

func TestPendingReviewSourceRequiresCurrentPassingEvidence(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	deadline := now.Add(time.Minute)
	c := Controller{enrollment: contracts.Enrollment{ExpiresAt: deadline}, now: func() time.Time { return now },
		client: reviewDeadlineClient{query: func(context.Context, string, string, string, ...interface{}) (converter.EncodedValue, error) {
			return reviewDeadlineValue(t, deadline), nil
		}}}
	for _, tc := range []struct {
		state             string
		cancelling, valid bool
	}{
		{"WAITING_CLARIFICATION", false, true}, {"WAITING_DECISION", false, true},
		{"WAITING_DECISION", true, false}, {"CANCEL_REQUESTED", true, false},
		{"UNKNOWN", false, false}, {"SUCCEEDED", false, false},
	} {
		a := passingReviewAdmission(tc.state, deadline)
		a.Delivery.CancellationRequested = tc.cancelling
		result := a.Delivery.Receipt
		got, err := c.pendingReviewSource(t.Context(), a, result.EvidenceSHA256)
		if (err == nil) != tc.valid || (tc.valid && got != *result.Review) {
			t.Fatalf("state %s, cancelling %v: got %+v, %v", tc.state, tc.cancelling, got, err)
		}
		if _, err := c.pendingReviewSource(t.Context(), a, result.Review.VerificationSHA256); err == nil {
			t.Fatalf("state %s returned a different review than requested", tc.state)
		}
	}
	a := passingReviewAdmission("WAITING_DECISION", deadline)
	result := a.Delivery.Receipt
	result.Outcome = contracts.DeliveryRejected
	if _, err := c.pendingReviewSource(t.Context(), a, result.EvidenceSHA256); err == nil {
		t.Fatal("a rejected stage supplied passing source")
	}
	result.Outcome = contracts.DeliveryAccepted
	result.Review.CandidateRevision = "other-candidate"
	if _, err := c.pendingReviewSource(t.Context(), a, result.EvidenceSHA256); err == nil {
		t.Fatal("changed review receipt retained its original evidence identity")
	}
}

func TestPendingReviewSourceConfirmsExactDecisionWindow(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	expires := now.Add(time.Minute)
	a := passingReviewAdmission("WAITING_DECISION", expires)
	stage := a.Delivery.Receipt
	for _, tc := range []struct {
		name     string
		response any
		queryErr error
	}{
		{name: "recorded decision with unchanged status", response: time.Time{}},
		{name: "expired window with unchanged status", response: now},
		{name: "deadline outside enrollment", response: expires.Add(time.Second)},
		{name: "invalid query response", response: "not a deadline"},
		{name: "unavailable query", queryErr: errors.New("query unavailable")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queries := 0
			c := Controller{enrollment: contracts.Enrollment{ExpiresAt: expires}, now: func() time.Time { return now },
				client: reviewDeadlineClient{query: func(_ context.Context, workflowID, runID, queryType string, args ...interface{}) (converter.EncodedValue, error) {
					if workflowID != a.Run.WorkflowID || runID != a.Run.RunID || queryType != workflows.DeliveryDecisionDeadlineQuery ||
						!slices.Equal(args, []any{stage.CallSHA256, stage.EvidenceSHA256}) {
						t.Fatal("review deadline query was not bound to the exact stage and run")
					}
					queries++
					if queries == 1 {
						return reviewDeadlineValue(t, expires), nil
					}
					if tc.queryErr != nil {
						return nil, tc.queryErr
					}
					return reviewDeadlineValue(t, tc.response), nil
				}}}
			beforeRead, err := c.pendingReviewSource(t.Context(), a, stage.EvidenceSHA256)
			if err != nil || beforeRead != *stage.Review {
				t.Fatalf("open decision refused: %+v, %v", beforeRead, err)
			}
			beforeDisclosure, err := c.pendingReviewSource(t.Context(), a, stage.EvidenceSHA256)
			if err == nil || beforeDisclosure != (contracts.DeliveryReviewInput{}) || queries != 2 {
				t.Fatalf("stale status returned review material: %+v, %v (queries: %d)", beforeDisclosure, err, queries)
			}
		})
	}
}

func TestPendingReviewSourceRejectsExpiredClarification(t *testing.T) {
	now := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	deadline := now.Add(time.Minute)
	a := passingReviewAdmission("WAITING_CLARIFICATION", deadline)
	c := Controller{now: func() time.Time { return now }}
	digest := a.Delivery.Receipt.EvidenceSHA256
	if _, err := c.pendingReviewSource(t.Context(), a, digest); err != nil {
		t.Fatalf("open clarification refused: %v", err)
	}
	now = deadline
	got, err := c.pendingReviewSource(t.Context(), a, digest)
	if err == nil || got != (contracts.DeliveryReviewInput{}) {
		t.Fatalf("expired clarification returned review material: %+v, %v", got, err)
	}
}

func TestReviewSourceRefusesForeignDeliveryConfigBeforeLookup(t *testing.T) {
	c := Controller{enrollment: contracts.Enrollment{Delivery: &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("other enrollment"))}}}
	got, err := c.OperatorReviewSource(t.Context(), contracts.EnrollmentReceipt{}, contracts.Manifest{DeliverCandidate: true},
		"child", contracts.SHA256([]byte("evidence")), ClampDeliveryConfig{CandidateRoot: t.TempDir()})
	if err == nil || got != (contracts.OperatorReviewSource{}) {
		t.Fatalf("foreign configuration returned source: %+v, %v", got, err)
	}
}

func TestRetainedReviewSourceRequiresExactCompletedHandoff(t *testing.T) {
	a := passingReviewAdmission("SUCCEEDED", time.Time{})
	d := a.Delivery
	view := *d.Receipt.Review
	d.Call.Stage = contracts.DeliveryHandoff
	d.Call.Predecessor = d.Receipt.EvidenceSHA256
	result := stageResult(d.Call, contracts.DeliveryAccepted, d.Call.Candidate, view)
	result.Artifact = &view.Bundle
	result.Review = &view
	d.Receipt = &result
	a.Artifact = result.Artifact
	if got, err := retainedReviewSource(a, result.EvidenceSHA256); err != nil || got != view {
		t.Fatalf("retained handoff did not return the reviewed input: %+v, %v", got, err)
	}
	for _, tc := range []struct {
		name   string
		change func(*contracts.Admission, *contracts.DeliveryProgress)
	}{
		{"different evidence", func(_ *contracts.Admission, p *contracts.DeliveryProgress) { p.Receipt = nil }},
		{"missing artifact", func(a *contracts.Admission, _ *contracts.DeliveryProgress) { a.Artifact = nil }},
		{"still finalizing", func(a *contracts.Admission, d *contracts.DeliveryProgress) {
			a.State, d.State = "FINALIZING", "FINALIZING"
		}},
		{"cancelled", func(_ *contracts.Admission, d *contracts.DeliveryProgress) { d.CancellationRequested = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed, p := a, *d
			changed.Delivery = &p
			tc.change(&changed, &p)
			if got, err := retainedReviewSource(changed, result.EvidenceSHA256); err == nil || got != (contracts.DeliveryReviewInput{}) {
				t.Fatalf("retained source was available without an exact completed handoff: %+v, %v", got, err)
			}
		})
	}
	if got, err := retainedReviewSource(a, view.VerificationSHA256); err == nil || got != (contracts.DeliveryReviewInput{}) {
		t.Fatalf("retained source accepted a different receipt: %+v, %v", got, err)
	}
}
