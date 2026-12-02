package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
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
	data, err := json.Marshal(config{SchemaVersion: 1, StateRoot: state, LimaPath: "/missing-lima", LimaHome: filepath.Join(dir, "lima"), Instance: "test"})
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
		if separateStateRoots(pair[0], pair[1]) == nil {
			t.Fatal("accepted overlapping worker and VM state")
		}
	}
	if err := separateStateRoots(state, filepath.Join(dir, "lima")); err != nil {
		t.Fatal(err)
	}
}
