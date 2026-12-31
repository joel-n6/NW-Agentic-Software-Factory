package evidence

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestConcurrentWriteReconcilesOnlyIdenticalEvidence(t *testing.T) {
	ctx := context.Background()
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := fixtureDocument()
	var wg sync.WaitGroup
	artifacts := make([]contracts.Artifact, 4)
	errs := make([]error, len(artifacts))
	for i := range artifacts {
		wg.Go(func() {
			artifacts[i], errs[i] = store.Write(ctx, doc)
		})
	}
	wg.Wait()
	for i, artifact := range artifacts {
		if errs[i] != nil || artifact != artifacts[0] {
			t.Fatalf("write %d produced %#v, %v", i, artifact, errs[i])
		}
	}

	changed := doc
	changed.Message = "different output for the same attempt"
	if _, err := store.Write(ctx, changed); err == nil {
		t.Fatal("conflicting bytes overwrote evidence")
	} else {
		verifyCode(t, err, contracts.CodeConflict)
	}
	admitted := admission(doc, artifacts[0])
	got, err := store.Read(ctx, admitted)
	if err != nil || got != doc {
		t.Fatalf("evidence after conflicting write = %#v, %v", got, err)
	}
}

func TestReadRejectsScopeAndReceiptMismatches(t *testing.T) {
	ctx := context.Background()
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := fixtureDocument()
	stored, err := store.Write(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	admitted := admission(doc, stored)
	differentRepo := admitted
	differentRepo.Scope.RepositoryID = "repo-b"
	_, err = store.Read(ctx, differentRepo)
	verifyCode(t, err, contracts.CodeEvidenceLost)

	differentAttempt := admitted
	differentAttempt.AttemptID = "attempt-2"
	_, err = store.Read(ctx, differentAttempt)
	verifyCode(t, err, contracts.CodeEvidenceLost)

	artifactFile := filepath.Join(store.Root, filepath.FromSlash(stored.RelativePath))
	data, err := os.ReadFile(artifactFile)
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)-1] = ' '
	if err := os.WriteFile(artifactFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	_, err = store.Read(ctx, admitted)
	verifyCode(t, err, contracts.CodeEvidenceLost)

	if err := os.Remove(artifactFile); err != nil {
		t.Fatal(err)
	}
	_, err = store.Read(ctx, admitted)
	verifyCode(t, err, contracts.CodeEvidenceLost)
}

func TestReadRefusesSymlinkAtEvidencePath(t *testing.T) {
	ctx := context.Background()
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := fixtureDocument()
	stored, err := store.Write(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	artifactFile := filepath.Join(store.Root, filepath.FromSlash(stored.RelativePath))
	replacement := artifactFile + ".same-bytes"
	if err := os.Rename(artifactFile, replacement); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(replacement), artifactFile); err != nil {
		t.Fatal(err)
	}
	_, err = store.Read(ctx, admission(doc, stored))
	verifyCode(t, err, contracts.CodeEvidenceLost)
}

func fixtureDocument() contracts.EvidenceDocument {
	return contracts.EvidenceDocument{
		SchemaVersion: contracts.Version,
		Scope:         contracts.Scope{ProjectID: "project-a", RepositoryID: "repo-a", SourceID: "native"},
		EpochID:       "epoch-1",
		TaskID:        "task-1",
		SubmissionID:  "submission-1",
		RequestDigest: contracts.SHA256([]byte("fixture request")),
		BaseRevision:  "opaque-revision",
		AttemptID:     "attempt-1",
		Message:       "Fixture output",
		Run:           contracts.RunRef{WorkflowID: "workflow-1", RunID: "run-1"},
	}
}

func admission(doc contracts.EvidenceDocument, artifact contracts.Artifact) contracts.Admission {
	return contracts.Admission{
		SchemaVersion: doc.SchemaVersion, Scope: doc.Scope, EpochID: doc.EpochID,
		TaskID: doc.TaskID, SubmissionID: doc.SubmissionID, RequestDigest: doc.RequestDigest,
		AttemptID: doc.AttemptID, State: "succeeded", Run: doc.Run, Artifact: &artifact,
	}
}

func verifyCode(t *testing.T, err error, want string) {
	t.Helper()
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}

func TestEvidenceDoesNotPublishFilesOverTheirLimit(t *testing.T) {
	for _, limit := range []int{maxArtifactSize, maxRepairArtifactSize} {
		store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
		oversized := []byte(strings.Repeat("x", limit+1))
		err := store.publish(t.Context(), "fixture", "run", oversized, limit)
		verifyCode(t, err, contracts.CodeInvalid)
		if _, err := os.Stat(store.Root); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("over-limit evidence reached the immutable store: %v", err)
		}
	}
}

func TestNoRepairRequiresIntactOriginalAndUnusedSlot(t *testing.T) {
	ctx := t.Context()
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := fixtureDocument()
	artifact, err := store.Write(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	a := admission(doc, artifact)
	if err := store.CheckNoDraftRepair(ctx, a); err != nil {
		t.Fatal(err)
	}
	other := a
	other.Run.RunID = "unrelated"
	if store.CheckNoDraftRepair(ctx, other) == nil {
		t.Fatal("missing original allowed")
	}
	scope, name, err := draftRepairPath(a.Scope, a.EpochID, a.Run)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := store.openRunDir(scope, name, true)
	if err != nil {
		t.Fatal(err)
	}
	dir.Close()
	if store.CheckNoDraftRepair(ctx, a) == nil {
		t.Fatal("partial reservation ignored")
	}
}
