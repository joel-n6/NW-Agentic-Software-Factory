package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
)

func TestFailedBranchCreationKeepsStructuredRetryReceiptAndNonzeroExit(t *testing.T) {
	retry := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	failure := contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck")
	for _, test := range []struct {
		command string
		retry   time.Time
		written bool
	}{
		{"branch-create", retry, true},
		{"branch-create", time.Time{}, false},
		{"draft-create", retry, false},
	} {
		var stdout, stderr bytes.Buffer
		receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
			Reason: "public_recheck_limited", DispatchStatus: "not_attempted", RetryAt: test.retry}
		if code := reportCommandFailure(test.command, receipt, failure, &stdout, &stderr); code != 1 {
			t.Fatalf("%s returned successful exit", test.command)
		}
		if (stdout.Len() != 0) != test.written {
			t.Fatalf("%s emitted unexpected failure receipt: %s", test.command, stdout.String())
		}
		if test.written {
			var got github.BranchCreation
			if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || !got.RetryAt.Equal(retry) {
				t.Fatalf("branch failure lost structured retry time: %+v, %v", got, err)
			}
		}
		var coded contracts.Error
		if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil || coded.Code != contracts.CodeUnknown {
			t.Fatalf("branch failure lost its structured error: %+v, %v", coded, err)
		}
	}
}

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

func TestFailedBranchCreationReportsUnconfirmedRevocationWithoutRetry(t *testing.T) {
	expires := time.Date(2026, 12, 8, 12, 5, 0, 0, time.UTC)
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "unconfirmed",
		Reason: "token_revocation_unconfirmed", DispatchStatus: "not_attempted",
		AppScope: &github.AppScopeObservation{RevocationStatus: "unconfirmed", ExpiresAt: &expires}}
	var stdout, stderr bytes.Buffer
	if code := reportCommandFailure("branch-create", receipt,
		contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"),
		&stdout, &stderr); code != 1 {
		t.Fatal("branch failure returned successful exit")
	}
	var got github.BranchCreation
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Reason != "token_revocation_unconfirmed" {
		t.Fatalf("unconfirmed revocation receipt missing: %+v, %v", got, err)
	}
	var coded contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil ||
		!strings.Contains(coded.Message, "App token revocation is unconfirmed") ||
		!strings.Contains(coded.Message, expires.Format(time.RFC3339)) {
		t.Fatalf("successful receipt masked live token warning: %+v, %v", coded, err)
	}
}

func TestRateLimitedBranchRecheckEmitsReceiptWithoutRetryTime(t *testing.T) {
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
		Reason: "public_recheck_rate_limited", DispatchStatus: "not_attempted",
		AppScope: &github.AppScopeObservation{RevocationStatus: "revoked"}}
	var stdout, stderr bytes.Buffer
	if code := reportCommandFailure("branch-create", receipt,
		contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"),
		&stdout, &stderr); code != 1 {
		t.Fatal("rate-limited recheck returned success")
	}
	var got github.BranchCreation
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.Reason != receipt.Reason {
		t.Fatalf("headerless rate limit lost its structured receipt: %+v, %v", got, err)
	}
}

func TestBranchFailureSurvivesClosedStdoutPipe(t *testing.T) {
	if os.Getenv("NWA_TEST_CLOSED_BRANCH_STDOUT") == "1" {
		_, _ = io.Copy(io.Discard, os.Stdin)
		expires := time.Date(2026, 12, 8, 12, 5, 0, 0, time.UTC)
		receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
			Reason: "public_recheck_rate_limited", DispatchStatus: "not_attempted",
			RetryAt:  time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC),
			AppScope: &github.AppScopeObservation{RevocationStatus: "unconfirmed", ExpiresAt: &expires}}
		os.Exit(reportCommandFailure("branch-create", receipt,
			contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"),
			os.Stdout, os.Stderr))
	}
	child := exec.Command(os.Args[0], "-test.run=^TestBranchFailureSurvivesClosedStdoutPipe$")
	child.Env = append(os.Environ(), "NWA_TEST_CLOSED_BRANCH_STDOUT=1")
	stdin, err := child.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	child.Stderr = &stderr
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	_ = stdout.Close()
	_ = stdin.Close()
	if err := child.Wait(); err == nil || child.ProcessState.ExitCode() != 1 {
		t.Fatalf("closed stdout lost the branch failure: %v; %s", err, stderr.String())
	}
	var coded contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil || coded.Code != contracts.CodeUnknown ||
		!strings.Contains(coded.Message, "receipt delivery to stdout is unconfirmed") ||
		!strings.Contains(coded.Message, "App token revocation is unconfirmed") ||
		!strings.Contains(coded.Message, "2026-12-08T12:05:00Z") {
		t.Fatalf("closed stdout lost the diagnostic: %+v, %v", coded, err)
	}
}

