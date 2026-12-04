package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestDraftWorkflowRequiresItsRunFile(t *testing.T) {
	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"draft-workflow", "--enrollment", "unused", "--target", "unused"}, &out, &stderr)
	var rejected contracts.Error
	if code == 0 || out.Len() != 0 || json.Unmarshal(stderr.Bytes(), &rejected) != nil ||
		rejected.Code != contracts.CodeInvalid || rejected.Message != "supply --enrollment, --target and --workflow-run" {
		t.Fatalf("missing workflow-run: exit %d, stdout %q, stderr %q", code, &out, &stderr)
	}
}

func TestDraftReconcileRejectsChangedIntentBeforeRead(t *testing.T) {
	lab := t.TempDir()
	pair, err := fixture.Create(t.Context(), fixture.Options{
		Directory: filepath.Join(lab, "fixture"), ProjectMode: "shared", Port: fixture.DefaultPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(lab, "intent.json")
	reviewed := []byte("{}")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	if code := run(t.Context(), []string{"draft-reconcile", "--enrollment", pair.Repositories[0].Enrollment,
		"--intent", path, "--intent-sha256", contracts.SHA256(reviewed)}, &out, &stderr); code == 0 || out.Len() != 0 {
		t.Fatalf("changed intent was accepted: %s", &out)
	}
	var rejected contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &rejected); err != nil || rejected.Code != contracts.CodeConflict ||
		rejected.Message != "input differs from the reviewed SHA-256 digest" {
		t.Fatalf("wrong refusal: %s (%v)", &stderr, err)
	}
	approval, err := json.Marshal(control.PublicationApproval{SchemaVersion: contracts.Version, Effect: "push", IntentSHA256: contracts.SHA256(reviewed)})
	if err != nil {
		t.Fatal(err)
	}
	approvalPath := filepath.Join(lab, "push.json")
	if err := os.WriteFile(approvalPath, approval, 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	code := run(t.Context(), []string{"branch-reconcile", "--enrollment", pair.Repositories[0].Enrollment, "--intent", path,
		"--approval", approvalPath, "--approval-sha256", contracts.SHA256(approval)}, &out, &stderr)
	if code == 0 || out.Len() != 0 || json.Unmarshal(stderr.Bytes(), &rejected) != nil ||
		rejected.Code != contracts.CodeConflict || rejected.Message != "input differs from the reviewed SHA-256 digest" {
		t.Fatalf("branch observer did not require the original pinned intent: exit=%d, error=%s", code, &stderr)
	}
}
