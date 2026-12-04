package control

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/control/launchpolicy"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestPublishExactDeliveryPlan(t *testing.T) {
	root := filepath.Join(t.TempDir(), "plans")
	if err := os.Mkdir(root, 0o700); err != nil {
		t.Fatal(err)
	}
	name := "launch.json"
	body := map[string]string{"grant": "exact"}
	if err := publishExactJSON(root, name, body); err != nil {
		t.Fatal(err)
	}
	if err := publishExactJSON(root, name, body); err != nil {
		t.Fatalf("exact replay: %v", err)
	}
	wantConflict := func(err error) {
		t.Helper()
		var rejected *contracts.Error
		if !errors.As(err, &rejected) || rejected.Code != contracts.CodeConflict {
			t.Fatalf("expected different revision conflict, got %v", err)
		}
	}
	wantConflict(publishExactJSON(root, name, map[string]string{"grant": "changed"}))
	got, err := os.ReadFile(filepath.Join(root, name))
	if err != nil || string(got) != `{"grant":"exact"}` {
		t.Fatalf("retained bytes %q (%v)", got, err)
	}
	info, err := os.Stat(filepath.Join(root, name))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("private plan: %v %v", info, err)
	}
	if err := os.Symlink(name, filepath.Join(root, "alias.json")); err != nil {
		t.Fatal(err)
	}
	if err := publishExactJSON(root, "alias.json", body); err == nil {
		t.Fatal("accepted a plan symlink")
	}
}

func TestPrepareDeliveryPlanRejectsUnscheduledAndWrongScope(t *testing.T) {
	ctx := context.Background()
	scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repository", SourceID: "source"}
	hash := contracts.SHA256([]byte("key"))
	now := time.Now().UTC()
	call := contracts.DeliveryCall{Scope: scope, Run: contracts.RunRef{WorkflowID: "parent", RunID: "child"},
		RequestSHA256: hash, ConfigSHA256: hash, BaseRevision: "base", File: "sample.py", TaskSHA256: hash,
		Stage: contracts.DeliveryBuild, Attempt: 1, IssuedAt: now, Deadline: now.Add(time.Minute)}
	e := contracts.Enrollment{Scope: scope, EpochID: "epoch", BaseRevision: call.BaseRevision,
		Delivery: &contracts.DeliveryTarget{ConfigSHA256: hash, File: call.File, TaskSHA256: hash}}
	cfg := ClampDeliveryConfig{Task: &contracts.PublicFileTask{File: call.File}}
	for _, test := range []struct {
		name   string
		change func(*contracts.Admission)
	}{
		{"cancellation", func(a *contracts.Admission) { a.Delivery.CancellationRequested = true }},
		{"different child", func(a *contracts.Admission) { a.Run.RunID = "other" }},
		{"different scope", func(a *contracts.Admission) { a.Delivery.Call.Scope.SourceID = "other" }},
		{"different task", func(a *contracts.Admission) { a.Delivery.Call.TaskSHA256 = contracts.SHA256([]byte("other")) }},
		{"expired stage", func(a *contracts.Admission) {
			a.Delivery.Call.IssuedAt = now.Add(-time.Minute)
			a.Delivery.Call.Deadline = now
		}},
		{"older enrollment", func(a *contracts.Admission) { a.EpochID = "previous" }},
	} {
		t.Run(test.name, func(t *testing.T) {
			a := contracts.Admission{Scope: scope, Run: call.Run, EpochID: e.EpochID, RequestDigest: hash,
				Delivery: &contracts.DeliveryProgress{Call: call, State: "RUNNING"}}
			test.change(&a)
			_, err := PrepareDeliveryPlan(ctx, e, cfg, a, launchpolicy.PreparedInputs{}, nil)
			var rejected *contracts.Error
			if !errors.As(err, &rejected) || rejected.Code != contracts.CodeConflict {
				t.Fatalf("expected lineage conflict, got %v", err)
			}
		})
	}
}

func TestPlanPreparationLeavesHarnessAndBareRepositoryUntouched(t *testing.T) {
	parent := t.TempDir()
	harness, bare := filepath.Join(parent, ".codex"), filepath.Join(parent, "bare")
	for _, path := range []string{harness, bare, filepath.Join(bare, "objects")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(bare, "HEAD"), []byte("ref: refs/heads/main\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{harness, bare} {
		if err := publishExactJSON(path, "config-attempt.json", "sample"); err == nil {
			t.Fatalf("accepted private runtime input in %s", path)
		}
		if _, err := os.Lstat(filepath.Join(path, "config-attempt.json")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("created a file before validating %s: %v", path, err)
		}
	}
}

func TestEscapedDraftRepairPlanRecoversTheExactOwnerInputs(t *testing.T) {
	root := clampPrivateRoot(t)
	correction := strings.Repeat("<", contracts.MaxMessage)
	base := "#" + strings.Repeat("<", 4092) + "\n"
	prior := "#" + strings.Repeat(">", 4092) + "\n"
	digest := contracts.SHA256([]byte("reviewed evidence"))
	input := &contracts.PublicTaskInput{
		Task: contracts.PublicFileTask{SchemaVersion: contracts.Version, File: "minutes.py",
			Instructions: strings.Repeat("&", contracts.MaxPublicTaskInstructions), PreimageSHA256: contracts.SHA256([]byte(base)), CheckSHA256: digest},
		Preimage: base, Repair: &contracts.PublicTaskRepair{Reason: contracts.RepairDraftFeedback, CandidateRevision: "original-draft",
			EvidenceSHA256: digest, PriorSHA256: contracts.SHA256([]byte(prior)), Prior: prior, Correction: correction},
	}
	if err := input.Validate(); err != nil {
		t.Fatal(err)
	}
	plan := ClampNativePlan{SchemaVersion: contracts.Version, Call: contracts.DeliveryCall{DraftRepair: &contracts.DraftRepair{Correction: correction}},
		Request: contracts.LaunchRequest{Kind: contracts.KindPublicTaskCodex, PublicTask: input}}
	raw, err := json.Marshal(plan)
	if err != nil || len(raw) <= jsoninput.MaxBytes || len(raw) >= jsoninput.MaxDraftRepairBytes {
		t.Fatalf("fixture needs a valid repair beyond the ordinary encoded limit, got %d bytes: %v", len(raw), err)
	}
	for range 2 {
		if err := publishExactJSON(root, "draft.json", plan); err != nil {
			t.Fatalf("repair plan publication or exact retry: %v", err)
		}
	}
	var stored ClampNativePlan
	if err := readPrivatePlan(root, "draft.json", &stored, jsoninput.MaxDraftRepairBytes); err != nil {
		t.Fatal(err)
	}
	want, _ := contracts.Digest(plan)
	got, _ := contracts.Digest(stored)
	if got != want || stored.Request.PublicTask.Repair.Correction != correction {
		t.Fatal("large repair plan lost its exact approved inputs")
	}
	if err := readPrivatePlan(root, "draft.json", &stored, jsoninput.MaxBytes); err == nil {
		t.Fatal("ordinary plan reader accepted a larger repair envelope")
	}
	plan.Call.DraftRepair = nil
	if err := publishExactJSON(root, "ordinary.json", plan); err == nil {
		t.Fatal("ordinary plan publication accepted an oversized artifact")
	}
}
