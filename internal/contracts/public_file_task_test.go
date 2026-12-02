package contracts

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestPublicFileTaskValidationAndDeliveryPins(t *testing.T) {
	digest := SHA256([]byte("approved test definition"))
	task := PublicFileTask{SchemaVersion: Version, File: "tools/minutes.py", Instructions: "Round up.",
		PreimageSHA256: SHA256([]byte("committed preimage")), CheckSHA256: digest}
	if err := task.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, alter := range []func(*PublicFileTask){
		func(task *PublicFileTask) { task.File = "../minutes.py" },
		func(task *PublicFileTask) { task.CheckSHA256 = "" },
		func(task *PublicFileTask) { task.Instructions = "Round\x00up." },
	} {
		wrong := task
		alter(&wrong)
		if err := wrong.Validate(); err == nil {
			t.Fatalf("accepted invalid task: %+v", wrong)
		}
	}
	legacy := DeliveryTarget{ConfigSHA256: digest}
	raw, err := json.Marshal(legacy)
	if err != nil || string(raw) != `{"config_sha256":"`+digest+`"}` {
		t.Fatalf("legacy queue input changed: %s (%v)", raw, err)
	}
	at := time.Unix(123, 0).UTC()
	call := DeliveryCall{Scope: Scope{ProjectID: "test", RepositoryID: "sample", SourceID: "git"},
		Run: RunRef{WorkflowID: "workflow", RunID: "test-run"}, RequestSHA256: digest, ConfigSHA256: digest,
		BaseRevision: "base", Stage: DeliveryReview, Attempt: 1, Candidate: "candidate", Predecessor: digest,
		IssuedAt: at, Deadline: at.Add(time.Minute)}
	raw, err = json.Marshal(call)
	if err != nil || strings.Contains(string(raw), `"task_sha256"`) || strings.Contains(string(raw), `"file"`) ||
		call.ApprovedFile() != CheckFixturePath || call.Validate() != nil {
		t.Fatalf("legacy stage input changed: %s (%v)", raw, err)
	}
	call.File = task.File
	if call.Validate() == nil {
		t.Fatal("accepted a file selection without the enrolled task digest")
	}
	call.TaskSHA256, _ = Digest(task)
	if err := call.Validate(); err != nil {
		t.Fatal(err)
	}
	review := &DeliveryReviewInput{BaseRevision: call.BaseRevision, CandidateRevision: call.Candidate,
		Tree: "tree", File: call.File, BlobSHA256: digest, ProposalSHA256: digest, VerificationSHA256: digest,
		ObservedSHA256: digest, Bundle: Artifact{RelativePath: "public/bundle", SHA256: digest, Size: 3}}
	evidence, _ := Digest(review)
	callDigest, _ := Digest(call)
	result := DeliveryStageResult{CallSHA256: callDigest, Outcome: DeliveryAccepted,
		Candidate: call.Candidate, EvidenceSHA256: evidence, Review: review}
	if err := call.CheckResult(result); err != nil {
		t.Fatalf("enrolled review failed: %v", err)
	}
	review.File = CheckFixturePath
	result.EvidenceSHA256, _ = Digest(review)
	if err := call.CheckResult(result); err == nil {
		t.Fatal("review with substituted file was accepted")
	}
}
