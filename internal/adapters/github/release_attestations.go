package github

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	stdjson "encoding/json"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	candidateArchive     = "nw-agentic-software-factory-darwin-arm64.tar.gz"
	provenancePredicate  = "https://slsa.dev/provenance/v1"
	spdxPredicate        = "https://spdx.dev/Document/v2.3"
	maxCandidateArchive  = 256 << 20
	maxCandidateSPDX     = 8 << 20
	maxGHAttestation     = 32 << 20
	maxGitHubCLI         = 128 << 20
	maxAttestationSearch = 8
)

type VerifiedCandidateArchive struct {
	SchemaVersion   int                              `json:"schema_version"`
	Repository      contracts.PublicGitHubRepository `json:"repository"`
	Revision        string                           `json:"revision"`
	RunID           uint64                           `json:"run_id,string"`
	Attempt         uint64                           `json:"attempt,string"`
	ArtifactID      uint64                           `json:"artifact_id,string,omitzero"`
	ArchiveSHA256   string                           `json:"archive_sha256"`
	SBOMSHA256      string                           `json:"sbom_sha256"`
	GitHubCLISHA256 string                           `json:"github_cli_sha256,omitempty"`
}

var errVerificationCleanup = errors.New("verifier staging cleanup failed")
var errVerifierShutdownUnconfirmed = errors.New("verifier process group termination unconfirmed")

// VerifyCandidateArchive verifies a private snapshot of the downloaded files.
// The GitHub CLI verifies the signatures; Factory binds them to numeric repo,
// source, workflow attempt and the exact local archive and SPDX bytes.
func VerifyCandidateArchive(ctx context.Context, build ReleaseBuild, directory, ghBinary, ghSHA256, token string) (VerifiedCandidateArchive, error) {
	return verifyCandidateWithDeadline(ctx, func(ctx context.Context, gate *verificationProcessGate) (verified VerifiedCandidateArchive, verifyErr error) {
		cliStage, err := privateVerificationDir("factory-gh-verify-")
		if err != nil {
			return VerifiedCandidateArchive{}, err
		}
		defer reportVerificationCleanup(cliStage, &verified, &verifyErr)
		archiveStage, err := privateVerificationDir("factory-candidate-verify-")
		if err != nil {
			return VerifiedCandidateArchive{}, err
		}
		defer reportVerificationCleanup(archiveStage, &verified, &verifyErr)
		gh, err := snapshotGitHubCLIIn(ctx, cliStage, ghBinary, ghSHA256)
		if err != nil {
			return VerifiedCandidateArchive{}, err
		}
		if err := ctx.Err(); err != nil {
			return VerifiedCandidateArchive{}, interruptedCandidateVerification(err)
		}
		verified, err = verifyCandidateArchiveIn(ctx, build, directory, archiveStage, func(ctx context.Context, dir string, args []string) ([]byte, error) {
			if err := gate.begin(ctx); err != nil {
				return nil, interruptedCandidateVerification(err)
			}
			defer gate.end()
			cmd := exec.CommandContext(ctx, gh, args...)
			cmd.Dir = dir
			cmd.WaitDelay = 3 * time.Second
			cliEnv, err := verificationCLIEnvironment(dir, token)
			if err != nil {
				return nil, err
			}
			cmd.Env = cliEnv
			configureVerifierProcess(cmd)
			output := &boundedAttestationOutput{}
			cmd.Stdout = output
			if err := runVerifierCommand(ctx, cmd); err != nil {
				if errors.Is(err, errVerifierShutdownUnconfirmed) {
					gate.noteUnconfirmedShutdown()
				}
				return nil, verifierCommandFailure(err, output)
			}
			return output.data.Bytes(), nil
		})
		if err == nil {
			verified.GitHubCLISHA256 = ghSHA256
		}
		return verified, err
	})
}

func verifierCommandFailure(err error, output *boundedAttestationOutput) error {
	var typed *contracts.Error
	if errors.As(err, &typed) {
		return err
	}
	message := "GitHub CLI attestation verification was unavailable"
	if errors.Is(err, syscall.EACCES) {
		message = "verified GitHub CLI could not execute from trusted staging; check for a noexec mount"
	}
	if output.overflow {
		message = "attestation output exceeded the supported size; verify the selected run manually"
	}
	if errors.Is(err, errVerifierShutdownUnconfirmed) {
		message += "; verifier shutdown is unconfirmed; stop using the scoped token"
	}
	return contracts.WithCause(contracts.CodeUnknown, message, err)
}

