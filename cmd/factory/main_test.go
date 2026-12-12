package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestHangupHandlerIsScopedToArchiveVerificationAndTheConsole(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want bool
	}{
		{[]string{"release", "verify-archive"}, true},
		{[]string{"gui"}, true},
		{[]string{"release", "status"}, false},
		{[]string{"branch-create"}, false},
		{nil, false},
	} {
		if got := slices.Contains(commandSignals(tc.args), os.Signal(syscall.SIGHUP)); got != tc.want {
			t.Fatalf("SIGHUP handler for %v = %t, want %t", tc.args, got, tc.want)
		}
	}
}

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

func TestCredentialStatusIsAvailableWithoutInstallationOrSecrets(t *testing.T) {
	previous := credentialStatusLookup
	credentialStatusLookup = func(context.Context) string { return "keychain-readable" }
	t.Cleanup(func() { credentialStatusLookup = previous })
	var out, stderr bytes.Buffer
	if code := run(t.Context(), []string{"credential-status"}, &out, &stderr); code != 0 {
		t.Fatalf("credential status failed: %s", stderr.String())
	}
	var result map[string]string
	if err := json.Unmarshal(out.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	switch result["credential_status"] {
	case "keychain-readable", "keychain-unavailable", "probe-busy", "broker-unreachable":
	default:
		t.Fatalf("unexpected or secret-bearing credential status: %v", result)
	}
	out.Reset()
	stderr.Reset()
	if code := run(t.Context(), []string{"credential-status", "extra"}, &out, &stderr); code != 1 || out.Len() != 0 {
		t.Fatalf("credential status accepted extra arguments: %s", out.String())
	}
}

func TestRestoreCheckRequiresDeliverySnapshotRootBeforeDialing(t *testing.T) {
	root := t.TempDir()
	pair, err := fixture.Create(t.Context(), fixture.Options{Directory: filepath.Join(root, "fixture"), ProjectMode: "shared", Port: fixture.DefaultPort})
	if err != nil {
		t.Fatal(err)
	}
	target := pair.Repositories[0]
	load := func(path string, out any) {
		t.Helper()
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := json.Unmarshal(data, out); err != nil {
			t.Fatal(err)
		}
	}
	save := func(path string, value any) {
		t.Helper()
		data, err := json.Marshal(value)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	var enrollment contracts.Enrollment
	var manifest contracts.Manifest
	load(target.Enrollment, &enrollment)
	load(target.Manifest, &manifest)
	enrollment.Delivery = &contracts.DeliveryTarget{ConfigSHA256: contracts.SHA256([]byte("reviewed delivery config"))}
	enrollment.TaskQueue = contracts.ExpectedDeliveryTaskQueue(enrollment.EvidenceRoot, enrollment.Scope, *enrollment.Delivery)
	manifest.DeliverCandidate, manifest.DelaySeconds = true, 0
	save(target.Enrollment, enrollment)
	save(target.Manifest, manifest)
	if err := manifest.Validate(enrollment, manifest.IssuedAt); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	code := run(t.Context(), []string{"restore-check", "--enrollment", target.Enrollment,
		"--manifest", target.Manifest, "--receipt", filepath.Join(root, "absent-receipt.json"),
		"--checkpoint", filepath.Join(root, "absent-checkpoint.json")}, &out, &stderr)
	var failure contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &failure); code == 0 || out.Len() != 0 || err != nil ||
		failure.Code != contracts.CodeInvalid || failure.Message != "delivery restore-check requires an absolute --candidate-root" {
		t.Fatalf("expected the offline missing root refusal, got code %d, output %q, error %q", code, out.String(), stderr.String())
	}
}
