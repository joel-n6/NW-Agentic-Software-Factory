package main

import (
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewSummaryRanksOnlyProvedEvidence(t *testing.T) {
	manifest, admission, _ := reviewSummaryFixture(t)
	progress := admission.Delivery
	pending := summarizeReview(manifest, admission)
	if pending.Decision != "hold" || pending.Diff.Access != "review-source" ||
		pending.Checks[0].Name != "Owner decision" || pending.Checks[1].Status != "unavailable" ||
		pending.Checks[2].Status != "passed" || pending.Checks[2].EvidenceSHA256 != progress.Call.Predecessor {
		t.Fatalf("pending review controls and check order: %+v", pending)
	}
	verifyCall := progress.Call
	verifyCall.Stage = contracts.DeliveryVerify
	for _, test := range []struct {
		name, reason, result string
	}{
		{"unconfirmed cause", "", "unconfirmed"},
		{"proved stdout limit", contracts.PythonStdoutLimit, "failed"},
	} {
		t.Run(test.name, func(t *testing.T) {
			callHash, _ := contracts.Digest(verifyCall)
			rejection := contracts.DeliveryStageResult{
				CallSHA256: callHash, Candidate: verifyCall.Candidate, Outcome: contracts.DeliveryRejected,
				EvidenceSHA256: strings.Repeat("3", 64), FailureReason: test.reason,
			}
			proof := contracts.DeliveryProgress{State: "FAILED", Call: verifyCall, Receipt: &rejection}
			failed := admission
			failed.State, failed.Delivery = proof.State, &proof
			summary := summarizeReview(manifest, failed)
			if summary.Decision != "hold" || summary.Diff.Access != "unavailable" ||
				summary.Checks[0].Name != "Isolated behavioral verifier" || summary.Checks[0].Status != test.result {
				t.Fatalf("rejection promoted or obscured: %+v", summary)
			}
		})
	}
	for _, state := range []string{"CANCEL_REQUESTED", "UNKNOWN"} {
		t.Run(state, func(t *testing.T) {
			uncertain := admission
			uncertain.State = state
			summary := summarizeReview(manifest, uncertain)
			if summary.Decision != "hold" || summary.Diff.Access != "unavailable" || summary.Checks[0].Status != "unconfirmed" {
				t.Fatalf("reported a ready review when the recorded parent state was %s: %+v", state, summary)
			}
			matchingProgress := *progress
			matchingProgress.State = state
			uncertain.Delivery = &matchingProgress
			summary = summarizeReview(manifest, uncertain)
			if summary.Decision != "hold" || summary.Diff.Access != "unavailable" || summary.Checks[0].Status != "unconfirmed" {
				t.Fatalf("reported a ready review while the delivery was %s: %+v", state, summary)
			}
		})
	}
	cancelled := admission
	cancelProgress := *progress
	cancelProgress.CancellationRequested = true
	cancelled.Delivery = &cancelProgress
	if summary := summarizeReview(manifest, cancelled); summary.Decision != "hold" || summary.Diff.Access != "unavailable" {
		t.Fatalf("reported source access in a cancelling delivery: %+v", summary)
	}
}

func TestReviewSummaryKeepsRepairAndCompletedCandidateSeparate(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	review := admission.Delivery
	repairCall := review.Call
	repairCall.Stage, repairCall.Attempt = contracts.DeliveryBuild, 2
	repair := admission
	repair.State = "RUNNING"
	repair.Delivery = &contracts.DeliveryProgress{State: repair.State, Call: repairCall}
	current := summarizeReview(manifest, repair)
	if current.Attempt != 2 || current.CandidateRevision != "" || current.Decision != "hold" ||
		current.Checks[0].Status != "not_run" || current.Diff.Access != "unavailable" {
		t.Fatalf("repair input advertised as the next candidate: %+v", current)
	}
	stopped := *repair.Delivery
	stopped.State = "STOPPED"
	repair.State, repair.Delivery = stopped.State, &stopped
	current = summarizeReview(manifest, repair)
	if current.Attempt != 2 || current.CandidateRevision != "" || current.Decision != "hold" ||
		current.Checks[0].Status != "not_run" || current.Diff.Access != "unavailable" {
		t.Fatalf("stopped repair advertised its previous candidate: %+v", current)
	}
	accepted := reviewSummaryCompletedAdmission(t, admission, source)
	done := summarizeReview(manifest, accepted)
	if done.Decision != "local_handoff_recorded" || done.CandidateRevision != source.Review.CandidateRevision ||
		done.HandoffEvidenceSHA256 != accepted.Artifact.SHA256 || done.Diff.ReviewEvidenceSHA256 != source.EvidenceSHA256 ||
		done.Diff.Access != "retained-handoff" || done.Diff.BundleSHA256 != source.Review.Bundle.SHA256 ||
		done.Checks[0].Name != "External CI" || done.Checks[1].Status != "passed" || done.Checks[2].Status != "passed" {
		t.Fatalf("completed local handoff evidence: %+v", done)
	}
	accepted.Artifact = nil
	if unsupported := summarizeReview(manifest, accepted); unsupported.Decision != "hold" || unsupported.Diff.Access != "unavailable" {
		t.Fatalf("claimed a completed handoff without the retained evidence pointer: %+v", unsupported)
	}
}

func reviewSummaryCompletedAdmission(t *testing.T, accepted contracts.Admission, source contracts.OperatorReviewSource) contracts.Admission {
	t.Helper()
	accepted.State = "SUCCEEDED"
	accepted.Artifact = &contracts.Artifact{RelativePath: "private/evidence", Size: 128, SHA256: strings.Repeat("4", 64)}
	handoff := *accepted.Delivery
	handoff.State, handoff.Call.Stage = accepted.State, contracts.DeliveryHandoff
	handoff.Call.Predecessor = source.EvidenceSHA256
	handoff.Call.Decision = &contracts.DeliveryDecision{
		ID: "owner-decision", Action: contracts.DeliveryApprove, Run: handoff.Call.Run,
		RequestSHA256: handoff.Call.RequestSHA256, Candidate: handoff.Call.Candidate,
		EvidenceSHA256: source.EvidenceSHA256, FindingsSHA256: strings.Repeat("5", 64),
	}
	stage := *handoff.Receipt
	stage.Artifact = &source.Review.Bundle
	stage.CallSHA256, _ = contracts.Digest(handoff.Call)
	handoff.Receipt = &stage
	accepted.Delivery = &handoff
	return accepted
}

func reviewSummaryFixture(t *testing.T) (contracts.Manifest, contracts.Admission, contracts.OperatorReviewSource) {
	t.Helper()
	m := contracts.Manifest{
		SchemaVersion: contracts.Version,
		Scope:         contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "native"},
		EpochID:       "epoch", TaskID: "task", SubmissionID: "submit", DeliverCandidate: true,
		BaseRevision: strings.Repeat("a", 40), Message: "private task instructions",
	}
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"}
	source := contracts.OperatorReviewSource{
		SchemaVersion: contracts.Version, Scope: m.Scope, Run: run,
		Before: "print('before')\n", After: "print('after')\n",
		Review: contracts.DeliveryReviewInput{
			BaseRevision: m.BaseRevision, CandidateRevision: strings.Repeat("b", 40),
			Tree: strings.Repeat("c", 40), File: "candidate.py",
			ProposalSHA256: strings.Repeat("1", 64), VerificationSHA256: strings.Repeat("2", 64),
			ObservedSHA256: strings.Repeat("3", 64),
			Bundle:         contracts.Artifact{RelativePath: "private/bundle", Size: 128, SHA256: strings.Repeat("4", 64)},
		},
	}
	source.BeforeSHA256 = contracts.SHA256([]byte(source.Before))
	source.Review.BlobSHA256 = contracts.SHA256([]byte(source.After))
	source.RequestSHA256, _ = contracts.Digest(m)
	source.EvidenceSHA256, _ = contracts.Digest(source.Review)
	now := time.Now().UTC().Truncate(time.Second)
	call := contracts.DeliveryCall{
		Scope: m.Scope, Run: run, RequestSHA256: source.RequestSHA256, ConfigSHA256: strings.Repeat("5", 64),
		BaseRevision: m.BaseRevision, File: source.Review.File, TaskSHA256: strings.Repeat("6", 64),
		Stage: contracts.DeliveryReview, Attempt: 1, IssuedAt: now, Deadline: now.Add(time.Minute),
		Predecessor: source.Review.VerificationSHA256, Candidate: source.Review.CandidateRevision,
	}
	stageHash, _ := contracts.Digest(call)
	review := contracts.DeliveryStageResult{
		CallSHA256: stageHash, EvidenceSHA256: source.EvidenceSHA256, Candidate: call.Candidate,
		Outcome: contracts.DeliveryAccepted, Review: &source.Review,
	}
	if err := call.CheckResult(review); err != nil || !source.CheckFor(m, run.RunID, source.EvidenceSHA256) {
		t.Fatalf("invalid review summary fixture: %v", err)
	}
	admission := contracts.Admission{
		SchemaVersion: contracts.Version, Scope: m.Scope, Run: run, EpochID: m.EpochID,
		TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: source.RequestSHA256,
		State: "WAITING_DECISION", Reason: "private owner notes",
		Delivery: &contracts.DeliveryProgress{State: "WAITING_DECISION", Call: call, Receipt: &review},
	}
	return m, admission, source
}
