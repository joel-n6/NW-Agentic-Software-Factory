package github

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestCandidateArchiveBindsBothAttestationsToExactAttempt(t *testing.T) {
	requireCandidateVerificationPlatform(t)
	const contents = "synthetic archive fixture"
	const sbom = `{"spdxVersion":"SPDX-2.3","files":[{"fixture":9007199254740993}]}`
	const attemptURL = "https://github.com/fixture/example/actions/runs/99/attempts/3"
	hash := contracts.SHA256([]byte(contents))
	for _, tc := range []struct {
		name, failure string
	}{
		{"verified archive and SPDX", ""},
		{"rounded CLI statement does not alter signed SPDX", "rounded statement"},
		{"mismatched SPDX bytes", "inventory"},
		{"wrong attested source", "source"},
		{"wrong workflow attempt", "attempt"},
		{"wrong repository ID", "repository"},
		{"wrong signer identity", "signer"},
		{"wrong subject hash", "digest"},
		{"wrong provenance invocation", "provenance"},
		{"bad checksum", "checksum"},
		{"missing checksum", "missing checksum"},
		{"missing archive", "missing archive"},
		{"missing inventory", "missing inventory"},
		{"canceled verifier", "canceled"},
		{"unconfirmed helper stop", "unconfirmed stop"},
		{"linked archive", "link"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			build := ReleaseBuild{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 9007199254740993},
				State: "artifact_observed", Revision: headSHA, RunID: 99, Attempt: 3, ArtifactID: 71}
			save := func(name, body string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
			}
			checksum := hash
			if tc.failure == "checksum" {
				checksum = contracts.SHA256([]byte("different archive"))
			}
			save(candidateArchive+".sha256", checksum+"  "+candidateArchive+"\n")
			if tc.failure == "missing checksum" {
				if err := os.Remove(filepath.Join(dir, candidateArchive+".sha256")); err != nil {
					t.Fatal(err)
				}
			}
			save(candidateArchive+".spdx.json", sbom)
			if tc.failure == "missing inventory" {
				if err := os.Remove(filepath.Join(dir, candidateArchive+".spdx.json")); err != nil {
					t.Fatal(err)
				}
			}
			if tc.failure == "link" {
				save("linked-file", contents)
				if err := os.Symlink("linked-file", filepath.Join(dir, candidateArchive)); err != nil {
					t.Skipf("fixture symlinks unavailable: %v", err)
				}
			} else {
				save(candidateArchive, contents)
			}
			if tc.failure == "missing archive" {
				if err := os.Remove(filepath.Join(dir, candidateArchive)); err != nil {
					t.Fatal(err)
				}
			}
			calls := 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			out, err := verifyCandidateArchive(ctx, build, dir, func(_ context.Context, temp string, args []string) ([]byte, error) {
				calls++
				if tc.failure == "canceled" {
					cancel()
					return nil, contracts.Reject(contracts.CodeConflict, "GitHub CLI attestation verification failed")
				}
				if tc.failure == "unconfirmed stop" {
					cancel()
					return nil, contracts.WithCause(contracts.CodeUnknown, "verifier process termination is unconfirmed", errVerifierShutdownUnconfirmed)
				}
				predicate := provenancePredicate
				if calls == 2 {
					predicate = spdxPredicate
				}
				want := []string{"attestation", "verify", filepath.Join(temp, candidateArchive), "--repo", "fixture/example",
					"--source-ref", "refs/heads/main",
					"--cert-identity", "https://github.com/fixture/example/" + candidateWorkflow + "@refs/heads/main",
					"--source-digest", headSHA, "--signer-digest", headSHA, "--deny-self-hosted-runners", "--predicate-type", predicate, "--format", "json", "--limit", "8",
					"--jq", `[.[] | select(.verificationResult.signature.certificate.runInvocationURI == "https://github.com/fixture/example/actions/runs/99/attempts/3")]`}
				if temp == dir || !slices.Equal(args, want) {
					t.Fatalf("verification omitted a signer or source pin: %v", args)
				}
				staged, err := os.ReadFile(args[2])
				if err != nil || !bytes.Equal(staged, []byte(contents)) {
					t.Fatalf("did not verify the same staged bytes for both attestations: %v", err)
				}
				if calls == 1 {
					save(candidateArchive, "changed original file after staging")
				}
				cert := map[string]string{"subjectAlternativeName": "https://github.com/fixture/example/" + candidateWorkflow + "@refs/heads/main",
					"sourceRepositoryIdentifier": strconv.FormatUint(build.Repository.ID, 10),
					"runInvocationURI":           attemptURL, "sourceRepositoryDigest": headSHA, "buildSignerDigest": headSHA}
				subject := map[string]any{"name": candidateArchive, "digest": map[string]string{"sha256": hash}}
				invocation := attemptURL
				switch tc.failure {
				case "repository":
					cert["sourceRepositoryIdentifier"] = "9007199254740992"
				case "signer":
					cert["subjectAlternativeName"] += "/delegate"
				case "attempt":
					cert["runInvocationURI"] = "https://github.com/fixture/example/actions/runs/99/attempts/2"
				case "source":
					cert["buildSignerDigest"] = newSHA
				case "digest":
					subject["digest"] = map[string]string{"sha256": newSHA}
				case "provenance":
					invocation += "/different"
				}
				statement := map[string]any{"predicateType": predicate, "subject": []any{subject},
					"predicate": map[string]any{"runDetails": map[string]any{"metadata": map[string]string{"invocationId": invocation}}}}
				if predicate == spdxPredicate {
					statement["predicate"] = json.RawMessage(sbom)
					if tc.failure == "inventory" {
						statement["predicate"] = json.RawMessage(`{"spdxVersion":"SPDX-2.3","files":[{"fixture":9007199254740992}]}`)
					}
				}
				payload, err := json.Marshal(statement)
				if err != nil {
					return nil, err
				}
				reportedStatement := any(statement)
				if tc.failure == "rounded statement" && predicate == spdxPredicate {
					reportedStatement = map[string]any{"predicateType": predicate, "subject": []any{subject},
						"predicate": json.RawMessage(`{"spdxVersion":"SPDX-2.3","files":[{"fixture":9007199254740992}]}`)}
				}
				return json.Marshal([]any{map[string]any{
					"attestation":        map[string]any{"bundle": map[string]any{"dsseEnvelope": map[string]string{"payload": base64.StdEncoding.EncodeToString(payload)}}},
					"verificationResult": map[string]any{"signature": map[string]any{"certificate": cert}, "statement": reportedStatement},
				}})
			})
			if tc.failure == "canceled" {
				var rejected *contracts.Error
				if calls != 1 || !errors.As(err, &rejected) || rejected.Code != contracts.CodeCanceled ||
					!errors.Is(err, context.Canceled) || out.ArchiveSHA256 != "" {
					t.Fatalf("canceled verification was not preserved: %+v, %v", out, err)
				}
				return
			}
			if tc.failure == "unconfirmed stop" {
				var rejected *contracts.Error
				if calls != 1 || !errors.As(err, &rejected) || rejected.Code != contracts.CodeUnknown ||
					!errors.Is(err, errVerifierShutdownUnconfirmed) || out.ArchiveSHA256 != "" {
					t.Fatalf("unconfirmed helper stop was lost: %+v, %v", out, err)
				}
				return
			}
			if tc.failure != "" && tc.failure != "rounded statement" {
				if err == nil || out.ArchiveSHA256 != "" {
					t.Fatalf("mismatched evidence verified: %+v, %v", out, err)
				}
				if (tc.failure == "checksum" || tc.failure == "missing checksum" || tc.failure == "missing archive" || tc.failure == "missing inventory" || tc.failure == "link") && calls != 0 {
					t.Fatal("invalid local files reached the verifier")
				}
				if tc.failure == "missing checksum" || tc.failure == "missing archive" || tc.failure == "missing inventory" {
					var rejected *contracts.Error
					if !errors.As(err, &rejected) || rejected.Code != contracts.CodeUnknown || !errors.Is(err, os.ErrNotExist) {
						t.Fatalf("missing checksum returned %v", err)
					}
				}
				return
			}
			if err != nil || calls != 2 || out.ArchiveSHA256 != hash || out.SBOMSHA256 != contracts.SHA256([]byte(sbom)) || out.Attempt != 3 {
				t.Fatalf("verified evidence changed: %+v, %v", out, err)
			}
		})
	}
}

