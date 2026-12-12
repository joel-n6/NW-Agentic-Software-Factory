package candidate

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewedMergeGitCancellationStopsChild(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", `/bin/sleep 30 & printf '%s\n' "$!"; wait`)
	cancelGitProcessGroup(cmd)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cancel()
		if cmd.ProcessState == nil {
			_ = cmd.Wait()
		}
	})
	line, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	pid := strings.TrimSpace(line)
	if child, err := strconv.Atoi(pid); err != nil || child <= 1 {
		t.Fatalf("expected the fixture's child PID, got %q", pid)
	}
	cancel()
	if err := cmd.Wait(); err == nil {
		t.Fatal("canceled Git fixture process exited successfully")
	}
	assertGitChildStopped(t, pid)
}

func assertGitChildStopped(t *testing.T, pid string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		state, err := exec.Command("/bin/ps", "-o", "state=", "-p", pid).Output()
		var gone *exec.ExitError
		if (errors.As(err, &gone) && gone.ExitCode() == 1) || strings.HasPrefix(strings.TrimSpace(string(state)), "Z") {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("Git fixture child remained live after group cancellation")
}

func TestReviewedBundleCopyHonorsCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	data := "A bounded source fixture"
	source := &cancelingBundleReader{source: strings.NewReader(data), cancel: cancel}
	dir := t.TempDir()
	file, err := copyReviewedBundle(ctx, dir, source, int64(len(data)), contracts.SHA256([]byte(data)))
	if file != nil {
		file.Close()
	}
	if !errors.Is(err, context.Canceled) || source.reads != 1 || file != nil {
		t.Fatalf("expected to stop after the first copied chunk, got %d reads and %v", source.reads, err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil || len(entries) != 0 {
		t.Fatalf("canceled staging left a visible copy: %v, %v", entries, err)
	}
}

type cancelingBundleReader struct {
	source io.Reader
	cancel context.CancelFunc
	reads  int
}

func (r *cancelingBundleReader) Read(p []byte) (int, error) {
	r.reads++
	n, err := r.source.Read(p[:min(len(p), 4)])
	r.cancel()
	return n, err
}

func TestVerifyReviewedMergeUsesTrustedGit(t *testing.T) {
	input, _, _ := reviewedMergeFixture(t, "sha256")
	t.Setenv("PATH", t.TempDir())
	proof, err := VerifyReviewedMerge(t.Context(), input)
	if err != nil || proof.Merge != input.Merge {
		t.Fatalf("reviewed merge depended on Git from PATH: %+v, %v", proof, err)
	}
}

func TestVerifyReviewedMergeReportsContextInterruption(t *testing.T) {
	input, _, _ := reviewedMergeFixture(t, "sha256")
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	expired, stop := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer stop()
	for _, tc := range []struct {
		name  string
		ctx   context.Context
		code  string
		cause error
	}{
		{"canceled", ctx, contracts.CodeCanceled, context.Canceled},
		{"deadline", expired, contracts.CodeExpired, context.DeadlineExceeded},
	} {
		t.Run(tc.name, func(t *testing.T) {
			proof, err := VerifyReviewedMerge(tc.ctx, input)
			assertCode(t, err, tc.code)
			if proof != (ReviewedMergeProof{}) || !errors.Is(err, tc.cause) {
				t.Fatalf("interrupted verifier returned %+v, %v", proof, err)
			}
		})
	}
}

func TestReviewedMergeSourceChecksCommitMetadata(t *testing.T) {
	input, tree, _ := reviewedMergeFixture(t, "sha256")
	for _, tc := range []struct {
		revision string
		limit    int64
		message  string
	}{
		{input.Merge, 1, "merge commit exceeds its size limit or has invalid size metadata"},
		{tree, maxRepositoryBytes, "merge must identify the exact commit object"},
	} {
		err := verifyCommitSize(t.Context(), input.Repository, tc.revision, tc.limit)
		var rejection *contracts.Error
		if !errors.As(err, &rejection) || rejection.Code != contracts.CodeInvalid || rejection.Message != tc.message {
			t.Fatalf("expected commit metadata rejection %q, got %v", tc.message, err)
		}
	}
}

func TestVerifyReviewedMergeChecksDigestBeforeRestoringBundle(t *testing.T) {
	input, _, _ := reviewedMergeFixture(t, "sha256")
	data := []byte("This is not a Git bundle.\n")
	if err := os.WriteFile(input.Bundle, data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := VerifyReviewedMerge(t.Context(), input)
	var rejection *contracts.Error
	if !errors.As(err, &rejection) || rejection.Code != contracts.CodeConflict ||
		rejection.Message != "Git bundle differs from its reviewed SHA-256" {
		t.Fatalf("expected a bundle digest rejection before parsing, got %v", err)
	}

	input.BundleSHA256 = contracts.SHA256(data)
	_, err = VerifyReviewedMerge(t.Context(), input)
	if !errors.As(err, &rejection) || rejection.Code != contracts.CodeConflict ||
		rejection.Message != "bundle failed restoration for the expected single commit" {
		t.Fatalf("expected the digest-matched non-bundle to fail restoration, got %v", err)
	}
}

func TestVerifyReviewedMerge(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			input, tree, baseTree := reviewedMergeFixture(t, format)
			got, err := VerifyReviewedMerge(t.Context(), input)
			want := ReviewedMergeProof{SchemaVersion: contracts.Version, Base: input.Base, Candidate: input.Candidate,
				Merge: input.Merge, Tree: tree, BundleSHA256: input.BundleSHA256, ObjectFormat: format}
			if err != nil || got != want {
				t.Fatalf("verify approved merge: got %+v, %v", got, err)
			}
			t.Run("long commit message", func(t *testing.T) {
				var revision bytes.Buffer
				message := strings.Repeat("A detailed reviewed merge message.\n", reviewedMergeHeaderLimit/16)
				err := runGit(t.Context(), input.Repository, strings.NewReader(message), &revision,
					"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
					"commit-tree", tree, "-p", input.Base, "-p", input.Candidate)
				if err != nil {
					t.Fatal(err)
				}
				extended := input
				extended.Merge = strings.TrimSpace(revision.String())
				proof, err := VerifyReviewedMerge(t.Context(), extended)
				if err != nil || proof.Merge != extended.Merge || proof.Tree != tree {
					t.Fatalf("verify reviewed merge with long message: %+v, %v", proof, err)
				}
			})

			git := func(args ...string) string {
				t.Helper()
				got, err := gitText(t.Context(), input.Repository, args...)
				if err != nil {
					t.Fatalf("Git %v: %v", args, err)
				}
				return got
			}
			head, refs := git("rev-parse", "HEAD"), git("show-ref", "--head")
			bundle, err := os.ReadFile(input.Bundle)
			if err != nil {
				t.Fatal(err)
			}
			commit := func(tree string, parents ...string) string {
				args := []string{"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit-tree", tree}
				for _, parent := range parents {
					args = append(args, "-p", parent)
				}
				return git(append(args, "-m", "Negative proof fixture")...)
			}
			driftedBase := commit(baseTree, input.Base)
			otherHead := commit(tree, input.Base)
			t.Run("explicit squash preserves the reviewed tree and base", func(t *testing.T) {
				squash := input
				squash.Strategy, squash.Merge = "squash", otherHead
				got, err := VerifyReviewedMerge(t.Context(), squash)
				if err != nil || got.Tree != tree || got.Base != input.Base || got.Candidate != input.Candidate ||
					got.Merge != otherHead || got.Strategy != "squash" {
					t.Fatalf("could not verify squash against the reviewed bundle: %+v %v", got, err)
				}
				for _, changed := range []string{input.Merge, commit(baseTree, input.Base), commit(tree, driftedBase)} {
					squash.Merge = changed
					_, err := VerifyReviewedMerge(t.Context(), squash)
					assertCode(t, err, contracts.CodeConflict)
				}
			})

			t.Run("source tree is checked against reviewed tree identity", func(t *testing.T) {
				var blob, branchTree bytes.Buffer
				if err := runGit(t.Context(), input.Repository, strings.NewReader("score.go"), &blob,
					"hash-object", "-w", "--stdin"); err != nil {
					t.Fatal(err)
				}
				entry := "120000 blob " + strings.TrimSpace(blob.String()) + "\tother-link\n"
				if err := runGit(t.Context(), input.Repository, strings.NewReader(entry), &branchTree, "mktree"); err != nil {
					t.Fatal(err)
				}
				mismatch := input
				mismatch.Merge = commit(strings.TrimSpace(branchTree.String()), input.Base, input.Candidate)
				_, err := VerifyReviewedMerge(t.Context(), mismatch)
				var rejection *contracts.Error
				if !errors.As(err, &rejection) || rejection.Code != contracts.CodeConflict ||
					rejection.Message != "merge tree differs from the reviewed bundle tree" {
					t.Fatalf("expected an exact tree identity rejection, got %v", err)
				}
			})
			for _, tc := range []struct {
				name, merge string
			}{
				{"changed base with the same final tree", commit(tree, driftedBase, input.Candidate)},
				{"changed candidate with the same final tree", commit(tree, input.Base, otherHead)},
				{"changed tree with the same parents", commit(baseTree, input.Base, input.Candidate)},
				{"reversed parents", commit(tree, input.Candidate, input.Base)},
				{"squash with the same final tree", otherHead},
				{"octopus with the same reviewed parents and tree", commit(tree, input.Base, input.Candidate, otherHead)},
			} {
				t.Run(tc.name, func(t *testing.T) {
					mismatch := input
					mismatch.Merge = tc.merge
					_, err := VerifyReviewedMerge(t.Context(), mismatch)
					assertCode(t, err, contracts.CodeConflict)
				})
			}
			t.Run("grafts cannot hide actual base drift", func(t *testing.T) {
				mismatch := input
				mismatch.Merge = commit(tree, driftedBase, input.Candidate)
				graft := filepath.Join(input.Repository, ".git", "info", "grafts")
				if err := os.MkdirAll(filepath.Dir(graft), 0o700); err != nil {
					t.Fatal(err)
				}
				data := strings.Join([]string{mismatch.Merge, input.Base, input.Candidate}, " ") + "\n"
				if err := os.WriteFile(graft, []byte(data), 0o600); err != nil {
					t.Fatal(err)
				}
				_, err := VerifyReviewedMerge(t.Context(), mismatch)
				assertCode(t, err, contracts.CodeConflict)
			})
			wrongDigest := input
			wrongDigest.BundleSHA256 = strings.Repeat("a", 64)
			_, err = VerifyReviewedMerge(t.Context(), wrongDigest)
			assertCode(t, err, contracts.CodeConflict)

			if git("rev-parse", "HEAD") != head || git("show-ref", "--head") != refs || git("status", "--porcelain") != "" {
				t.Fatal("merge verification modified the source checkout or refs")
			}
			after, err := os.ReadFile(input.Bundle)
			if err != nil || !bytes.Equal(bundle, after) {
				t.Fatalf("merge verification modified the reviewed bundle: %v", err)
			}
		})
	}
}

