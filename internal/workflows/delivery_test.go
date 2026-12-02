package workflows_test

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/api/enums/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/workflow"
)

func TestDeliveryRetriesAndRepairsOnlyWithExactReviewAuthority(t *testing.T) {
	env, in, store := deliveryTest(t)
	registerActivity(env, in.Enrollment.EvidenceRoot, store)
	var calls []contracts.DeliveryCall
	var review *contracts.DeliveryReviewInput
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		call := step.Call
		calls = append(calls, call)
		if len(calls) == 1 {
			return contracts.DeliveryStageResult{}, temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)
		}
		if call.Stage == contracts.DeliveryVerify && call.Attempt == 1 {
			return deliveryResult(call, contracts.DeliveryRejected), nil
		}
		result := deliveryResult(call, contracts.DeliveryAccepted)
		if call.Stage == contracts.DeliveryReview {
			review = result.Review
		}
		if call.Stage == contracts.DeliveryHandoff {
			result.Review, result.Artifact, result.EvidenceSHA256 = review, &review.Bundle, call.Predecessor
		}
		return result, nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})

	var first, repair, duplicate, stale, excess, approval decisionResult
	var repairValue contracts.DeliveryDecision
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.Call.Stage != contracts.DeliveryVerify || p.State != "WAITING_DECISION" || p.Receipt == nil {
			t.Errorf("first attempt did not wait after failed verification: %+v", p)
			return
		}
		decisionDeadline := func(call string) time.Time {
			t.Helper()
			var expiry time.Time
			value, err := env.QueryWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryDecisionDeadlineQuery,
				call, p.Receipt.EvidenceSHA256)
			if err != nil || value.Get(&expiry) != nil {
				t.Errorf("operator deadline readback failed: %v", err)
			}
			return expiry
		}
		if exact := decisionDeadline(p.Receipt.CallSHA256); !exact.Equal(calls[0].IssuedAt.Add(contracts.DeliveryWindow)) {
			t.Errorf("expected the exact delivery decision window: %s", exact)
		}
		if foreign := decisionDeadline(contracts.SHA256([]byte("another stage"))); !foreign.IsZero() {
			t.Errorf("a stale stage returned a decision window: %s", foreign)
		}
		repairValue = deliveryDecision("repair-one", contracts.DeliveryRepair, p)
		invalid := repairValue
		invalid.ID, invalid.Action = "approve-failed", contracts.DeliveryApprove
		invalid.FindingsSHA256 = contracts.SHA256([]byte("synthetic attempt to approve a failed check"))
		submitDeliveryDecision(t, env, in, "first", invalid, &first)
		submitDeliveryDecision(t, env, in, "repair", repairValue, &repair)
	}, 15*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.Call.Stage != contracts.DeliveryReview || p.Call.Attempt != 2 || p.State != "WAITING_DECISION" ||
			p.Call.Candidate == repairValue.Candidate || p.Receipt == nil {
			t.Errorf("fresh candidate did not wait for independent review decision: %+v", p)
			return
		}
		submitDeliveryDecision(t, env, in, "duplicate", repairValue, &duplicate)
		old := repairValue
		old.ID, old.Action = "stale", contracts.DeliveryApprove
		old.FindingsSHA256 = contracts.SHA256([]byte("synthetic stale candidate findings"))
		submitDeliveryDecision(t, env, in, "stale", old, &stale)
		submitDeliveryDecision(t, env, in, "excess", deliveryDecision("excess", contracts.DeliveryRepair, p), &excess)
		submitDeliveryDecision(t, env, in, "approve", deliveryDecision("approve", contracts.DeliveryApprove, p), &approval)
	}, 40*time.Second)
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	for _, invalid := range []decisionResult{first, stale, excess} {
		if !invalid.called || invalid.err == nil {
			t.Errorf("invalid decision was accepted: %+v", invalid)
		}
	}
	for _, valid := range []decisionResult{repair, duplicate, approval} {
		if !valid.called || valid.err != nil {
			t.Errorf("exact decision failed: %+v", valid)
		}
	}
	var stages []string
	for _, call := range calls {
		stages = append(stages, call.Stage)
	}
	if !reflect.DeepEqual(stages, []string{"build", "build", "commit", "verify", "build", "commit", "verify", "review-input", "handoff"}) ||
		!reflect.DeepEqual(calls[0], calls[1]) {
		t.Fatalf("unexpected stage retry or advancement: %+v", calls)
	}
	p := out.Progress
	if p.State != "SUCCEEDED" || p.Call.Attempt != 2 || out.Evidence == nil ||
		p.Call.Decision == nil || *p.Call.Decision != approval.decision {
		t.Fatalf("repaired candidate did not qualify: %+v", out)
	}
	doc, err := store.Read(t.Context(), contracts.Admission{SchemaVersion: contracts.Version, Scope: p.Call.Scope,
		EpochID: in.Manifest.EpochID, TaskID: in.Manifest.TaskID, SubmissionID: in.Manifest.SubmissionID,
		AttemptID: contracts.DeliveryAttemptID, RequestDigest: in.RequestDigest, Run: p.Call.Run, Artifact: out.Evidence})
	if err != nil || !reflect.DeepEqual(doc.Delivery, &p) {
		t.Fatalf("handoff receipt differs from durable evidence: %+v %v", doc, err)
	}
}

