package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestOperatorReviewSourceRequiresItsOwnEvidenceFlag(t *testing.T) {
	m := contracts.Manifest{SchemaVersion: contracts.Version, DeliverCandidate: true}
	encoded, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	manifest := filepath.Join(dir, "manifest.json")
	if err := os.WriteFile(manifest, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	common := []string{"--socket", filepath.Join(dir, "owner.sock"), "--manifest", manifest,
		"--run-id", "01234567-0123-4123-8234-0123456789ab"}
	for _, tc := range []struct {
		operation string
		flags     []string
		want      string
	}{
		{"review-source", nil, "exact evidence digest"},
		{"review-source", []string{"--evidence-sha256", "incorrect"}, "exact evidence digest"},
		{"status", []string{"--evidence-sha256", strings.Repeat("a", 64)}, "flag provided but not defined"},
	} {
		args := append([]string{tc.operation}, common...)
		_, err := operatorCommand(t.Context(), append(args, tc.flags...), &bytes.Buffer{})
		var coded *contracts.Error
		if !errors.As(err, &coded) || coded.Code != contracts.CodeInvalid || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("operation %s returned %v, expected invalid with %q", tc.operation, err, tc.want)
		}
	}
}
