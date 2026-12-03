package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/policy"
)

func TestMalformedCommandsCannotContactRunner(t *testing.T) {
	dir := t.TempDir()
	configFile := filepath.Join(dir, "config.json")
	if err := os.WriteFile(configFile, []byte(`{"schema_version":1,"schema_version":2}`), 0600); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{
		{"start"},
		{"doctor", "--config", configFile},
		{"start", "--config", configFile, "--request", "missing", "extra"},
		{"cancel", "--config", configFile},
		{"doctor", "--request", "unexpected"},
		{"restart", "--config", configFile},
	} {
		var stdout, stderr bytes.Buffer
		if run(context.Background(), args, &stdout, &stderr) != 1 || stdout.Len() != 0 {
			t.Fatalf("bad command succeeded: %v", args)
		}
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid {
			t.Fatalf("expected structured invalid input: %s", stderr.String())
		}
	}
}

func TestDoctorRejectsSharedStateBeforeRunnerProbe(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0755); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(dir, "config.json")
	data, err := json.Marshal(lima.WorkerConfig{SchemaVersion: 1, StateRoot: state, LimaPath: "/missing-lima", LimaHome: filepath.Join(dir, "lima"), Instance: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configFile, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if run(context.Background(), []string{"doctor", "--config", configFile}, &stdout, &stderr) != 1 || stdout.Len() != 0 {
		t.Fatal("doctor accepted shared state")
	}
	var failure contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid {
		t.Fatalf("expected private-state preflight rejection: %s", stderr.String())
	}
}

func TestClaudeDoctorRejectsManagedGrantBeforeRunnerProbe(t *testing.T) {
	for _, reviewer := range []bool{false, true} {
		dir := t.TempDir()
		configFile := filepath.Join(dir, "config.json")
		pin := lima.ClaudeFixtureProfileSHA256()
		if reviewer {
			pin = lima.ClaudeReviewerProfileSHA256()
		}
		cfg := config{WorkerConfig: lima.WorkerConfig{SchemaVersion: contracts.Version,
			StateRoot: filepath.Join(dir, "journal"), LimaPath: filepath.Join(dir, "missing-lima"),
			LimaHome: filepath.Join(dir, "lima"), Instance: "test", ClaudeFixture: !reviewer, ClaudeReviewer: reviewer,
			NativeProfileSHA256: pin}, ManagedGrant: &policy.Grant{}}
		data, err := json.Marshal(cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(configFile, data, 0600); err != nil {
			t.Fatal(err)
		}
		var stdout, stderr bytes.Buffer
		if run(t.Context(), []string{"doctor", "--config", configFile}, &stdout, &stderr) != 1 || stdout.Len() != 0 {
			t.Fatalf("Claude worker accepted managed grant, reviewer=%v", reviewer)
		}
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid ||
			failure.Message != "Claude fixture does not accept a managed grant" {
			t.Fatalf("expected grant rejection before probing Lima, reviewer=%v: %s", reviewer, stderr.String())
		}
	}
}

func TestStateRootsMustBeDisjointIncludingAliases(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(dir, "alias")
	if err := os.Symlink(state, alias); err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{{state, state}, {state, alias}, {dir, state}, {state, dir}} {
		if lima.SeparateStateRoots(pair[0], pair[1]) == nil {
			t.Fatal("accepted overlapping worker and VM state")
		}
	}
	if err := lima.SeparateStateRoots(state, filepath.Join(dir, "lima")); err != nil {
		t.Fatal(err)
	}
}

func TestCapacityEnrollmentDoesNotContactLima(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	configPath, limitsPath := filepath.Join(dir, "config.json"), filepath.Join(dir, "limits.json")
	data, err := json.Marshal(lima.WorkerConfig{SchemaVersion: 1, StateRoot: state, LimaPath: "/missing-lima", LimaHome: filepath.Join(dir, "lima"), Instance: "test"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(limitsPath, []byte(`{"schema_version":1,"host":2,"projects":[{"project_id":"project-a","limit":1}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	args := []string{"enroll-capacity", "--config", configPath, "--limits", limitsPath}
	var pin string
	for range 2 {
		var stdout, stderr bytes.Buffer
		if run(t.Context(), args, &stdout, &stderr) != 0 || stderr.Len() != 0 || !bytes.Contains(stdout.Bytes(), []byte(`"project-a"`)) {
			t.Fatalf("capacity enrollment failed without a guest: %s %s", stdout.String(), stderr.String())
		}
		var enrollment struct {
			CapacitySHA256 string `json:"capacity_sha256"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &enrollment); err != nil || !contracts.IsDigest(enrollment.CapacitySHA256) ||
			(pin != "" && pin != enrollment.CapacitySHA256) {
			t.Fatalf("enrollment returned an invalid or changed digest: %s %v", stdout.String(), err)
		}
		pin = enrollment.CapacitySHA256
	}
	var cfg config
	if err := json.Unmarshal(data, &cfg); err != nil {
		t.Fatal(err)
	}
	cfg.CapacitySHA256 = contracts.SHA256([]byte("unrelated policy"))
	data, err = json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(configPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	if run(t.Context(), args, &stdout, &stderr) != 1 || stdout.Len() != 0 {
		t.Fatal("enrollment accepted changed managed configuration")
	}
	var failure contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeConflict {
		t.Fatalf("expected capacity pin conflict: %s", stderr.String())
	}
}

func TestNativeGrantCannotSelectDeterministicWorker(t *testing.T) {
	path := filepath.Join(t.TempDir(), "operator.json")
	data, err := json.Marshal(config{ManagedGrant: &policy.Grant{GrantID: "reviewed"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	var native config
	if err := jsoninput.Load(path, &native); err != nil || native.ManagedGrant == nil {
		t.Fatalf("native grant was lost on read: %v", err)
	}
	if _, err := bindWorkerEnrollment(path, native, lima.Identity{}, ""); err == nil {
		t.Fatal("doctor accepted a native grant for deterministic enrollment")
	}
	var deterministic lima.WorkerConfig
	if err := jsoninput.Load(path, &deterministic); err == nil {
		t.Fatal("deterministic poller accepted a native grant")
	}
}
