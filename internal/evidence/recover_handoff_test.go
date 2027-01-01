package evidence

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRecoverHandoffReadsOnlyExactPublishedEvidence(t *testing.T) {
	ctx := t.Context()
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := recoveryHandoffDocument(t)
	scopeDir, runDir, err := artifactDirs(doc.Scope, doc.EpochID, doc.Run)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(store.Root, scopeDir, runDir)
	file := filepath.Join(dir, artifactName)
	missing := func(path string) {
		t.Helper()
		if got, found, err := store.RecoverHandoff(ctx, doc); err != nil || found || got != (contracts.Artifact{}) {
			t.Fatalf("expected missing evidence, got %+v, %t, %v", got, found, err)
		}
		if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("recovery changed missing path %q: %v", path, err)
		}
	}
	missing(store.Root)
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	missing(file)

	written, err := store.Write(ctx, doc)
	if err != nil {
		t.Fatal(err)
	}
	if got, found, err := store.RecoverHandoff(ctx, doc); err != nil || !found || got != written {
		t.Fatalf("expected exact receipt %+v, got %+v, %t, %v", written, got, found, err)
	}

	changed := doc
	changed.Message = "Different evidence for the same run"
	if got, found, err := store.RecoverHandoff(ctx, changed); found || got != (contracts.Artifact{}) || err == nil {
		t.Fatalf("recovered conflicting evidence: %+v, %t, %v", got, found, err)
	} else {
		verifyCode(t, err, contracts.CodeConflict)
	}
	before, err := os.ReadFile(file)
	if err != nil || contracts.SHA256(before) != written.SHA256 {
		t.Fatalf("changed evidence after conflict: %v", err)
	}
	// The same document with different JSON bytes is also a conflict.
	rewritten := append(bytes.TrimSuffix(before, []byte("\n")), ' ')
	if err := os.WriteFile(file, rewritten, 0600); err != nil {
		t.Fatal(err)
	}
	if got, found, err := store.RecoverHandoff(ctx, doc); found || got != (contracts.Artifact{}) || err == nil {
		t.Fatalf("recovered byte-mismatched evidence: %+v, %t, %v", got, found, err)
	} else {
		verifyCode(t, err, contracts.CodeConflict)
	}
	after, err := os.ReadFile(file)
	if err != nil || !bytes.Equal(after, rewritten) {
		t.Fatalf("recovery rewrote the evidence file: %v", err)
	}
}

func TestRecoverHandoffRejectsInvalidAndOwnerDocuments(t *testing.T) {
	store := Store{Root: filepath.Join(t.TempDir(), "evidence")}
	doc := recoveryHandoffDocument(t)
	assertRejected := func(doc contracts.EvidenceDocument) {
		t.Helper()
		if got, found, err := store.RecoverHandoff(t.Context(), doc); err == nil || found || got != (contracts.Artifact{}) {
			t.Fatalf("expected rejection, got %+v, %t, %v", got, found, err)
		}
	}
	assertRejected(fixtureDocument())

	progress := *doc.Delivery
	doc.Delivery = &progress
	call := &progress.Call
	call.ServiceHandoff = nil
	call.Decision = &contracts.DeliveryDecision{ID: "owner-approval", Action: contracts.DeliveryApprove, Run: call.Run,
		RequestSHA256: call.RequestSHA256, Candidate: call.Candidate, EvidenceSHA256: call.Predecessor, FindingsSHA256: call.Predecessor}
	progress.Receipt.CallSHA256, _ = contracts.Digest(*call)
	if err := doc.Validate(); err != nil {
		t.Fatalf("owner document must be valid for normal writes: %v", err)
	}
	if _, err := store.Write(t.Context(), doc); err != nil {
		t.Fatal(err)
	}
	assertRejected(doc)

	doc = recoveryHandoffDocument(t)
	doc.Delivery.Call.ServiceHandoff.Signature = ""
	doc.Delivery.Receipt.CallSHA256, _ = contracts.Digest(doc.Delivery.Call)
	assertRejected(doc)

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if got, found, err := store.RecoverHandoff(ctx, recoveryHandoffDocument(t)); !errors.Is(err, context.Canceled) || found || got != (contracts.Artifact{}) {
		t.Fatalf("expected canceled recovery, got %+v, %t, %v", got, found, err)
	}
}

// The store verifies immutable bytes. The controller authenticates this
// statement against the trusted workflow input before calling recovery.
func recoveryHandoffDocument(t *testing.T) contracts.EvidenceDocument {
	t.Helper()
	original, _ := draftRepairEvidenceFixture()
	doc := fixtureDocument()
	doc.Scope, doc.EpochID, doc.RequestDigest = original.Scope, original.EpochID, original.RequestDigest
	doc.Run = original.Run
	doc.BaseRevision = original.Delivery.Call.BaseRevision
	doc.AttemptID = contracts.DeliveryAttemptID
	doc.Delivery = original.Delivery

	call, receipt := &doc.Delivery.Call, doc.Delivery.Receipt
	call.File, receipt.Review.File = contracts.RepairTrialFile, contracts.RepairTrialFile
	call.Predecessor, _ = contracts.Digest(receipt.Review)
	call.Decision = nil
	call.ServiceHandoff = &contracts.LocalHandoffDecision{
		Signature: "verified-by-the-controller-fixture",
		Statement: contracts.LocalHandoffStatement{
			Purpose: "nwaf-local-handoff-v1", Principal: "review-service", SettingsRevision: call.ConfigSHA256,
			Scope: call.Scope, Run: call.Run, ManifestSHA256: call.RequestSHA256, Attempt: call.Attempt,
			BaseRevision: call.BaseRevision, ParentRevision: call.BaseRevision, Candidate: call.Candidate,
			PendingSHA256: call.ConfigSHA256, EvidenceSHA256: call.Predecessor, BundleSHA256: receipt.Review.Bundle.SHA256,
			AuthorizedAt: call.IssuedAt, Deadline: call.Deadline,
		},
	}
	receipt.EvidenceSHA256 = call.Predecessor
	receipt.CallSHA256, _ = contracts.Digest(*call)
	if err := doc.Validate(); err != nil {
		t.Fatalf("invalid handoff test evidence: %v", err)
	}
	return doc
}
