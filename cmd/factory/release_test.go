package main

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleaseCommandRequiresExactOperationArguments(t *testing.T) {
	root := t.TempDir()
	pin := contracts.SHA256([]byte("generation"))
	for _, args := range [][]string{
		{"release", "install", "--root", root},
		{"release", "verify-merge", "--repository", root, "--bundle", "/bundle", "--merge", "main"},
		{"release", "status", "--root", root, "--expect-generation", pin},
		{"release", "activate", "--root", root, "--expect-generation", pin, "--factory", "/factory", "--factoryd", "/factoryd"},
		{"release", "activate", "--root", root, "--expect-generation", pin, "--to-generation", pin},
		{"release", "rollback", "--root", root, "--to-generation", pin},
		{"release", "rollback", "--root", root, "--expect-generation", pin, "--to-generation", "unverified"},
	} {
		var out, stderr bytes.Buffer
		if code := run(t.Context(), args, &out, &stderr); code != 1 || out.Len() != 0 {
			t.Fatalf("invalid operation succeeded: %v %s", args, out.String())
		}
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid {
			t.Fatalf("expected structured invalid operation: %s", stderr.String())
		}
	}
	if contents, err := os.ReadDir(root); err != nil || len(contents) != 0 {
		t.Fatalf("invalid transition modified the target directory: %v %v", contents, err)
	}
}
