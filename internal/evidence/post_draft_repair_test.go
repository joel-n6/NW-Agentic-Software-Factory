package evidence

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestOwnerDraftRepairConvergesAcrossConcurrencyAndRestart(t *testing.T) {
	store := Store{Root: t.TempDir()}
	if err := os.Chmod(store.Root, 0o700); err != nil {
		t.Fatal(err)
	}
	original, repair := draftRepairEvidenceFixture()
	type result struct {
		value contracts.DraftRepair
		err   error
	}
	const workers = 8
	results := make(chan result, workers)
	start := make(chan struct{})
	var idle sync.WaitGroup
	for i := range workers {
		idle.Go(func() {
			candidate := repair
			candidate.AuthorizedAt = candidate.AuthorizedAt.Add(time.Duration(i) * time.Second)
			candidate.Deadline = candidate.Deadline.Add(time.Duration(i) * time.Second)
			<-start
			exact, err := store.RecordDraftRepair(t.Context(), original, 42, candidate)
			results <- result{exact, err}
		})
	}
	close(start)
	idle.Wait()
	close(results)
	var exact contracts.DraftRepair
	for r := range results {
		if r.err != nil {
			t.Fatal(r.err)
		}
		if exact == (contracts.DraftRepair{}) {
			exact = r.value
		}
		if r.value != exact {
			t.Fatalf("retry returned different authority: %v vs %v", r.value.AuthorizedAt, exact.AuthorizedAt)
		}
	}

	// Simulate a fresh operator process resuming after the immutable record was
	// fsynced but before any Temporal update was sent.
	resumed := Store{Root: store.Root}
	shifted := repair
	shifted.AuthorizedAt = shifted.AuthorizedAt.Add(30 * time.Second)
	shifted.Deadline = shifted.Deadline.Add(30 * time.Second)
	got, err := resumed.RecordDraftRepair(t.Context(), original, 42, shifted)
	if err != nil || got != exact {
		t.Fatalf("crash lost exact authority: %+v %v", got, err)
	}

	shifted.Correction = "Change the task differently."
	if _, err := resumed.RecordDraftRepair(t.Context(), original, 42, shifted); !repairRecordError(err, contracts.CodeConflict) {
		t.Fatalf("conflicting correction: %v", err)
	}
	if _, err := resumed.RecordDraftRepair(t.Context(), original, 43, repair); !repairRecordError(err, contracts.CodeConflict) {
		t.Fatalf("foreign owner: %v", err)
	}
	successor := original
	successor.Run = contracts.RunRef{WorkflowID: exact.WorkflowID(), RunID: "repair-run"}
	successor.DraftRepair = &exact
	if err := resumed.VerifyDraftRepair(t.Context(), successor, exact); err != nil {
		t.Fatal(err)
	}
	scope, name, err := draftRepairPath(original.Scope, original.EpochID, original.Run)
	if err != nil {
		t.Fatal(err)
	}
	recordPath := filepath.Join(store.Root, scope, name, artifactName)
	data, err := os.ReadFile(recordPath)
	if err != nil {
		t.Fatal(err)
	}
	var record draftRepairRecord
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	record.OwnerUID++
	tampered, err := json.Marshal(record)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recordPath, tampered, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := resumed.VerifyDraftRepair(t.Context(), successor, exact); !repairRecordError(err, contracts.CodeEvidenceLost) {
		t.Fatalf("restore accepted altered UID: %v", err)
	}
	if _, err := resumed.RecordDraftRepair(t.Context(), original, 42, exact); !repairRecordError(err, contracts.CodeEvidenceLost) {
		t.Fatalf("retry accepted altered UID: %v", err)
	}
	if err := os.Remove(recordPath); err != nil {
		t.Fatal(err)
	}
	if err := resumed.VerifyDraftRepair(t.Context(), successor, exact); !repairRecordError(err, contracts.CodeEvidenceLost) {
		t.Fatalf("restore used missing owner proof: %v", err)
	}
}

