package main

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestValidateFromFixtureWithoutTemporal(t *testing.T) {
	var out, stderr bytes.Buffer
	args := []string{"fixture", "--dir", filepath.Join(t.TempDir(), "fixture")}
	if code := run(context.Background(), args, &out, &stderr); code != 0 {
		t.Fatalf("fixture failed: %s", stderr.String())
	}
	var pair fixture.Pair
	if err := json.Unmarshal(out.Bytes(), &pair); err != nil {
		t.Fatal(err)
	}
	args = []string{"validate", "--enrollment", pair.Repositories[0].Enrollment, "--manifest", pair.Repositories[0].Manifest}
	out.Reset()
	if code := run(context.Background(), args, &out, &stderr); code != 0 {
		t.Fatalf("validate failed: %s", stderr.String())
	}

	out.Reset()
	args[len(args)-1] = pair.Repositories[1].Manifest
	if code := run(context.Background(), args, &out, &stderr); code == 0 {
		t.Fatal("validate admitted a foreign manifest")
	}
	var failure contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeConflict || out.Len() != 0 {
		t.Fatalf("expected structured conflict and empty stdout: %s %s", out.String(), stderr.String())
	}
}

func TestBadFlagsReturnStructuredError(t *testing.T) {
	var out, stderr bytes.Buffer
	if code := run(context.Background(), []string{"submit", "--port", "7234"}, &out, &stderr); code == 0 {
		t.Fatal("invalid option succeeded")
	}
	var failure contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &failure); err != nil || failure.Code != contracts.CodeInvalid || out.Len() != 0 {
		t.Fatalf("expected structured invalid error and empty stdout: %s %s", out.String(), stderr.String())
	}
}
