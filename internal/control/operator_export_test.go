package control

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDeliveryEvidenceExportExcludesPrivateFieldsAndUnsafeValues(t *testing.T) {
	scope := contracts.Scope{ProjectID: "fixture-project", RepositoryID: "fixture-repo", SourceID: "fixture-source"}
	base, candidate := strings.Repeat("a", 40), strings.Repeat("b", 40)
	m := contracts.Manifest{SchemaVersion: contracts.Version, Scope: scope, BaseRevision: base,
		DeliverCandidate: true, EpochID: "private-epoch", TaskID: "private-task", SubmissionID: "private-submission"}
	run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "7d66e55f-398c-4732-9923-b21d0d41e889"}
	a := contracts.Admission{State: "SUCCEEDED", Artifact: &contracts.Artifact{
		RelativePath: "private/evidence.json", SHA256: contracts.SHA256([]byte("evidence"))}}
	notes := contracts.SHA256([]byte("a synthetic reviewer finding"))
	answer := contracts.SHA256([]byte("a synthetic private clarification answer"))
	doc := contracts.EvidenceDocument{Scope: scope, Run: run, BaseRevision: base, Message: "Private prompt canary",
		TaskID: m.TaskID, EpochID: m.EpochID, SubmissionID: m.SubmissionID,
		RequestDigest: contracts.SHA256([]byte("private input manifest")),
		Delivery: &contracts.DeliveryProgress{
			Call: contracts.DeliveryCall{Decision: &contracts.DeliveryDecision{ID: "private-decision", FindingsSHA256: notes}},
			Clarifications: []contracts.ClarificationReceipt{{
				Reply: contracts.ClarificationReply{ID: "private-reply", NotesSHA256: answer},
			}},
			Receipt: &contracts.DeliveryStageResult{Review: &contracts.DeliveryReviewInput{
				CandidateRevision: candidate, File: "private/source/path",
				VerificationSHA256: contracts.SHA256([]byte("verification")),
				Bundle:             contracts.Artifact{RelativePath: "private/bundle", SHA256: contracts.SHA256([]byte("bundle"))},
			}},
		}}
	out := projectEvidence(doc, a)
	if !out.CheckFor(m, run.RunID) || out.Delivery == nil || out.Delivery.CandidateRevision != candidate {
		t.Fatalf("expected a valid delivery export: %+v", out)
	}
	rendered, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	for _, private := range []string{"private", "Private prompt", notes, answer, doc.RequestDigest,
		"findings", "clarifications", "relative_path", "message"} {
		if strings.Contains(string(rendered), private) {
			t.Fatalf("rendered export exposed %q: %s", private, rendered)
		}
	}
	out.Delivery.CandidateRevision = "/path/injected/into/candidate-field"
	if out.CheckFor(m, run.RunID) {
		t.Fatal("a free-text path passed the candidate object ID check")
	}
	out.Delivery.CandidateRevision = candidate
	out.Run.RunID = "prompt-embedded-in-a-run-id"
	if out.CheckFor(m, out.Run.RunID) {
		t.Fatal("a matching but unvalidated run ID passed the export guard")
	}
}