func repairRecordError(err error, code string) bool {
	var rejection *contracts.Error
	return errors.As(err, &rejection) && rejection.Code == code
}

func draftRepairEvidenceFixture() (contracts.Admission, contracts.DraftRepair) {
	pin := strings.Repeat("a", 64)
	base, head := strings.Repeat("1", 40), strings.Repeat("2", 40)
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
	ref := contracts.RunRef{WorkflowID: "original-workflow", RunID: "original-run"}
	bundle := contracts.Artifact{RelativePath: "path/candidate.bundle", SHA256: pin, Size: 10}
	review := contracts.DeliveryReviewInput{BaseRevision: base, CandidateRevision: head, File: "minutes.py", Tree: pin,
		BlobSHA256: pin, ProposalSHA256: pin, VerificationSHA256: pin, ObservedSHA256: pin, Bundle: bundle}
	reviewPin, _ := contracts.Digest(review)
	issued := time.Date(2026, 12, 3, 20, 0, 0, 0, time.UTC)
	decision := contracts.DeliveryDecision{ID: "handoff", Action: contracts.DeliveryApprove, Run: ref,
		RequestSHA256: pin, Candidate: head, EvidenceSHA256: reviewPin, FindingsSHA256: pin}
	call := contracts.DeliveryCall{Scope: scope, Run: ref, RequestSHA256: pin, ConfigSHA256: pin, Stage: contracts.DeliveryHandoff,
		Attempt: 1, BaseRevision: base, Candidate: head, File: review.File, TaskSHA256: pin, Predecessor: reviewPin,
		IssuedAt: issued.Add(-time.Minute), Deadline: issued, Decision: &decision}
	callPin, _ := contracts.Digest(call)
	result := contracts.DeliveryStageResult{CallSHA256: callPin, Outcome: contracts.DeliveryAccepted, Candidate: head,
		EvidenceSHA256: reviewPin, Review: &review, Artifact: &bundle}
	original := contracts.Admission{SchemaVersion: contracts.Version, Scope: scope, EpochID: "epoch", Run: ref, RequestDigest: pin,
		State: "SUCCEEDED", Artifact: &bundle, Delivery: &contracts.DeliveryProgress{State: "SUCCEEDED", Call: call, Receipt: &result}}
	approval := contracts.DraftRepair{SchemaVersion: contracts.Version, OriginalRun: ref, OriginalRequestSHA256: pin,
		HandoffEvidenceSHA256: pin, OriginalReview: review, Correction: "Apply the reviewed integer boundary change.",
		OwnerUID: 42, AuthorizedAt: issued, Deadline: issued.Add(time.Minute),
		Feedback: contracts.DraftRepairFeedback{RepositoryID: "100", PullRequestID: "101", PullRequestNumber: "3", EvidenceID: "102",
			Kind: contracts.DraftRepairCheckFailure, BaseRevision: base, HeadRevision: head, EvidenceSHA256: pin, PublicationSHA256: pin}}
	return original, approval
}