type decisionResult struct {
	called   bool
	decision contracts.DeliveryDecision
	err      error
}

func submitDeliveryDecision(t *testing.T, env *testsuite.TestWorkflowEnvironment, in contracts.FixtureInput,
	id string, decision contracts.DeliveryDecision, result *decisionResult) {
	t.Helper()
	err := env.UpdateWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryDecisionUpdate, id, &testsuite.TestUpdateCallback{
		OnReject: func(err error) { result.called, result.err = true, err },
		OnComplete: func(value any, err error) {
			result.called, result.err = true, err
			if err == nil {
				result.decision = value.(contracts.DeliveryDecision)
			}
		},
	}, decision)
	if err != nil {
		t.Error(err)
	}
}

func deliveryDecision(id, action string, p contracts.DeliveryProgress) contracts.DeliveryDecision {
	d := contracts.DeliveryDecision{ID: id, Action: action, Candidate: p.Receipt.Candidate,
		Run: p.Call.Run, RequestSHA256: p.Call.RequestSHA256, EvidenceSHA256: p.Receipt.EvidenceSHA256}
	if action == contracts.DeliveryApprove {
		d.FindingsSHA256 = contracts.SHA256([]byte("synthetic reviewer test findings"))
	}
	return d
}

func readDeliveryProgress(t *testing.T, env *testsuite.TestWorkflowEnvironment, in contracts.FixtureInput) contracts.DeliveryProgress {
	t.Helper()
	var p contracts.DeliveryProgress
	value, err := env.QueryWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryStatusQuery)
	if err != nil || value.Get(&p) != nil {
		t.Errorf("cannot query delivery progress: %v", err)
	}
	return p
}

