package evidence

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestClarificationEvidenceBindsExactOwnerSubmissionAndFailsClosedOnLoss(t *testing.T) {
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	a := admission(fixtureDocument(), contracts.Artifact{})
	digest := contracts.SHA256([]byte("approved policy and review"))
	q := contracts.ClarificationQuestion{Run: a.Run, RequestSHA256: a.RequestDigest, ConfigSHA256: digest,
		Candidate: a.RequestDigest, ReviewSHA256: digest, Attempt: 1, ExpiresAt: time.Now().UTC()}
	identity, _ := contracts.Digest(q)
	const note = "Use the exact reviewed candidate."
	input := contracts.OperatorClarification{Notes: note, Reply: contracts.ClarificationReply{
		ID: "owner-reply", Action: contracts.ContinueCandidate, QuestionSHA256: identity,
		NotesSHA256: contracts.SHA256([]byte(note)),
	}}
	r, err := store.RecordClarification(t.Context(), a, q, 1000, input)
	if err != nil {
		t.Fatal(err)
	}
	retry, err := store.RecordClarification(t.Context(), a, q, 1000, input)
	if err != nil || retry != r {
		t.Fatalf("different result on retry: %+v %v", retry, err)
	}
	_, err = store.RecordClarification(t.Context(), a, q, 1001, input)
	verifyCode(t, err, contracts.CodeConflict)
	if err := store.VerifyClarification(t.Context(), a, r); err != nil {
		t.Fatal(err)
	}
	foreign := a
	foreign.Scope.RepositoryID = "foreign-repo"
	verifyCode(t, store.VerifyClarification(t.Context(), foreign, r), contracts.CodeEvidenceLost)
	scope, name, err := clarificationPath(a, input.Reply)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(store.Root, scope, name, artifactName)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	verifyCode(t, store.VerifyClarification(t.Context(), a, r), contracts.CodeEvidenceLost)
}