func TestSnapshotGitHubCLIPinsExecutableBytes(t *testing.T) {
	requireCandidateVerificationPlatform(t)
	dir := t.TempDir()
	path := filepath.Join(dir, "gh")
	original := append([]byte{0x7f, 'E', 'L', 'F'}, []byte("reviewed executable bytes")...)
	if runtime.GOOS == "darwin" {
		original = append([]byte{0xcf, 0xfa, 0xed, 0xfe}, []byte("reviewed executable bytes")...)
	}
	if err := os.WriteFile(path, original, 0700); err != nil {
		t.Fatal(err)
	}
	snapshot, cleanup, err := snapshotGitHubCLI(path, contracts.SHA256(original))
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup()
	if snapshot == path || filepath.Dir(snapshot) == dir {
		t.Fatalf("verifier was not copied into private storage: %s", snapshot)
	}
	if err := os.WriteFile(path, []byte("substituted executable"), 0700); err != nil {
		t.Fatal(err)
	}
	actual, err := os.ReadFile(snapshot)
	if err != nil || !bytes.Equal(actual, original) {
		t.Fatalf("snapshot changed after source substitution: %q, %v", actual, err)
	}
	if _, cleanup, err := snapshotGitHubCLI(path, contracts.SHA256(original)); err == nil || cleanup != nil {
		t.Fatal("substituted executable matched the reviewed digest")
	}
	link := filepath.Join(dir, "linked-gh")
	if err := os.Symlink(path, link); err != nil {
		t.Fatal(err)
	}
	if _, cleanup, err := snapshotGitHubCLI(link, contracts.SHA256(original)); err == nil || cleanup != nil {
		t.Fatal("symlinked executable was accepted")
	}
}

