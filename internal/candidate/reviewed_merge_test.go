package candidate

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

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
