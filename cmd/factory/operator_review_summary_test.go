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
				summary.Checks[0].Name != "Isolated behavioral verifier" || summary.Checks[0].Status != test.result ||
				checkInReview(summary, gitReviewCheck).Status != "not_run" {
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
	rejected := *repair.Delivery
	rejected.State = "FAILED"
	callSHA, _ := contracts.Digest(rejected.Call)
	rejectionSHA := contracts.SHA256([]byte("build-stage rejection"))
	rejected.Receipt = &contracts.DeliveryStageResult{CallSHA256: callSHA, Outcome: contracts.DeliveryRejected,
		EvidenceSHA256: rejectionSHA}
	repair.State, repair.Delivery = rejected.State, &rejected
	current = summarizeReview(manifest, repair)
	if current.CandidateRevision != "" || current.Checks[0].Name != "Candidate build" ||
		current.Checks[0].Status != "failed" || current.Checks[0].EvidenceSHA256 != rejectionSHA ||
		checkInReview(current, behavioralVerifierCheck).Status != "not_run" {
		t.Fatalf("build rejection lost its evidence or promoted repair input: %+v", current)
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

func TestReviewSummaryShowsPendingGitReviewDuringSnapshot(t *testing.T) {
	manifest, admission, _ := reviewSummaryFixture(t)
	admission.State, admission.Delivery.State, admission.Delivery.Receipt = "RUNNING", "RUNNING", nil
	got := summarizeReview(manifest, admission)
	git := checkInReview(got, gitReviewCheck)
	if got.Decision != "hold" || got.Diff.Access != "unavailable" || !git.RequiredForLocalHandoff ||
		git.Status != "pending" || git.EvidenceSHA256 != "" {
		t.Fatalf("pending snapshot lost its required Git check: %+v", got)
	}
}

func TestReviewSummaryShowsRecordedApprovalBeforeHandoffCompletes(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	admission = reviewSummaryCompletedAdmission(t, admission, source)
	admission.State, admission.Delivery.State = "RUNNING", "RUNNING"
	admission.Artifact, admission.Delivery.Receipt = nil, nil
	got := summarizeReview(manifest, admission)
	ownerSHA, _ := contracts.Digest(*admission.Delivery.Call.Decision)
	verifier, owner, handoff := checkInReview(got, behavioralVerifierCheck), checkInReview(got, ownerDecisionCheck),
		checkInReview(got, "Retained handoff")
	if got.Decision != "owner_approved_handoff_pending" || got.Diff.Access != "unavailable" || got.HandoffEvidenceSHA256 != "" ||
		verifier.Status != "passed" || verifier.EvidenceSHA256 != "" || owner.Status != "passed" ||
		owner.EvidenceSHA256 != ownerSHA || checkInReview(got, gitReviewCheck).EvidenceSHA256 != source.EvidenceSHA256 ||
		handoff.Status != "pending" || handoff.EvidenceSHA256 != "" ||
		got.Checks[0].Name != handoff.Name {
		t.Fatalf("recorded approval and incomplete handoff were not kept separate: %+v", got)
	}
	admission.Delivery.Call.Decision.Candidate = "another-candidate"
	bad := summarizeReview(manifest, admission)
	if bad.Decision != "hold" || checkInReview(bad, ownerDecisionCheck).Status != "pending" {
		t.Fatalf("invalid approval contributed to report: %+v", bad)
	}
	manifest, admission, source = reviewSummaryFixture(t)
	admission = reviewSummaryCompletedAdmission(t, admission, source)
	admission.State, admission.Delivery.State, admission.Artifact = "FINALIZING", "FINALIZING", nil
	if got := summarizeReview(manifest, admission); got.Decision != "owner_approved_handoff_pending" ||
		got.Diff.Access != "unavailable" || got.HandoffEvidenceSHA256 != "" || got.Checks[0].Status != "pending" ||
		got.Checks[0].Name != "Retained handoff" || got.Checks[0].EvidenceSHA256 != "" {
		t.Fatalf("writing final evidence concealed the recorded approval or claimed a handoff: %+v", got)
	}
}

func TestReviewSummaryKeepsApprovalWhenHandoffIsInterrupted(t *testing.T) {
	for _, tc := range []struct {
		state, decision string
		cancelling      bool
	}{
		{"UNKNOWN", "owner_approved_handoff_unconfirmed", false},
		{"CANCEL_REQUESTED", "owner_approved_handoff_unconfirmed", true},
		{"RUNNING", "owner_approved_handoff_unconfirmed", true},
		{"STOPPED", "hold", true},
		{"FAILED", "hold", false},
	} {
		t.Run(tc.state, func(t *testing.T) {
			manifest, admission, source := reviewSummaryFixture(t)
			admission = reviewSummaryCompletedAdmission(t, admission, source)
			admission.State, admission.Delivery.State = tc.state, tc.state
			admission.Artifact, admission.Delivery.Receipt = nil, nil
			admission.Delivery.CancellationRequested = tc.cancelling
			got := summarizeReview(manifest, admission)
			verifier, owner := checkInReview(got, behavioralVerifierCheck), checkInReview(got, ownerDecisionCheck)
			ownerSHA, _ := contracts.Digest(*admission.Delivery.Call.Decision)
			if got.RecordedState != tc.state || got.Decision != tc.decision || got.Diff.Access != "unavailable" ||
				got.HandoffEvidenceSHA256 != "" || got.CandidateRevision != source.Review.CandidateRevision ||
				owner.Name != ownerDecisionCheck || owner.Status != "passed" || owner.EvidenceSHA256 != ownerSHA ||
				checkInReview(got, gitReviewCheck).EvidenceSHA256 != source.EvidenceSHA256 ||
				verifier.Name != behavioralVerifierCheck || verifier.Status != "passed" || verifier.EvidenceSHA256 != "" {
				t.Fatalf("interrupted handoff changed the recorded approval: %+v", got)
			}
			if tc.decision == "owner_approved_handoff_unconfirmed" &&
				(got.Checks[0].Name != "Retained handoff" || got.Checks[0].Status != "unconfirmed") {
				t.Fatalf("interrupted handoff omitted the blocked local check: %+v", got)
			}
			if (tc.state == "STOPPED" || tc.state == "FAILED") &&
				(got.Checks[0].Name != "Retained handoff" || got.Checks[0].Status != strings.ToLower(tc.state) ||
					!got.Checks[0].RequiredForLocalHandoff) {
				t.Fatalf("terminal handoff omitted the required outcome: %+v", got)
			}
		})
	}
	manifest, admission, source := reviewSummaryFixture(t)
	admission = reviewSummaryCompletedAdmission(t, admission, source)
	admission.State, admission.Delivery.State = "UNKNOWN", "UNKNOWN"
	got := summarizeReview(manifest, admission)
	if got.Checks[0].Name != "Retained handoff" || got.Checks[0].Status != "unconfirmed" ||
		!strings.Contains(got.Checks[0].Detail, "Final evidence persistence") || got.HandoffEvidenceSHA256 != "" {
		t.Fatalf("lost the accepted stage or claimed persistence from a parked handoff: %+v", got)
	}
	admission.Delivery.Call.Run.RunID = "foreign"
	admission.Delivery.Call.Decision.Run = admission.Delivery.Call.Run
	got = summarizeReview(manifest, admission)
	if got.Decision != "hold" {
		t.Fatalf("reported approval for a different run: %+v", got)
	}
}

func TestReviewSummaryShowsUnknownRequiredChecksWithoutProgress(t *testing.T) {
	manifest, admission, _ := reviewSummaryFixture(t)
	manifest.RequireClarification = true
	admission.State, admission.Delivery = "UNKNOWN", nil
	got := summarizeReview(manifest, admission)
	for _, name := range []string{gitReviewCheck, ownerClarificationCheck} {
		check := checkInReview(got, name)
		if check.Status != "unconfirmed" || !check.RequiredForLocalHandoff || check.EvidenceSHA256 != "" {
			t.Fatalf("unknown delivery supplied an unsupported outcome for %s: %+v", name, got)
		}
	}
}

func TestReviewSummaryPreservesReservedRepairAttemptWithUnknownProgress(t *testing.T) {
	manifest, admission, _ := reviewSummaryFixture(t)
	admission.State, admission.Delivery = "UNKNOWN", nil
	admission.DraftRepair = &contracts.DraftRepair{OriginalRun: admission.Run}
	got := summarizeReview(manifest, admission)
	if got.Attempt != 2 || got.Stage != "" || got.CandidateRevision != "" || got.Decision != "hold" {
		t.Fatalf("unknown repair lost its known reservation or inferred activity: %+v", got)
	}
}

func TestReviewSummaryShowsRepairExpiryBeforeChildStarts(t *testing.T) {
	manifest, admission, _ := reviewSummaryFixture(t)
	manifest.RequireClarification = true
	admission.State, admission.Reason, admission.Delivery = "FAILED", contracts.DraftRepairExpiredReason, nil
	admission.DraftRepair = &contracts.DraftRepair{OriginalRun: admission.Run}
	got := summarizeReview(manifest, admission)
	for _, name := range []string{behavioralVerifierCheck, gitReviewCheck, ownerClarificationCheck} {
		check := checkInReview(got, name)
		if check.Status != "not_run" || !check.RequiredForLocalHandoff || check.EvidenceSHA256 != "" {
			t.Fatalf("pre-start expiry implied activity for %s: %+v", name, got)
		}
	}
	if got.Decision != "hold" || got.Attempt != 2 || got.Stage != "" || got.CandidateRevision != "" ||
		checkInReview(got, ownerDecisionCheck).Status != "unavailable" {
		t.Fatalf("pre-start expiry lost its reserved attempt or implied candidate activity: %+v", got)
	}
}

func TestReviewSummaryKeepsClarificationBoundToItsCandidate(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	manifest.RequireClarification = true
	admission.State, admission.Delivery.State = "WAITING_CLARIFICATION", "WAITING_CLARIFICATION"
	call := &admission.Delivery.Call
	q := contracts.ClarificationQuestion{Run: call.Run, RequestSHA256: call.RequestSHA256,
		ConfigSHA256: call.ConfigSHA256, Candidate: call.Candidate, ReviewSHA256: source.EvidenceSHA256,
		Attempt: call.Attempt, ExpiresAt: call.Deadline}
	qSHA, _ := contracts.Digest(q)
	admission.Delivery.Question, admission.Delivery.QuestionSHA256 = &q, qSHA
	owner := checkInReview(summarizeReview(manifest, admission), ownerClarificationCheck)
	if owner.Status != "pending" || owner.EvidenceSHA256 != qSHA || !owner.RequiredForLocalHandoff {
		t.Fatalf("pending candidate clarification missing: %+v", owner)
	}
	admission.State, admission.Delivery.State = "FAILED", "FAILED"
	admission.Delivery.Question, admission.Delivery.QuestionSHA256 = nil, ""
	if got := checkInReview(summarizeReview(manifest, admission), ownerClarificationCheck); got.Status != "unconfirmed" {
		t.Fatalf("timeout implied a clarification answer: %+v", got)
	}
	reply := contracts.ClarificationReceipt{Question: q, Reply: contracts.ClarificationReply{
		ID: "reply", Action: contracts.ContinueCandidate, QuestionSHA256: qSHA, NotesSHA256: strings.Repeat("7", 64)},
		RecordSHA256: strings.Repeat("8", 64)}
	admission.State, admission.Delivery.State = "WAITING_DECISION", "WAITING_DECISION"
	admission.Delivery.Clarifications = []contracts.ClarificationReceipt{reply}
	summary := summarizeReview(manifest, admission)
	summary.markOwnerActions(false, false)
	if checkInReview(summary, ownerClarificationCheck).OwnerAction != "" {
		t.Fatal("attributed a reply without retained evidence")
	}
	summary.markOwnerActions(false, true)
	accepted := checkInReview(summary, ownerClarificationCheck)
	if accepted.OwnerAction != "answer_clarification" || checkInReview(summary, ownerDecisionCheck).OwnerAction != "" {
		t.Fatal("clarification must remain separate from approval")
	}
	if accepted.Status != "passed" || accepted.EvidenceSHA256 != reply.RecordSHA256 {
		t.Fatalf("accepted owner clarification missing from its candidate: %+v", accepted)
	}
	call.Attempt++
	admission.Delivery.Receipt.CallSHA256, _ = contracts.Digest(*call)
	if got := checkInReview(summarizeReview(manifest, admission), ownerClarificationCheck); got.Status != "unconfirmed" {
		t.Fatalf("first-attempt reply satisfied a later attempt: %+v", got)
	}
	call.Candidate = strings.Repeat("d", 40)
	receipt := admission.Delivery.Receipt
	receipt.Candidate, receipt.Review.CandidateRevision = call.Candidate, call.Candidate
	receipt.EvidenceSHA256, _ = contracts.Digest(*receipt.Review)
	receipt.CallSHA256, _ = contracts.Digest(*call)
	if got := checkInReview(summarizeReview(manifest, admission), ownerClarificationCheck); got.Status != "unconfirmed" ||
		got.EvidenceSHA256 != "" {
		t.Fatalf("earlier candidate clarification leaked onto its repair: %+v", got)
	}
}

func checkInReview(report taskReviewSummary, name string) taskReviewCheck {
	for _, check := range report.Checks {
		if check.Name == name {
			return check
		}
	}
	return taskReviewCheck{}
}

func TestReviewSummaryKeepsRecordedGitResultAfterOwnerWindowCloses(t *testing.T) {
	manifest, admission, source := reviewSummaryFixture(t)
	admission.State, admission.Delivery.State = "FAILED", "FAILED"
	got := summarizeReview(manifest, admission)
	git := got.Checks[len(got.Checks)-1]
	if got.Decision != "hold" || got.Diff.Access != "unavailable" || got.Diff.BundleSHA256 != "" ||
		git.Name != gitReviewCheck || git.Status != "passed" || git.EvidenceSHA256 != source.EvidenceSHA256 {
		t.Fatalf("historical Git review result or closed review window was lost: %+v", got)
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