func TestSnapshotGitHubCLIRejectsLauncherScript(t *testing.T) {
	requireCandidateVerificationPlatform(t)
	path := filepath.Join(t.TempDir(), "gh")
	script := []byte("#!/bin/sh\nexec /mutable/gh \"$@\"\n")
	if err := os.WriteFile(path, script, 0700); err != nil {
		t.Fatal(err)
	}
	_, cleanup, err := snapshotGitHubCLI(path, contracts.SHA256(script))
	var typed *contracts.Error
	if cleanup != nil || !errors.As(err, &typed) || typed.Code != contracts.CodeInvalid {
		t.Fatalf("launcher script was accepted as pinned verifier: %v", err)
	}
}

func TestMissingGitHubCLIDirectoryIsUnavailableEvidence(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "gh")
	_, err := snapshotGitHubCLIIn(t.Context(), t.TempDir(), path, contracts.SHA256([]byte("reviewed")))
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing verifier directory was not reported as unavailable: %v", err)
	}
}

func TestAttestationOutputOverflowReportsManualVerification(t *testing.T) {
	output := &boundedAttestationOutput{}
	if _, err := output.Write(make([]byte, maxGHAttestation+1)); err == nil || !output.overflow {
		t.Fatal("oversized attestation output was accepted")
	}
	err := verifierCommandFailure(errors.New("synthetic CLI exit"), output)
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown ||
		!strings.Contains(err.Error(), "attestation output exceeded") ||
		!strings.Contains(err.Error(), "verify the selected run manually") {
		t.Fatalf("oversized attestation lacked actionable diagnostic: %v", err)
	}
}

func TestVerifierCommandPreservesSpecificUnknownCause(t *testing.T) {
	missing := contracts.WithCause(contracts.CodeUnknown, "verifier guardian at /bin/sleep is unavailable", os.ErrNotExist)
	err := verifierCommandFailure(missing, &boundedAttestationOutput{})
	if !errors.Is(err, os.ErrNotExist) || !strings.Contains(err.Error(), "/bin/sleep") {
		t.Fatalf("specific guardian failure was hidden: %v", err)
	}
}

