package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/profiles"
)

func TestProfileCLIStagesPinnedRoleAndRejectsChangedAuthority(t *testing.T) {
	f := newContextCommandFixture(t)
	f.cfg.Role = "reviewer"
	f.cfg.Repositories[0].ContextPaths = []string{"large.txt"}
	cfg := profiles.FileConfig{SchemaVersion: 1, Context: f.cfg, Profile: profiles.Request{
		SchemaVersion: 1, ProfileRevision: 1,
		Launch: contracts.LaunchRef{Scope: f.scope, Run: contracts.RunRef{WorkflowID: "workflow", RunID: "run"},
			StepID: "review", AttemptID: "attempt", LaunchID: "launch"},
		HarnessVersion: profiles.CodexVersion, HarnessSHA256: profiles.CodexSHA256,
		PolicySHA256: strings.Repeat("a", 64), Model: profiles.CodexModel,
		ModelRoute: profiles.ModelResponsesHTTP, MCPRoute: profiles.MCPDisabled,
	}}
	f.writeJSON(f.configFile, cfg)
	out := filepath.Join(f.dir, "output")
	if err := os.Mkdir(out, 0700); err != nil {
		t.Fatal(err)
	}
	args := []string{"profile", "--config", f.configFile, "--request", f.requestFile, "--out", out}
	var stdout, stderr bytes.Buffer
	invoke := func() int {
		stdout.Reset()
		stderr.Reset()
		return run(context.Background(), args, &stdout, &stderr)
	}
	// The working tree has moved on since review. The role still comes from the pinned commit.
	f.write(filepath.Join(f.dir, "repo/profiles/roles/reviewer.json"), []byte("unreviewed"))
	if invoke() != 0 {
		t.Fatal(stderr.String())
	}
	var manifest profiles.Manifest
	if err := json.Unmarshal(stdout.Bytes(), &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Launch != cfg.Profile.Launch || manifest.RoleSource.Revision != f.revision ||
		manifest.SubjectRevision != f.revision || manifest.Role != "reviewer" || !contracts.IsDigest(manifest.ContextSHA256) {
		t.Fatalf("profile does not bind the selected launch and revision: %+v", manifest)
	}
	role, err := os.ReadFile(filepath.Join(out, manifest.Directory, "instructions.md"))
	if err != nil || string(role) != "Use reviewed context." {
		t.Fatalf("wrong role content: %q, %v", role, err)
	}

	expectFailure := func(code string) {
		t.Helper()
		if invoke() == 0 || stdout.Len() != 0 {
			t.Fatal("unexpectedly staged profile")
		}
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != code {
			t.Fatalf("unexpected failure: %s", stderr.String())
		}
	}
	expectFailure(contracts.CodeConflict)
	stageArgs := args
	args = append([]string{"profile", "verify"}, stageArgs[1:]...)
	if invoke() != 0 {
		t.Fatal(stderr.String())
	}
	var checked profiles.Manifest
	if err := json.Unmarshal(stdout.Bytes(), &checked); err != nil || checked.Digest != manifest.Digest {
		t.Fatalf("verify returned a different manifest: %s, %v", stdout.String(), err)
	}
	cfg.Profile.ProfileRevision++
	f.writeJSON(f.configFile, cfg)
	expectFailure(contracts.CodeConflict)
	args = stageArgs
	cfg.Profile.Launch.LaunchID = "another"
	f.writeJSON(f.configFile, cfg)
	f.write(f.requestFile, []byte(`{"schema_version":1,"model_route":"elsewhere"}`))
	expectFailure(contracts.CodeInvalid)
	f.write(f.requestFile, []byte(`{"schema_version":1}`))
	cfg.Context.Repositories[0].ContextPaths = nil
	cfg.Context.Repositories[0].Revision = "HEAD"
	f.writeJSON(f.configFile, cfg)
	expectFailure(contracts.CodeInvalid)
	entries, err := os.ReadDir(out)
	if err != nil || len(entries) != 1 {
		t.Fatalf("rejected request changed reservations: %v %v", entries, err)
	}
}