func reportVerificationCleanup(path string, verified *VerifiedCandidateArchive, resultErr *error) {
	if err := os.RemoveAll(path); err != nil {
		*verified = VerifiedCandidateArchive{}
		message := "verifier staging cleanup failed; inspect private verification directories before retrying"
		if errors.Is(*resultErr, errVerifierShutdownUnconfirmed) {
			message = "verifier shutdown and staging cleanup are unconfirmed; stop using the scoped token and inspect private verification directories"
		}
		*resultErr = contracts.WithCause(contracts.CodeUnknown, message, errors.Join(errVerificationCleanup, *resultErr, err))
	}
}

func runVerifierCommand(ctx context.Context, cmd *exec.Cmd) error {
	return runVerifierProcess(ctx, cmd)
}

// File I/O on a stalled filesystem may block inside the kernel. The public
// CLI can still honor its deadline: its caller leaves this read-only worker
// behind and exits, while the worker cleans up if the filesystem recovers.
type verificationProcessGate struct {
	mu                  sync.Mutex
	closing             bool
	childDone           chan struct{}
	shutdownUnconfirmed bool
}

func (g *verificationProcessGate) noteUnconfirmedShutdown() {
	g.mu.Lock()
	g.shutdownUnconfirmed = true
	g.mu.Unlock()
}

func (g *verificationProcessGate) unconfirmedShutdown() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.shutdownUnconfirmed
}

func (g *verificationProcessGate) begin(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	if g.closing {
		return context.Canceled
	}
	g.childDone = make(chan struct{})
	return nil
}

func (g *verificationProcessGate) end() {
	g.mu.Lock()
	close(g.childDone)
	g.childDone = nil
	g.mu.Unlock()
}

func (g *verificationProcessGate) close() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.closing = true
	return g.childDone
}

func verifyCandidateWithDeadline(ctx context.Context, work func(context.Context, *verificationProcessGate) (VerifiedCandidateArchive, error)) (VerifiedCandidateArchive, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return VerifiedCandidateArchive{}, interruptedCandidateVerification(err)
	}
	type result struct {
		verified VerifiedCandidateArchive
		err      error
	}
	done := make(chan result, 1)
	gate := &verificationProcessGate{}
	go func() {
		verified, err := work(ctx, gate)
		done <- result{verified, err}
	}()
	select {
	case <-ctx.Done():
		if childDone := gate.close(); childDone != nil {
			if err := waitForVerifierChild(childDone, ctx.Err(), 3*time.Second); err != nil {
				return VerifiedCandidateArchive{}, err
			}
		}
		// The worker owns both private staging directories. Wait for its
		// deferred cleanup before the CLI exits, but do not hang on stalled
		// filesystem I/O. An unconfirmed cleanup needs operator recovery.
		select {
		case finished := <-done:
			if errors.Is(finished.err, errVerificationCleanup) || errors.Is(finished.err, errVerifierShutdownUnconfirmed) {
				return VerifiedCandidateArchive{}, finished.err
			}
		case <-time.After(3 * time.Second):
			message := "verifier staging cleanup is unconfirmed; inspect private verification directories before retrying"
			if gate.unconfirmedShutdown() {
				message = "verifier shutdown and staging cleanup are unconfirmed; stop using the scoped token and inspect private verification directories before retrying"
			}
			return VerifiedCandidateArchive{}, contracts.WithCause(contracts.CodeUnknown, message, ctx.Err())
		}
		return VerifiedCandidateArchive{}, interruptedCandidateVerification(ctx.Err())
	case finished := <-done:
		if err := ctx.Err(); err != nil {
			if errors.Is(finished.err, errVerificationCleanup) || errors.Is(finished.err, errVerifierShutdownUnconfirmed) {
				return VerifiedCandidateArchive{}, finished.err
			}
			return VerifiedCandidateArchive{}, interruptedCandidateVerification(err)
		}
		return finished.verified, finished.err
	}
}

func waitForVerifierChild(done <-chan struct{}, cause error, limit time.Duration) error {
	select {
	case <-done:
		return nil
	case <-time.After(limit):
		return contracts.WithCause(contracts.CodeUnknown, "verifier child termination and staging cleanup are unconfirmed; stop using the scoped token and inspect private verification directories before retrying", errors.Join(cause, errVerifierShutdownUnconfirmed))
	}
}

func interruptedCandidateVerification(cause error) error {
	code := contracts.CodeCanceled
	if errors.Is(cause, context.DeadlineExceeded) {
		code = contracts.CodeExpired
	}
	return contracts.WithCause(code, "candidate verification interrupted", cause)
}