func reviewedMergeFixture(t *testing.T, format string) (ReviewedMerge, string, string) {
	t.Helper()
	work := t.TempDir()
	repo, evidence := filepath.Join(work, "source"), filepath.Join(work, "evidence")
	for _, dir := range []string{repo, evidence} {
		if err := os.Mkdir(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	git := func(args ...string) string {
		t.Helper()
		got, err := gitText(t.Context(), repo, args...)
		if err != nil {
			t.Fatalf("Git %v: %v", args, err)
		}
		return got
	}
	write := func(content string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(repo, "score.go"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		git("add", "score.go")
	}
	commit := func(value string) {
		t.Helper()
		git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", value)
	}
	git("init", "--quiet", "--template=", "--initial-branch=main", "--object-format="+format)
	write("package score\n\nfunc Clamp(n int) int { return n }\n")
	commit("Fixture base")
	base, baseTree := git("rev-parse", "HEAD"), git("rev-parse", "HEAD^{tree}")
	git("switch", "--quiet", "--create", "reviewed-candidate")
	write("package score\n\nfunc Clamp(n int) int { return max(0, min(100, n)) }\n")
	commit("Verified clamp")
	head, tree := git("rev-parse", "HEAD"), git("rev-parse", "HEAD^{tree}")
	bundle := filepath.Join(evidence, "handoff.bundle")
	git("bundle", "create", "--version=3", bundle, "HEAD")
	if err := os.Chmod(bundle, 0o600); err != nil {
		t.Fatal(err)
	}
	bundleBytes, err := os.ReadFile(bundle)
	if err != nil {
		t.Fatal(err)
	}
	git("switch", "--quiet", "main")
	git("-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
		"merge", "--quiet", "--no-ff", "-m", "Merge the independently reviewed candidate", head)
	return ReviewedMerge{Repository: repo, Bundle: bundle, BundleSHA256: contracts.SHA256(bundleBytes),
		Base: base, Candidate: head, Merge: git("rev-parse", "HEAD")}, tree, baseTree
}