func deliveryResult(c contracts.DeliveryCall, outcome string) contracts.DeliveryStageResult {
	digest, _ := contracts.Digest(c)
	result := contracts.DeliveryStageResult{CallSHA256: digest, Outcome: outcome}
	if outcome == contracts.DeliveryPending {
		return result
	}
	result.EvidenceSHA256 = digest
	result.Candidate = c.Candidate
	switch c.Stage {
	case contracts.DeliveryBuild:
		result.Candidate = ""
	case contracts.DeliveryCommit:
		result.Candidate = "candidate-one"
		if c.Attempt == 2 {
			result.Candidate = "candidate-two"
		}
	case contracts.DeliveryReview, contracts.DeliveryHandoff:
		hash := contracts.SHA256([]byte("fixed fake proof"))
		review := contracts.DeliveryReviewInput{BaseRevision: c.BaseRevision, CandidateRevision: c.Candidate,
			Tree: "candidate-tree", File: contracts.CheckFixturePath, BlobSHA256: hash,
			ProposalSHA256: hash, VerificationSHA256: hash, ObservedSHA256: hash,
			Bundle: contracts.Artifact{RelativePath: "snapshot/candidate.bundle", Size: 7, SHA256: hash}}
		if c.Stage == contracts.DeliveryReview {
			review.VerificationSHA256 = c.Predecessor
		}
		result.Review = &review
		result.EvidenceSHA256, _ = contracts.Digest(review)
		if c.Stage == contracts.DeliveryHandoff {
			result.Artifact = &review.Bundle
		}
	}
	return result
}

func deliveryTest(t *testing.T) (*testsuite.TestWorkflowEnvironment, contracts.FixtureInput, evidence.Store) {
	t.Helper()
	store := evidence.Store{Root: filepath.Join(t.TempDir(), "evidence")}
	e, m := fixtureInputs("repo-a", store.Root, time.Hour)
	e.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("enrolled-delivery-config"))}
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	m.DeliverCandidate, m.DelaySeconds = true, 0
	digest, err := contracts.Digest(m)
	if err != nil {
		t.Fatal(err)
	}
	env := testEnvironment(e)
	env.RegisterWorkflowWithOptions(workflows.Delivery, workflow.RegisterOptions{Name: workflows.DeliveryWorkflow})
	return env, contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: digest}, store
}

func deliveryParent(ctx workflow.Context, in contracts.FixtureInput) (contracts.DeliveryResult, error) {
	parent := workflow.GetInfo(ctx).WorkflowExecution
	in.Admission = &contracts.RunRef{WorkflowID: parent.ID, RunID: parent.RunID}
	ctx = workflow.WithChildOptions(ctx, workflow.ChildWorkflowOptions{
		WorkflowID: in.Manifest.WorkflowID(), TaskQueue: in.Enrollment.TaskQueue})
	var result contracts.DeliveryResult
	err := workflow.ExecuteChildWorkflow(ctx, workflows.DeliveryWorkflow, in).Get(ctx, &result)
	return result, err
}

func deliveryOutcome(t *testing.T, env *testsuite.TestWorkflowEnvironment) contracts.DeliveryResult {
	t.Helper()
	if err := env.GetWorkflowError(); err != nil {
		t.Fatal(err)
	}
	var result contracts.DeliveryResult
	if err := env.GetWorkflowResult(&result); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestDeliveryReconcilesUnknownWithoutStartingAReplacement(t *testing.T) {
	env, in, _ := deliveryTest(t)
	var launches []contracts.DeliveryCall
	var canStop atomic.Bool
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		if step.Action == contracts.DeliveryStart {
			launches = append(launches, step.Call)
			return contracts.DeliveryStageResult{}, temporal.NewTimeoutError(enums.TIMEOUT_TYPE_START_TO_CLOSE, nil)
		}
		if step.Call.Stage != contracts.DeliveryBuild || !reflect.DeepEqual(step.Call, launches[0]) {
			t.Error("unconfirmed stage scheduled a different identity")
		}
		if canStop.Load() && step.Action == contracts.DeliveryCancel {
			return deliveryResult(step.Call, contracts.DeliveryStopped), nil
		}
		return deliveryResult(step.Call, contracts.DeliveryPending), nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	signal := func(action string) {
		_ = env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryControlSignal,
			contracts.DeliveryControl{RequestSHA256: in.RequestDigest, Action: action})
	}
	env.RegisterDelayedCallback(func() {
		if p := readDeliveryProgress(t, env, in); p.State != "UNKNOWN" {
			t.Errorf("unconfirmed stage did not park: %+v", p)
		}
		signal(contracts.DeliveryCancel)
	}, 2*time.Minute)
	env.RegisterDelayedCallback(func() {
		if p := readDeliveryProgress(t, env, in); p.State != "UNKNOWN" || !p.CancellationRequested {
			t.Errorf("cancellation was not recorded, or reported as stopped without proof: %+v", p)
		}
		canStop.Store(true)
		signal(contracts.DeliveryReconcile)
	}, 3*time.Minute)
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	if len(launches) != 3 || !reflect.DeepEqual(launches[0], launches[1]) || !reflect.DeepEqual(launches[0], launches[2]) ||
		out.Progress.State != "STOPPED" || !out.Progress.CancellationRequested || out.Evidence != nil {
		t.Fatalf("unconfirmed stage advanced: %+v; launches %d", out, len(launches))
	}
}