func TestUnusableVerificationStagingHasTypedCause(t *testing.T) {
	_, err := privateVerificationDirIn(filepath.Join(t.TempDir(), "missing"), "verify-")
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing staging root was not unknown: %v", err)
	}
	_, err = privateVerificationDirIn("/tmp", "bad/prefix")
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown {
		t.Fatalf("failed staging creation was not unknown: %v", err)
	}
}

func TestMissingAttestationIsNotAnEvidenceMismatch(t *testing.T) {
	entries := make([]map[string]any, maxAttestationSearch)
	for i := range entries {
		entries[i] = map[string]any{"verificationResult": map[string]any{}}
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		t.Fatal(err)
	}
	matched := matchCandidateAttestation(raw, provenancePredicate,
		contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1}, headSHA, "attempt", headSHA, nil)
	if matched {
		t.Fatal("bounded search matched missing evidence")
	}
	matched = matchCandidateAttestation([]byte(`[]`), provenancePredicate,
		contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1}, headSHA, "attempt", headSHA, nil)
	if matched {
		t.Fatal("empty search matched missing evidence")
	}
}

func TestVerificationCLIEnvironmentDisablesForcedColor(t *testing.T) {
	t.Setenv("CLICOLOR_FORCE", "1")
	t.Setenv("GH_FORCE_TTY", "80")
	t.Setenv("LD_PRELOAD", "/tmp/hostile.so")
	t.Setenv("GH_TOKEN", "untrusted-process-token")
	t.Setenv("GITHUB_TOKEN", "untrusted-fallback-token")
	t.Setenv("DBUS_SESSION_BUS_ADDRESS", "unix:path=/run/user/1000/bus")
	t.Setenv("GH_CONFIG_DIR", "/tmp/hostile-gh-config")
	t.Setenv("HTTPS_PROXY", "https://hostile.invalid")
	staging := t.TempDir()
	env, err := verificationCLIEnvironment(staging, "fixture-token")
	if err != nil {
		t.Fatal(err)
	}
	authPresent := false
	configIsolated := false
	for _, item := range env {
		if item == "CLICOLOR_FORCE=1" || item == "GH_FORCE_TTY=80" || item == "LD_PRELOAD=/tmp/hostile.so" ||
			item == "DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/1000/bus" ||
			item == "GH_CONFIG_DIR=/tmp/hostile-gh-config" || item == "HTTPS_PROXY=https://hostile.invalid" ||
			item == "GH_TOKEN=untrusted-process-token" || item == "GITHUB_TOKEN=untrusted-fallback-token" {
			t.Fatal("untrusted process setting reached verifier")
		}
		if item == "GH_TOKEN=fixture-token" {
			authPresent = true
		}
		if item == "GH_CONFIG_DIR="+filepath.Join(staging, "gh-config") {
			configIsolated = true
		}
	}
	if !authPresent || !configIsolated {
		t.Fatal("isolated GitHub authentication context was not configured")
	}
}

func TestVerificationCLIEnvironmentRequiresExplicitToken(t *testing.T) {
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	_, err := verificationCLIEnvironment(t.TempDir(), "")
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeInvalid {
		t.Fatalf("missing token returned %v", err)
	}
}

func TestVerificationDeadlineReturnsWhileStagingIsBlocked(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan struct{})
	release := make(chan struct{})
	workerDone := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := verifyCandidateWithDeadline(ctx, func(context.Context, *verificationProcessGate) (VerifiedCandidateArchive, error) {
			close(entered)
			defer close(workerDone)
			<-release
			return VerifiedCandidateArchive{}, nil
		})
		result <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-result:
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown {
			t.Fatalf("blocked staging returned %v", err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("blocked staging prevented cancellation")
	}
	close(release)
	<-workerDone
}

