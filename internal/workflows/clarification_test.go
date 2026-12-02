package workflows_test

import (
	"context"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/testsuite"
)

func TestDeliveryClarificationExpiryStopsWithoutHandoff(t *testing.T) {
	env, in, _ := deliveryTest(t)
	in.Manifest.RequireClarification = true
	in.Enrollment.ExpiresAt = in.Manifest.IssuedAt.Add(time.Minute)
	in.RequestDigest, _ = contracts.Digest(in.Manifest)
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		if step.Call.Stage == contracts.DeliveryHandoff {
			t.Error("expired clarification scheduled handoff")
		}
		return deliveryResult(step.Call, contracts.DeliveryAccepted), nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "WAITING_CLARIFICATION" || p.Question == nil || p.Question.ExpiresAt != in.Enrollment.ExpiresAt ||
			p.Validate(in, p.Call.Run) != nil {
			t.Errorf("unexpected pending clarification: %+v", p)
		}
	}, 20*time.Second)
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	if out.Progress.State != "FAILED" || out.Progress.Question != nil || len(out.Progress.Clarifications) != 0 || out.Evidence != nil {
		t.Fatalf("expired clarification advanced the run: %+v", out)
	}
}

func TestDeliveryClarificationCannotCrossToRepairedCandidate(t *testing.T) {
	env, in, store := deliveryTest(t)
	in.Manifest.RequireClarification = true
	in.RequestDigest, _ = contracts.Digest(in.Manifest)
	registerActivity(env, in.Enrollment.EvidenceRoot, store)
	var review *contracts.DeliveryReviewInput
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		result := deliveryResult(step.Call, contracts.DeliveryAccepted)
		switch step.Call.Stage {
		case contracts.DeliveryReview:
			review = result.Review
		case contracts.DeliveryHandoff:
			result.Review, result.Artifact, result.EvidenceSHA256 = review, &review.Bundle, step.Call.Predecessor
		}
		return result, nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	var first, second contracts.ClarificationReceipt
	var repair, approve decisionResult
	var good, rebel, stale, fresh, duplicate replyResult
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		first = replyFor(p, "answer-first")
		rebelReceipt := first
		rebelReceipt.Question.Candidate = "another-candidate"
		rebelReceipt.Reply.QuestionSHA256, _ = contracts.Digest(rebelReceipt.Question)
		submitReply(t, env, in, "foreign", rebelReceipt, &rebel)
		submitReply(t, env, in, "first", first, &good)
	}, 10*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "WAITING_DECISION" || p.Call.Attempt != 1 || p.Validate(in, p.Call.Run) != nil {
			t.Errorf("first reply did not reopen decision: %+v", p)
		}
		submitDeliveryDecision(t, env, in, "repair", deliveryDecision("repair-one", contracts.DeliveryRepair, p), &repair)
	}, 20*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "WAITING_CLARIFICATION" || p.Question == nil || p.Call.Attempt != 2 ||
			p.Question.Candidate == first.Question.Candidate || p.Validate(in, p.Call.Run) != nil {
			t.Errorf("repair reused prior clarification: %+v", p)
		}
		submitReply(t, env, in, "duplicate", first, &duplicate)
		old := first
		old.Reply.ID = "stale-new-id"
		submitReply(t, env, in, "stale", old, &stale)
		second = replyFor(p, "answer-repair")
		submitReply(t, env, in, "second", second, &fresh)
	}, 30*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "WAITING_DECISION" || p.Call.Attempt != 2 || p.Validate(in, p.Call.Run) != nil {
			t.Errorf("fresh candidate could not receive its own decision: %+v", p)
		}
		submitDeliveryDecision(t, env, in, "approval", deliveryDecision("approve", contracts.DeliveryApprove, p), &approve)
	}, 40*time.Second)
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	if !good.called || good.err != nil || !fresh.called || fresh.err != nil || !duplicate.called || duplicate.err != nil ||
		!rebel.called || rebel.err == nil || !stale.called || stale.err == nil ||
		!repair.called || repair.err != nil || !approve.called || approve.err != nil {
		t.Fatalf("unexpected clarification or review responses: %+v %+v %+v %+v %+v %+v %+v",
			good, fresh, duplicate, rebel, stale, repair, approve)
	}
	receipts := out.Progress.Clarifications
	if out.Progress.State != "SUCCEEDED" || len(receipts) != 2 || receipts[0] != first || receipts[1] != second ||
		out.Progress.Validate(in, out.Progress.Call.Run) != nil {
		t.Fatalf("handoff lost accepted clarification evidence: %+v", out)
	}
}

type replyResult struct {
	called bool
	err    error
}

func replyFor(p contracts.DeliveryProgress, id string) contracts.ClarificationReceipt {
	return contracts.ClarificationReceipt{Question: *p.Question,
		Reply: contracts.ClarificationReply{ID: id, Action: contracts.ContinueCandidate,
			QuestionSHA256: p.QuestionSHA256, NotesSHA256: contracts.SHA256([]byte("private reply"))},
		RecordSHA256: contracts.SHA256([]byte("durable evidence"))}
}

func submitReply(t *testing.T, env *testsuite.TestWorkflowEnvironment, in contracts.FixtureInput, id string,
	reply contracts.ClarificationReceipt, result *replyResult) {
	t.Helper()
	err := env.UpdateWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryClarificationUpdate, id, &testsuite.TestUpdateCallback{
		OnAccept: func() {},
		OnReject: func(err error) { result.called, result.err = true, err },
		OnComplete: func(value interface{}, err error) {
			result.called, result.err = true, err
			if err == nil && value != reply {
				t.Errorf("clarification did not return exact receipt: %+v", value)
			}
		},
	}, reply)
	if err != nil {
		t.Error(err)
	}
}