func TestDeliveryFinalizationSurvivesLateCancelAndLostEvidenceReply(t *testing.T) {
	env, in, store := deliveryTest(t)
	var review *contracts.DeliveryReviewInput
	env.RegisterActivityWithOptions(func(_ context.Context, step contracts.DeliveryStep) (contracts.DeliveryStageResult, error) {
		call := step.Call
		result := deliveryResult(call, contracts.DeliveryAccepted)
		switch call.Stage {
		case contracts.DeliveryReview:
			review = result.Review
		case contracts.DeliveryHandoff:
			result.Review, result.Artifact, result.EvidenceSHA256 = review, &review.Bundle, call.Predecessor
		}
		return result, nil
	}, activity.RegisterOptions{Name: workflows.DeliveryActivity})
	var calls atomic.Int32
	var persisted contracts.Artifact
	env.RegisterActivityWithOptions(func(ctx context.Context, w contracts.EvidenceWrite) (contracts.Artifact, error) {
		a, err := store.Write(ctx, w.Document)
		if err != nil {
			return a, err
		}
		if count := calls.Add(1); count <= 3 {
			if count == 1 {
				persisted = a
			}
			return contracts.Artifact{}, errors.New("simulated lost reply after durable publication")
		}
		if a != persisted {
			return contracts.Artifact{}, errors.New("different artifact after reconciliation")
		}
		return a, nil
	}, activity.RegisterOptions{Name: workflows.WriteEvidenceActivity})
	signal := func(action string) {
		t.Helper()
		if err := env.SignalWorkflowByID(in.Manifest.WorkflowID(), workflows.DeliveryControlSignal,
			contracts.DeliveryControl{RequestSHA256: in.RequestDigest, Action: action}); err != nil {
			t.Error(err)
		}
	}
	var approval decisionResult
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		submitDeliveryDecision(t, env, in, "approve", deliveryDecision("confirm", contracts.DeliveryApprove, p), &approval)
	}, 15*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "FINALIZING" || p.Call.Stage != contracts.DeliveryHandoff {
			t.Errorf("unexpected state during evidence retry: %+v", p)
		}
		signal(contracts.DeliveryCancel)
	}, 16*time.Second)
	env.RegisterDelayedCallback(func() {
		p := readDeliveryProgress(t, env, in)
		if p.State != "UNKNOWN" || p.CancellationRequested || p.Call.Stage != contracts.DeliveryHandoff ||
			p.Receipt == nil || p.Receipt.Outcome != contracts.DeliveryAccepted {
			t.Errorf("late cancellation hid durable handoff rather than awaiting reconciliation: %+v", p)
		}
		signal(contracts.DeliveryReconcile)
	}, 30*time.Second)
	env.ExecuteWorkflow(deliveryParent, in)
	out := deliveryOutcome(t, env)
	if !approval.called || approval.err != nil || out.Progress.State != "SUCCEEDED" ||
		out.Evidence == nil || *out.Evidence != persisted || calls.Load() != 4 {
		t.Fatalf("same handoff did not succeed after evidence reconciliation: %+v %+v %d", approval, out, calls.Load())
	}
}