func TestVerificationCancellationWaitsForActiveChild(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	started := make(chan *verificationProcessGate, 1)
	release := make(chan struct{})
	cleanup := make(chan struct{})
	childStopped := make(chan struct{})
	workerDone := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := verifyCandidateWithDeadline(ctx, func(ctx context.Context, gate *verificationProcessGate) (VerifiedCandidateArchive, error) {
			if err := gate.begin(ctx); err != nil {
				return VerifiedCandidateArchive{}, err
			}
			started <- gate
			<-release
			gate.end()
			close(childStopped)
			defer close(workerDone)
			<-cleanup
			return VerifiedCandidateArchive{}, nil
		})
		result <- err
	}()
	gate := <-started
	cancel()
	deadline := time.After(time.Second)
	for {
		gate.mu.Lock()
		closing := gate.closing
		gate.mu.Unlock()
		if closing {
			break
		}
		select {
		case <-deadline:
			t.Fatal("cancellation did not close the process gate")
		default:
			runtime.Gosched()
		}
	}
	select {
	case <-result:
		t.Fatal("verification returned while the authenticated child was active")
	default:
	}
	close(release)
	<-childStopped
	select {
	case <-result:
		t.Fatal("verification returned before private staging cleanup")
	default:
	}
	close(cleanup)
	select {
	case err := <-result:
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeCanceled {
			t.Fatalf("canceled verification returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("verification did not finish after child exit")
	}
	<-workerDone
}

func TestMissingCandidateDownloadDirectoryIsUnknown(t *testing.T) {
	build := ReleaseBuild{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 7},
		State: "artifact_observed", Revision: headSHA, RunID: 99, Attempt: 3, ArtifactID: 71}
	missing := filepath.Join(t.TempDir(), "removed")
	_, err := verifyCandidateArchiveIn(t.Context(), build, missing, t.TempDir(), nil)
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown {
		t.Fatalf("missing download directory returned %v, want unknown", err)
	}
}

func TestFailedVerificationCleanupDiscardsReceipt(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "ordinary-file")
	if err := os.WriteFile(parent, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	verified := VerifiedCandidateArchive{SchemaVersion: contracts.Version}
	var resultErr error
	reportVerificationCleanup(filepath.Join(parent, "child"), &verified, &resultErr)
	var typed *contracts.Error
	if !errors.As(resultErr, &typed) || typed.Code != contracts.CodeUnknown || verified != (VerifiedCandidateArchive{}) {
		t.Fatalf("failed cleanup retained receipt or lost uncertainty: %v, %+v", resultErr, verified)
	}
}

func TestCombinedShutdownAndCleanupFailureWarnsAboutToken(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "ordinary-file")
	if err := os.WriteFile(parent, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	verified := VerifiedCandidateArchive{SchemaVersion: contracts.Version}
	var resultErr error = contracts.WithCause(contracts.CodeUnknown, "helper stop unconfirmed", errVerifierShutdownUnconfirmed)
	reportVerificationCleanup(filepath.Join(parent, "child"), &verified, &resultErr)
	if verified != (VerifiedCandidateArchive{}) || !errors.Is(resultErr, errVerifierShutdownUnconfirmed) ||
		!strings.Contains(resultErr.Error(), "stop using the scoped token") ||
		!strings.Contains(resultErr.Error(), "inspect private verification directories") {
		t.Fatalf("combined failure lost one recovery action: %v, %+v", resultErr, verified)
	}
}

func TestCanceledVerificationPreservesCleanupFailure(t *testing.T) {
	parent := filepath.Join(t.TempDir(), "ordinary-file")
	if err := os.WriteFile(parent, []byte("synthetic"), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := verifyCandidateWithDeadline(ctx, func(ctx context.Context, _ *verificationProcessGate) (verified VerifiedCandidateArchive, verifyErr error) {
			close(entered)
			<-ctx.Done()
			reportVerificationCleanup(filepath.Join(parent, "child"), &verified, &verifyErr)
			return verified, verifyErr
		})
		result <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-result:
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, errVerificationCleanup) {
			t.Fatalf("canceled verification lost cleanup failure: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled verification did not return")
	}
}