// Pin and snapshot the verifier before executing it. PATH lookup or a digest
// check followed by executing the mutable original could substitute the
// attestation verifier between review and use.
func snapshotGitHubCLI(path, expectedSHA256 string) (string, func(), error) {
	private, err := privateVerificationDir("factory-gh-verify-")
	if err != nil {
		return "", nil, err
	}
	cleanup := func() { _ = os.RemoveAll(private) }
	snapshot, err := snapshotGitHubCLIIn(context.Background(), private, path, expectedSHA256)
	if err != nil {
		cleanup()
		return "", nil, err
	}
	return snapshot, cleanup, nil
}

func snapshotGitHubCLIIn(ctx context.Context, private, path, expectedSHA256 string) (string, error) {
	invalid := contracts.Reject(contracts.CodeInvalid, "supply an absolute GitHub CLI path and independently reviewed SHA-256")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || !contracts.IsDigest(expectedSHA256) {
		return "", invalid
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", unavailableCandidateInput("reviewed GitHub CLI directory", err)
	}
	defer root.Close()
	snapshot := filepath.Join(private, "gh")
	digest, _, err := snapshotCandidateFile(ctx, root, filepath.Base(path), snapshot, maxGitHubCLI)
	if err != nil {
		return "", unavailableCandidateInput("GitHub CLI staging", err)
	}
	if digest != expectedSHA256 {
		return "", contracts.Reject(contracts.CodeConflict, "GitHub CLI differs from the reviewed executable")
	}
	if err := requireNativeGitHubCLI(snapshot); err != nil {
		return "", err
	}
	if err := os.Chmod(snapshot, 0500); err != nil {
		return "", contracts.WithCause(contracts.CodeUnknown, "GitHub CLI staging permissions could not be set", err)
	}
	return snapshot, nil
}

func requireNativeGitHubCLI(path string) error {
	f, err := os.Open(path)
	if err != nil {
		return unavailableCandidateInput("staged GitHub CLI", err)
	}
	defer f.Close()
	var magic [4]byte
	if _, err := io.ReadFull(f, magic[:]); err != nil {
		return contracts.WithCause(contracts.CodeInvalid, "reviewed GitHub CLI must be a native executable, not a launcher", err)
	}
	if !nativeExecutableMagic(magic) {
		return contracts.Reject(contracts.CodeInvalid, "reviewed GitHub CLI must be a native executable, not a launcher")
	}
	return nil
}

type boundedAttestationOutput struct {
	data     bytes.Buffer
	overflow bool
}

func (o *boundedAttestationOutput) Write(p []byte) (int, error) {
	if len(p) > maxGHAttestation-o.data.Len() {
		o.overflow = true
		return 0, errors.New("attestation output exceeded the supported size")
	}
	return o.data.Write(p)
}

func verifyCandidateArchive(ctx context.Context, build ReleaseBuild, directory string,
	gh func(context.Context, string, []string) ([]byte, error),
) (out VerifiedCandidateArchive, err error) {
	private, err := privateVerificationDir("factory-candidate-verify-")
	if err != nil {
		return out, err
	}
	defer os.RemoveAll(private)
	return verifyCandidateArchiveIn(ctx, build, directory, private, gh)
}

