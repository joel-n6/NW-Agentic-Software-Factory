package control

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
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

func pendingVerifierFixture(t *testing.T, task *contracts.PublicFileTask) (*Controller, ClampDeliveryConfig, contracts.DeliveryCall, contracts.DeliveryReviewInput) {
	t.Helper()
	ctx := t.Context()
	file := contracts.CheckFixturePath
	if task != nil {
		file = task.File
	}
	e, manifest, root := clampTestTaskAt(t, file)
	call := contracts.DeliveryCall{
		Scope: e.Scope, Run: contracts.RunRef{WorkflowID: manifest.WorkflowID(), RunID: "child-run"},
		Stage: contracts.DeliveryReview, BaseRevision: e.BaseRevision, Attempt: 1,
	}
	ref := deliveryLaunch(call, "builder")
	prepared, err := candidate.Prepare(ctx, root, e, ref)
	if err != nil {
		t.Fatal(err)
	}
	text := []byte("def clamp_percent(value):\n    return min(100, max(0, value))\n")
	proposal, err := candidate.ApplyProposal(ctx, root, e, ref, candidate.ProposalScope{
		SchemaVersion: contracts.Version, Launch: ref, EnrollmentSHA256: prepared.Binding.EnrollmentSHA256,
		BaseRevision: e.BaseRevision, WorkspaceSHA256: prepared.WorkspaceSHA256, BaseTree: prepared.Tree,
		File: file, PreimageSHA256: contracts.SHA256([]byte(clampBase)),
	}, candidate.ProposalArtifact{Launch: ref, Text: text, SHA256: contracts.SHA256(text), Source: candidate.WorkerProposal})
	if err != nil {
		t.Fatal(err)
	}
	call.Candidate = proposal.CandidateRevision
	cfg := ClampDeliveryConfig{Task: task, CandidateRoot: root, Verifier: lima.WorkerConfig{StateRoot: clampPrivateRoot(t)}}
	cfg.VerifierTarget = contracts.WorkerTarget{RunnerID: "verifier", BootID: "boot"}
	digest := func(v any) string {
		t.Helper()
		pin, err := contracts.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return pin
	}
	check := (ClampDelivery{Task: task}).candidateCheck(proposal)
	now := time.Now().UTC()
	request := contracts.LaunchRequest{
		SchemaVersion: contracts.Version, Ref: deliveryLaunch(call, "verifier"), Kind: contracts.KindFixture,
		IssuedAt: now, Deadline: now.Add(time.Minute), RunnerID: "verifier", BootID: "boot",
		OutputLimit: 4096, Verification: &check, PolicySHA256: policy.Digest(),
	}
	observed := contracts.SHA256([]byte("passing verifier output"))
	service := worker.Service{Root: cfg.Verifier.StateRoot, Runner: pendingVerifierTestRunner{observed: observed},
		Authorize: func(_ context.Context, req contracts.LaunchRequest) (*contracts.LaunchAuthorization, error) {
			return &contracts.LaunchAuthorization{SchemaVersion: contracts.Version, Allowed: true,
				RequestSHA256: digest(req), PolicySHA256: req.PolicySHA256, GrantSHA256: observed,
				FactsSHA256: observed, DecisionSHA256: observed}, nil
		}}
	record, err := service.Start(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	call.Predecessor = digest(record)
	view := contracts.DeliveryReviewInput{
		BaseRevision: proposal.Scope.BaseRevision, CandidateRevision: proposal.CandidateRevision,
		ParentRevision: proposal.Scope.ParentRevision, Tree: proposal.Tree, File: proposal.Scope.File,
		BlobSHA256: proposal.OutputSHA256, ProposalSHA256: digest(proposal), VerificationSHA256: call.Predecessor,
		ObservedSHA256: observed,
	}
	c := Controller{enrollment: e}
	return &c, cfg, call, view
}

func TestVerifyPendingCandidateBindsAppliedProposalAndTerminalVerifier(t *testing.T) {
	ctx := t.Context()
	c, cfg, call, view := pendingVerifierFixture(t, nil)
	if err := c.verifyPendingCandidate(ctx, cfg, call, view); err != nil || !c.checkPendingVerifierEvidence(ctx, cfg, call, view) {
		t.Fatalf("known legacy review could not be verified: %v", err)
	}
	for _, changed := range []contracts.WorkerTarget{{RunnerID: "builder", BootID: "boot"}, {RunnerID: "verifier", BootID: "other"}} {
		wrong := cfg
		wrong.VerifierTarget = changed
		if c.verifyPendingCandidate(ctx, wrong, call, view) == nil {
			t.Fatal("accepted a result from a different verifier or boot")
		}
	}
	other := contracts.SHA256([]byte("different evidence"))
	for _, tc := range []struct {
		name   string
		change func(*contracts.DeliveryCall, *contracts.DeliveryReviewInput)
	}{
		{"base", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.BaseRevision = other }},
		{"parent", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.ParentRevision = other }},
		{"candidate", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.CandidateRevision = other }},
		{"tree", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.Tree = other }},
		{"file", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.File = "other.py" }},
		{"blob", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.BlobSHA256 = other }},
		{"proposal", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.ProposalSHA256 = other }},
		{"verifier", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.VerificationSHA256 = other }},
		{"stored verifier", func(c *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) {
			c.Predecessor, v.VerificationSHA256 = other, other
		}},
		{"observation", func(_ *contracts.DeliveryCall, v *contracts.DeliveryReviewInput) { v.ObservedSHA256 = other }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changedCall, changedView := call, view
			tc.change(&changedCall, &changedView)
			if err := c.verifyPendingCandidate(t.Context(), cfg, changedCall, changedView); err == nil ||
				c.checkPendingVerifierEvidence(t.Context(), cfg, changedCall, changedView) {
				t.Fatal("changed review still verified")
			}
		})
	}
}

type pendingVerifierTestRunner struct {
	worker.Runner
	observed string
}

func (r pendingVerifierTestRunner) Start(_ context.Context, in contracts.LaunchInvocation) (contracts.RunnerObservation, error) {
	checkSHA256, err := contracts.Digest(in.Request.Verification)
	if err != nil {
		return contracts.RunnerObservation{}, err
	}
	exit := 0
	return contracts.RunnerObservation{
		Ref: in.Request.Ref, RequestDigest: in.RequestDigest, RunnerID: in.Request.RunnerID, BootID: in.Request.BootID,
		UnitName: in.UnitName, InvocationID: "test-invocation", State: contracts.LaunchExited,
		ObservedAt: time.Now().UTC(), ExitCode: &exit,
		Output:       contracts.OutputSummary{Status: contracts.OutputCaptured, StdoutBytes: 23, StdoutSHA256: r.observed},
		StopProof:    &contracts.StopProof{UnitAbsent: true, CgroupAbsent: true, StartFenced: true},
		Verification: &contracts.CandidateCheckResult{BindingSHA256: checkSHA256, Verdict: "passed", ObservedSHA256: r.observed},
	}, nil
}