func TestCanceledVerificationPreservesUnconfirmedHelperStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	entered := make(chan struct{})
	result := make(chan error, 1)
	go func() {
		_, err := verifyCandidateWithDeadline(ctx, func(ctx context.Context, _ *verificationProcessGate) (VerifiedCandidateArchive, error) {
			close(entered)
			<-ctx.Done()
			return VerifiedCandidateArchive{}, contracts.WithCause(contracts.CodeUnknown,
				"verifier process termination is unconfirmed", errVerifierShutdownUnconfirmed)
		})
		result <- err
	}()
	<-entered
	cancel()
	select {
	case err := <-result:
		var typed *contracts.Error
		if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, errVerifierShutdownUnconfirmed) {
			t.Fatalf("canceled verification lost unconfirmed helper stop: %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled verification did not return")
	}
}

type failedCandidateReader struct{ cause error }

func (r failedCandidateReader) Read([]byte) (int, error) { return 0, r.cause }

func TestCandidateReadFailureIsNotOversize(t *testing.T) {
	cause := errors.New("synthetic read failure")
	_, err := readBoundedCandidate(failedCandidateReader{cause}, 512)
	if !errors.Is(err, cause) {
		t.Fatalf("candidate read lost filesystem failure: %v", err)
	}
	var typed *contracts.Error
	if errors.As(err, &typed) && typed.Code == contracts.CodeInvalid {
		t.Fatalf("candidate read failure was classified as oversized: %v", err)
	}
}

type cancelOnCopyWrite struct {
	cancel context.CancelFunc
	writes int
}

func (w *cancelOnCopyWrite) Write(p []byte) (int, error) {
	w.writes++
	w.cancel()
	return len(p), nil
}

func TestCandidateCopyStopsBetweenChunksOnCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	writer := &cancelOnCopyWrite{cancel: cancel}
	large := bytes.NewReader(make([]byte, 128*1024))
	n, err := io.Copy(contextWriter{ctx, writer}, contextReader{ctx, large})
	if !errors.Is(err, context.Canceled) || n >= 128*1024 || writer.writes != 1 {
		t.Fatalf("copy continued after cancellation: bytes=%d, writes=%d, error=%v", n, writer.writes, err)
	}
}

func TestUnconfirmedVerifierChildStopIsBounded(t *testing.T) {
	childDone := make(chan struct{})
	err := waitForVerifierChild(childDone, context.DeadlineExceeded, time.Millisecond)
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown || !errors.Is(err, context.DeadlineExceeded) ||
		!errors.Is(err, errVerifierShutdownUnconfirmed) || !strings.Contains(err.Error(), "stop using the scoped token") ||
		!strings.Contains(err.Error(), "inspect private verification directories") {
		t.Fatalf("unconfirmed child stop returned %v", err)
	}
}

func TestStalledCleanupRetainsUnconfirmedShutdownWarning(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ready := make(chan struct{})
	release := make(chan struct{})
	defer close(release)
	go func() {
		<-ready
		cancel()
	}()
	_, err := verifyCandidateWithDeadline(ctx, func(ctx context.Context, gate *verificationProcessGate) (VerifiedCandidateArchive, error) {
		if err := gate.begin(ctx); err != nil {
			return VerifiedCandidateArchive{}, err
		}
		gate.noteUnconfirmedShutdown()
		gate.end()
		close(ready)
		<-release // A stalled private staging cleanup has not published its result.
		return VerifiedCandidateArchive{}, nil
	})
	var typed *contracts.Error
	if !errors.As(err, &typed) || typed.Code != contracts.CodeUnknown ||
		!strings.Contains(err.Error(), "stop using the scoped token") ||
		!strings.Contains(err.Error(), "inspect private verification directories") {
		t.Fatalf("stalled cleanup lost shutdown recovery warning: %v", err)
	}
}

func TestVerificationStagingIgnoresCallerTempDirectory(t *testing.T) {
	requireCandidateVerificationPlatform(t)
	hostile := t.TempDir()
	if err := os.Chmod(hostile, 0777); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", hostile)
	staged, err := privateVerificationDir("factory-test-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(staged)
	if filepath.Dir(staged) == hostile {
		t.Fatal("staging used caller-controlled TMPDIR")
	}
	info, err := os.Stat(staged)
	if err != nil || info.Mode().Perm() != 0700 {
		t.Fatalf("staging is not owner-only: %v, %v", info, err)
	}
}

func requireCandidateVerificationPlatform(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("release archive verification staging is qualified on macOS and Linux")
	}
}