func verifyCandidateArchiveIn(ctx context.Context, build ReleaseBuild, directory, private string,
	gh func(context.Context, string, []string) ([]byte, error),
) (out VerifiedCandidateArchive, err error) {
	repo := build.Repository
	if repo.Validate() != nil || build.State != "artifact_observed" || !revision.MatchString(build.Revision) ||
		build.RunID == 0 || build.Attempt == 0 || build.ArtifactID == 0 ||
		!filepath.IsAbs(directory) || filepath.Clean(directory) != directory {
		return out, contracts.Reject(contracts.CodeInvalid, "supply an observed build and an absolute download directory")
	}
	source, err := os.OpenRoot(directory)
	if err != nil {
		return out, unavailableCandidateInput("download directory", err)
	}
	defer source.Close()
	snapshot := filepath.Join(private, candidateArchive)
	digest, _, err := snapshotCandidateFile(ctx, source, candidateArchive, snapshot, maxCandidateArchive)
	if err != nil {
		return out, unavailableCandidateInput("downloaded archive", err)
	}
	checksum, err := readCandidateFile(source, candidateArchive+".sha256", 512)
	if err != nil {
		return out, unavailableCandidateInput("downloaded checksum", err)
	}
	if string(checksum) != candidateChecksum(digest) {
		return out, contracts.Reject(contracts.CodeConflict, "downloaded checksum does not match the candidate archive")
	}
	sbom, err := readCandidateFile(source, candidateArchive+".spdx.json", maxCandidateSPDX)
	if err != nil {
		return out, unavailableCandidateInput("downloaded inventory", err)
	}
	inventory, err := preciseJSON(sbom)
	document, ok := inventory.(map[string]any)
	if err != nil || !ok || document["spdxVersion"] != "SPDX-2.3" {
		return out, contracts.Reject(contracts.CodeInvalid, "downloaded inventory must be SPDX 2.3 JSON")
	}
	expectedInventory, err := stdjson.Marshal(document)
	if err != nil {
		return out, contracts.Reject(contracts.CodeInvalid, "downloaded inventory could not be normalized")
	}
	repository := repo.Owner + "/" + repo.Name
	expectedRun := fmt.Sprintf("https://github.com/%s/actions/runs/%d/attempts/%d", repository, build.RunID, build.Attempt)
	runLiteral, err := stdjson.Marshal(expectedRun)
	if err != nil {
		return out, contracts.Reject(contracts.CodeInvalid, "workflow attempt could not be encoded for verifier filtering")
	}
	runFilter := fmt.Sprintf("[.[] | select(.verificationResult.signature.certificate.runInvocationURI == %s)]", runLiteral)
	for _, predicate := range []string{provenancePredicate, spdxPredicate} {
		verified, err := gh(ctx, private, []string{"attestation", "verify", snapshot, "--repo", repository,
			"--source-ref", "refs/heads/main",
			"--cert-identity", "https://github.com/" + repository + "/" + candidateWorkflow + "@refs/heads/main",
			"--source-digest", build.Revision, "--signer-digest", build.Revision,
			"--deny-self-hosted-runners", "--predicate-type", predicate, "--format", "json", "--limit", strconv.Itoa(maxAttestationSearch),
			"--jq", runFilter})
		if errors.Is(err, errVerifierShutdownUnconfirmed) {
			return out, contracts.WithCause(contracts.CodeUnknown, "verifier process termination is unconfirmed; do not reuse the scoped token", err)
		}
		if cause := ctx.Err(); cause != nil {
			code := contracts.CodeCanceled
			if errors.Is(cause, context.DeadlineExceeded) {
				code = contracts.CodeExpired
			}
			return out, contracts.WithCause(code, "candidate attestation verification interrupted", cause)
		}
		if err != nil {
			return out, err
		}
		if !matchCandidateAttestation(verified, predicate, repo, build.Revision, expectedRun, digest, expectedInventory) {
			return out, contracts.Reject(contracts.CodeUnknown, "verified "+predicate+" attestation did not confirm the selected attempt and files within the bounded search")
		}
	}
	return VerifiedCandidateArchive{SchemaVersion: contracts.Version, Repository: repo, Revision: build.Revision,
		RunID: build.RunID, Attempt: build.Attempt, ArtifactID: build.ArtifactID, ArchiveSHA256: digest,
		SBOMSHA256: contracts.SHA256(sbom)}, nil
}

func unavailableCandidateInput(name string, err error) error {
	var typed *contracts.Error
	if errors.As(err, &typed) {
		return err
	}
	return contracts.WithCause(contracts.CodeUnknown, name+" is unavailable", err)
}

func candidateChecksum(digest string) string {
	return digest + "  " + candidateArchive + "\n"
}

func openCandidateFile(root *os.Root, name string, limit int64) (*os.File, error) {
	before, err := root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Size() <= 0 || before.Size() > limit {
		return nil, contracts.Reject(contracts.CodeInvalid, "candidate input must be a regular file within its size limit")
	}
	f, err := openCandidateDescriptor(root, name)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !info.Mode().IsRegular() || !os.SameFile(before, info) || info.Size() <= 0 || info.Size() > limit {
		f.Close()
		return nil, contracts.Reject(contracts.CodeInvalid, "candidate input must be a regular file within its size limit")
	}
	return f, nil
}

type contextReader struct {
	ctx context.Context
	io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(p)
}

type contextWriter struct {
	ctx context.Context
	io.Writer
}

func (w contextWriter) Write(p []byte) (int, error) {
	if err := w.ctx.Err(); err != nil {
		return 0, err
	}
	return w.Writer.Write(p)
}

func snapshotCandidateFile(ctx context.Context, source *os.Root, name, destination string, limit int64) (string, int64, error) {
	archive, err := openCandidateFile(source, name, limit)
	if err != nil {
		return "", 0, err
	}
	defer archive.Close()
	snapshot, err := os.OpenFile(destination, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return "", 0, err
	}
	digest := sha256.New()
	size, copyErr := io.Copy(contextWriter{ctx, io.MultiWriter(snapshot, digest)}, io.LimitReader(contextReader{ctx, archive}, limit+1))
	if err := errors.Join(copyErr, snapshot.Close()); err != nil {
		return "", 0, err
	}
	if size <= 0 || size > limit {
		return "", 0, contracts.Reject(contracts.CodeInvalid, "candidate file exceeded its supported size")
	}
	return hex.EncodeToString(digest.Sum(nil)), size, nil
}