// Both inputs use characters json.Marshal encodes as six-byte escapes. The
// completed repair crosses the legacy cap even though both inputs are valid.
func TestMaximumEscapedDraftRepairEvidenceRoundTrip(t *testing.T) {
	original, repair := draftRepairEvidenceFixture()
	repair.Correction = strings.Repeat("<", contracts.MaxMessage)
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	retained, err := store.RecordDraftRepair(t.Context(), original, repair.OwnerUID, repair)
	if err != nil || retained != repair {
		t.Fatalf("retain correction: %v", err)
	}
	shifted := repair
	shifted.AuthorizedAt = shifted.AuthorizedAt.Add(time.Second)
	shifted.Deadline = shifted.Deadline.Add(time.Second)
	retained, err = store.RecordDraftRepair(t.Context(), original, repair.OwnerUID, shifted)
	if err != nil || retained != repair {
		t.Fatalf("repeat owner authorization: %v", err)
	}

	doc := fixtureDocument()
	doc.Scope, doc.EpochID, doc.RequestDigest = original.Scope, original.EpochID, original.RequestDigest
	doc.BaseRevision = repair.OriginalReview.BaseRevision
	doc.Run = contracts.RunRef{WorkflowID: repair.WorkflowID(), RunID: "01234567-0123-4123-8234-0123456789ab"}
	doc.AttemptID = contracts.DeliveryAttemptID
	doc.Message = strings.Repeat("&", contracts.MaxMessage)

	view := repair.OriginalReview
	view.ParentRevision, view.CandidateRevision = view.CandidateRevision, strings.Repeat("3", 40)
	view.Bundle.RelativePath = "repair/snapshot/candidate.bundle"
	reviewDigest, err := contracts.Digest(view)
	if err != nil {
		t.Fatal(err)
	}
	call := original.Delivery.Call
	call.Run, call.Attempt, call.DraftRepair = doc.Run, 2, &repair
	call.IssuedAt, call.Deadline = repair.AuthorizedAt, repair.Deadline
	call.Candidate, call.Predecessor = view.CandidateRevision, reviewDigest
	decision := *call.Decision
	decision.Run, decision.Candidate, decision.EvidenceSHA256 = call.Run, call.Candidate, call.Predecessor
	call.Decision = &decision
	callDigest, err := contracts.Digest(call)
	if err != nil {
		t.Fatal(err)
	}
	doc.Delivery = &contracts.DeliveryProgress{State: "SUCCEEDED", Call: call, Receipt: &contracts.DeliveryStageResult{
		CallSHA256: callDigest, Outcome: contracts.DeliveryAccepted, Candidate: call.Candidate, EvidenceSHA256: reviewDigest,
		Review: &view, Artifact: &view.Bundle,
	}}
	artifact, err := store.Write(t.Context(), doc)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.Size <= maxArtifactSize || artifact.Size > maxRepairArtifactSize {
		t.Fatalf("test must exceed the old limit and fit the repair limit, got %d", artifact.Size)
	}
	reopened := Store{Root: store.Root}
	again, err := reopened.Write(t.Context(), doc)
	if err != nil || again != artifact {
		t.Fatalf("retry of large repair evidence = %+v, %v", again, err)
	}
	admitted := admission(doc, artifact)
	admitted.State, admitted.DraftRepair, admitted.Delivery = "SUCCEEDED", &repair, doc.Delivery

	// Exercise the same pretty-encoded file and bounded reader used by
	// "factory operator status" and "factory restore-check".
	checkpoint := filepath.Join(t.TempDir(), "repair-checkpoint.json")
	encoded, err := json.MarshalIndent(admitted, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(checkpoint, append(encoded, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	var restored contracts.Admission
	if err := jsoninput.Load(checkpoint, &restored); err != nil {
		t.Fatalf("read saved operator status: %v", err)
	}
	if err := reopened.VerifyDraftRepair(t.Context(), restored, repair); err != nil {
		t.Fatal(err)
	}
	read, err := reopened.Read(t.Context(), restored)
	if err != nil || read.Message != doc.Message || read.Delivery == nil || read.Delivery.Call.DraftRepair == nil ||
		*read.Delivery.Call.DraftRepair != repair {
		t.Fatalf("restore large repair evidence: %v", err)
	}

	restored.DraftRepair = nil
	_, err = reopened.Read(t.Context(), restored)
	verifyCode(t, err, contracts.CodeEvidenceLost)
	changed := repair
	changed.Correction = strings.Repeat(">", contracts.MaxMessage)
	restored.DraftRepair = &changed
	_, err = reopened.Read(t.Context(), restored)
	verifyCode(t, err, contracts.CodeEvidenceLost)
}