type failingBranchReceiptWriter struct{}

func (failingBranchReceiptWriter) Write([]byte) (int, error) {
	return 0, errors.New("synthetic stdout failure")
}

type stalledBranchReceiptWriter struct {
	release  chan struct{}
	finished chan struct{}
}

func (writer stalledBranchReceiptWriter) Write(data []byte) (int, error) {
	<-writer.release
	writer.finished <- struct{}{}
	return len(data), nil
}

func TestFailedBranchCreationReportsStalledStdout(t *testing.T) {
	writer := stalledBranchReceiptWriter{release: make(chan struct{}), finished: make(chan struct{}, 1)}
	defer func() {
		close(writer.release)
		<-writer.finished
	}()
	var stderr bytes.Buffer
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
		Reason: "public_recheck_rate_limited", RetryAt: time.Now().Add(time.Minute)}
	if code := reportCommandFailure("branch-create", receipt,
		contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"),
		writer, &stderr); code != 1 {
		t.Fatal("stalled stdout returned success")
	}
	var coded contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil ||
		!strings.Contains(coded.Message, "receipt delivery to stdout is unconfirmed") {
		t.Fatalf("stalled stdout lost the cleanup diagnostic: %+v, %v", coded, err)
	}
}

func TestBranchFailureReturnsWithSharedStalledOutput(t *testing.T) {
	writer := stalledBranchReceiptWriter{release: make(chan struct{}), finished: make(chan struct{}, 2)}
	defer func() {
		close(writer.release)
		<-writer.finished
		<-writer.finished
	}()
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
		Reason: "public_recheck_rate_limited", RetryAt: time.Now().Add(time.Minute)}
	if code := reportCommandFailure("branch-create", receipt,
		contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"), writer, writer); code != 1 {
		t.Fatal("shared stalled output returned success")
	}
}

type partialBranchReceiptWriter struct {
	calls int
	bytes.Buffer
}

func (writer *partialBranchReceiptWriter) Write(data []byte) (int, error) {
	writer.calls++
	if writer.calls > 1 {
		return writer.Buffer.Write(data)
	}
	count := len(data) / 2
	_, _ = writer.Buffer.Write(data[:count])
	return count, errors.New("synthetic partial stdout failure")
}

func TestBranchReceiptPartialWriteIsNotRetried(t *testing.T) {
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "unconfirmed",
		Reason: "token_revocation_unconfirmed", DispatchStatus: "not_attempted",
		AppScope: &github.AppScopeObservation{RevocationStatus: "unconfirmed"}}
	writer := &partialBranchReceiptWriter{}
	err := writeBranchReceipt(writer, receipt)
	if err == nil {
		t.Fatal("partial stdout write succeeded")
	}
	var stderr bytes.Buffer
	if code := writeCommandFailure(err, receipt, true, &stderr); code != 1 || writer.calls != 1 {
		t.Fatalf("partial receipt was retried: code=%d calls=%d", code, writer.calls)
	}
	var coded contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil ||
		!strings.Contains(coded.Message, "App token revocation is unconfirmed") {
		t.Fatalf("partial receipt lost cleanup diagnostic: %+v, %v", coded, err)
	}
}

func TestFailedBranchReceiptWriteIsReported(t *testing.T) {
	retry := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	receipt := github.BranchCreation{SchemaVersion: contracts.Version, State: "blocked",
		Reason: "public_recheck_rate_limited", DispatchStatus: "not_attempted", RetryAt: retry}
	var stderr bytes.Buffer
	if code := reportCommandFailure("branch-create", receipt,
		contracts.Reject(contracts.CodeUnknown, "GitHub limited the public recheck"),
		failingBranchReceiptWriter{}, &stderr); code != 1 {
		t.Fatal("branch failure returned successful exit")
	}
	var coded contracts.Error
	if err := json.Unmarshal(stderr.Bytes(), &coded); err != nil || coded.Code != contracts.CodeUnknown ||
		!strings.Contains(coded.Message, "branch retry receipt delivery to stdout is unconfirmed") {
		t.Fatalf("receipt write failure was not reported: %+v, %v", coded, err)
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
