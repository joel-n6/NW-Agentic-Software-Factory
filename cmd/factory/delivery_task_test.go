package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestPrepareTaskCommandReadsPublicTextAndRejectsAmbiguousPrivateCheck(t *testing.T) {
	root := t.TempDir()
	pair, err := fixture.Create(t.Context(), fixture.Options{
		Directory: filepath.Join(root, "fixture"), ProjectMode: "shared", Port: fixture.DefaultPort,
	})
	if err != nil {
		t.Fatal(err)
	}
	notes := filepath.Join(root, "public.txt")
	if err := os.WriteFile(notes, []byte("Print whole hours.\n"), 0600); err != nil {
		t.Fatal(err)
	}
	check := filepath.Join(root, "check.json")
	const private = "private-verifier-value"
	if err := os.WriteFile(check, []byte(`{"file":"minutes.py","file":"`+private+`"}`), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(root, "link.txt")
	if err := os.Symlink(notes, link); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ instructions, message string }{
		{notes, "invalid or ambiguous JSON"}, {link, "input must be a regular file"},
	} {
		var output, stderr bytes.Buffer
		args := []string{"delivery", "prepare-task", "--enrollment", pair.Repositories[0].Enrollment,
			"--instructions", tc.instructions, "--check", check}
		code := run(t.Context(), args, &output, &stderr)
		var failure contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || code == 0 || output.Len() != 0 ||
			failure.Code != contracts.CodeInvalid || failure.Message != tc.message || bytes.Contains(stderr.Bytes(), []byte(private)) {
			t.Fatalf("unexpected command result: %d %q %q", code, output.String(), stderr.String())
		}
	}
}