func readCandidateFile(source *os.Root, name string, limit int64) ([]byte, error) {
	f, err := openCandidateFile(source, name, limit)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readBoundedCandidate(f, limit)
}

func readBoundedCandidate(input io.Reader, limit int64) ([]byte, error) {
	raw, err := io.ReadAll(io.LimitReader(input, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, contracts.Reject(contracts.CodeInvalid, "candidate input exceeded its supported size")
	}
	return raw, nil
}

type candidateAttestation struct {
	Attestation struct {
		Bundle struct {
			DSSEEnvelope struct {
				Payload string `json:"payload"`
			} `json:"dsseEnvelope"`
		} `json:"bundle"`
	} `json:"attestation"`
	Result struct {
		Signature struct {
			Certificate struct {
				Identity     string `json:"subjectAlternativeName"`
				RepositoryID string `json:"sourceRepositoryIdentifier"`
				Invocation   string `json:"runInvocationURI"`
				SourceDigest string `json:"sourceRepositoryDigest"`
				SignerDigest string `json:"buildSignerDigest"`
			} `json:"certificate"`
		} `json:"signature"`
	} `json:"verificationResult"`
}

func matchCandidateAttestation(raw []byte, predicate string, repo contracts.PublicGitHubRepository, revision, invocation, digest string, inventory []byte) bool {
	var entries []candidateAttestation
	if len(raw) > maxGHAttestation || json.Unmarshal(raw, &entries) != nil {
		return false
	}
	for _, entry := range entries {
		payload, err := base64.StdEncoding.DecodeString(entry.Attestation.Bundle.DSSEEnvelope.Payload)
		if err != nil {
			continue
		}
		var signed struct {
			PredicateType string `json:"predicateType"`
			Subject       []struct {
				Name   string            `json:"name"`
				Digest map[string]string `json:"digest"`
			} `json:"subject"`
			Predicate jsontext.Value `json:"predicate"`
		}
		if json.Unmarshal(payload, &signed) != nil {
			continue
		}
		cert, stmt := entry.Result.Signature.Certificate, signed
		if cert.Identity != "https://github.com/"+repo.Owner+"/"+repo.Name+"/"+candidateWorkflow+"@refs/heads/main" ||
			cert.RepositoryID != strconv.FormatUint(repo.ID, 10) || cert.Invocation != invocation ||
			cert.SourceDigest != revision || cert.SignerDigest != revision || stmt.PredicateType != predicate ||
			len(stmt.Subject) != 1 || stmt.Subject[0].Name != candidateArchive || stmt.Subject[0].Digest["sha256"] != digest {
			continue
		}
		if predicate == provenancePredicate {
			var provenance struct {
				RunDetails struct {
					Metadata struct {
						Invocation string `json:"invocationId"`
					} `json:"metadata"`
				} `json:"runDetails"`
			}
			if json.Unmarshal(stmt.Predicate, &provenance) == nil && provenance.RunDetails.Metadata.Invocation == invocation {
				return true
			}
		} else if signed, err := preciseJSON(stmt.Predicate); err == nil {
			normalized, err := stdjson.Marshal(signed)
			if err == nil && bytes.Equal(normalized, inventory) {
				return true
			}
		}
	}
	return false
}

func verificationCLIEnvironment(staging, token string) ([]string, error) {
	if token == "" {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply GH_TOKEN or GITHUB_TOKEN for isolated GitHub CLI verification")
	}
	env := []string{"PATH=/usr/bin:/bin", "GH_HOST=github.com", "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1",
		"NO_COLOR=1", "CLICOLOR=0", "CLICOLOR_FORCE=0", "FORCE_COLOR=0", "LC_ALL=C", "TMPDIR=" + staging,
		"HOME=" + staging, "GH_CONFIG_DIR=" + filepath.Join(staging, "gh-config"),
		"XDG_CONFIG_HOME=" + filepath.Join(staging, "xdg-config"), "GH_TOKEN=" + token}
	return env, nil
}

func preciseJSON(data []byte) (any, error) {
	if !jsontext.Value(data).IsValid() {
		return nil, errors.New("invalid JSON document")
	}
	decoder := stdjson.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	err := decoder.Decode(&value)
	return value, err
}
