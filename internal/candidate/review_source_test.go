package candidate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestInspectReviewSourceUsesRetainedBundle(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			lab := t.TempDir()
			root := filepath.Join(lab, "candidates")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			root, err := filepath.EvalSymlinks(root)
			if err != nil {
				t.Fatal(err)
			}
			pair, err := fixture.Create(ctx, fixture.Options{Directory: filepath.Join(lab, "fixture"),
				ObjectFormat: format, ProjectMode: "shared", Port: fixture.DefaultPort})
			if err != nil {
				t.Fatal(err)
			}
			var enrollment contracts.Enrollment
			if err := jsoninput.Load(pair.Repositories[0].Enrollment, &enrollment); err != nil {
				t.Fatal(err)
			}
			const file = "README.md"
			base, err := os.ReadFile(filepath.Join(pair.Repositories[0].Repository, file))
			if err != nil {
				t.Fatal(err)
			}
			ref := contracts.LaunchRef{Scope: enrollment.Scope, Run: contracts.RunRef{WorkflowID: "review-source", RunID: "one"},
				StepID: "builder", AttemptID: "one", LaunchID: "one"}
			prepare := func(ref contracts.LaunchRef) Result {
				t.Helper()
				p, err := Prepare(ctx, root, enrollment, ref)
				if err != nil {
					t.Fatal(err)
				}
				return p
			}
			run := func(repo string, args ...string) string {
				t.Helper()
				out, err := gitText(ctx, repo, args...)
				if err != nil {
					t.Fatalf("Git %v: %v", args, err)
				}
				return out
			}
			makeView := func(ref contracts.LaunchRef, revision string, contents []byte) (SnapshotResult, contracts.DeliveryReviewInput) {
				t.Helper()
				snapshot, err := Snapshot(ctx, root, enrollment, ref, revision)
				if err != nil {
					t.Fatal(err)
				}
				relative, err := filepath.Rel(root, filepath.Join(snapshot.Directory, "candidate.bundle"))
				if err != nil {
					t.Fatal(err)
				}
				return snapshot, contracts.DeliveryReviewInput{File: file, BaseRevision: enrollment.BaseRevision, CandidateRevision: revision,
					Tree: snapshot.Manifest.Tree, BlobSHA256: contracts.SHA256(contents),
					Bundle: contracts.Artifact{RelativePath: relative, Size: snapshot.Manifest.BundleBytes, SHA256: snapshot.Manifest.BundleSHA256}}
			}
			refuse := func(e contracts.Enrollment, ref contracts.LaunchRef, view contracts.DeliveryReviewInput, code string) {
				t.Helper()
				before, after, err := InspectReviewSource(ctx, root, e, ref, view)
				assertCode(t, err, code)
				if before != "" || after != "" {
					t.Fatal("failed inspection returned source")
				}
				err = WithReviewedCandidate(ctx, root, e, ref, view, func(context.Context, string, string) error {
					t.Fatal("consumer received an unverified bundle")
					return nil
				})
				assertCode(t, err, code)
			}
			p := prepare(ref)
			scope := ProposalScope{SchemaVersion: contracts.Version, Launch: ref, EnrollmentSHA256: p.Binding.EnrollmentSHA256,
				WorkspaceSHA256: p.WorkspaceSHA256, BaseRevision: enrollment.BaseRevision, BaseTree: p.Tree, File: file,
				PreimageSHA256: contracts.SHA256(base)}
			text := []byte("Reviewed UTF-8 candidate café\n")
			change, err := ApplyProposal(ctx, root, enrollment, ref, scope, ProposalArtifact{
				Launch: ref, Text: text, SHA256: contracts.SHA256(text), Source: WorkerProposal,
			})
			if err != nil {
				t.Fatal(err)
			}
			snapshot, view := makeView(ref, change.CandidateRevision, text)
			for _, reason := range []string{"extra-file", "indirect-parent", "executable", "oversized", "invalid-utf8"} {
				newRef := ref
				newRef.AttemptID = reason
				bad := prepare(newRef)
				path := filepath.Join(bad.Worktree, file)
				mode := os.FileMode(0o644)
				contents := text
				switch reason {
				case "extra-file":
					if err := os.WriteFile(filepath.Join(bad.Worktree, "extra.txt"), text, mode); err != nil {
						t.Fatal(err)
					}
				case "indirect-parent":
					run(bad.Worktree, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid",
						"commit", "--allow-empty", "-m", "Intermediate candidate")
				case "executable":
					mode = 0o755
				case "oversized":
					contents = bytes.Repeat([]byte{'x'}, MaxProposalBytes+1)
				case "invalid-utf8":
					contents = []byte{0xff}
				}
				if err := os.WriteFile(path, contents, mode); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}
				run(bad.Worktree, "add", "--all")
				run(bad.Worktree, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", reason)
				_, wrong := makeView(newRef, run(bad.Worktree, "rev-parse", "HEAD"), contents)
				refuse(enrollment, newRef, wrong, contracts.CodeConflict)
			}
			// None of the source reads may consult the enrolled worktree,
			// candidate checkout, or mutable proposal record.
			if err := os.WriteFile(filepath.Join(p.Worktree, file), []byte("later working copy\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(p.Worktree, p.Worktree+"-retired"); err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(enrollment.RepositoryPath, enrollment.RepositoryPath+"-retired"); err != nil {
				t.Fatal(err)
			}
			if err := os.Remove(filepath.Join(filepath.Dir(p.Worktree), proposalResult)); err != nil {
				t.Fatal(err)
			}
			before, after, err := InspectReviewSource(ctx, root, enrollment, ref, view)
			if err != nil || before != string(base) || after != string(text) {
				t.Fatalf("exact reviewed source unavailable: %v", err)
			}
			var restored string
			done := errors.New("consumer finished")
			err = WithReviewedCandidate(ctx, root, enrollment, ref, view, func(_ context.Context, dir, objectFormat string) error {
				if objectFormat != format || run(dir, "rev-parse", "--is-bare-repository") != "true" ||
					run(dir, "rev-parse", view.CandidateRevision+"^{tree}") != view.Tree {
					t.Fatal("consumer did not receive the exact restored bare Git repository")
				}
				restored = dir
				return done
			})
			if !errors.Is(err, done) || restored == "" {
				t.Fatalf("verified candidate consumer did not run: %v", err)
			}
			if _, err := os.Stat(restored); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("verification left the temporary object directory behind: %v", err)
			}
			t.Run("installed publication ignores shell Git lookup", func(t *testing.T) {
				t.Setenv("PATH", t.TempDir())
				called := false
				err := WithReviewedCandidate(t.Context(), root, enrollment, ref, view, func(context.Context, string, string) error {
					called = true
					return nil
				})
				if err != nil || !called {
					t.Fatalf("installed Git could not restore the bundle independently of PATH: %v", err)
				}
			})
			for _, alter := range []func(*contracts.DeliveryReviewInput){
				func(input *contracts.DeliveryReviewInput) { input.Tree = input.BaseRevision },
				func(input *contracts.DeliveryReviewInput) { input.BlobSHA256 = contracts.SHA256(base) },
				func(input *contracts.DeliveryReviewInput) { input.Bundle.Size++ },
				func(input *contracts.DeliveryReviewInput) { input.Bundle.SHA256 = contracts.SHA256(text) },
				func(input *contracts.DeliveryReviewInput) { input.Bundle.RelativePath = "candidate.bundle" },
			} {
				wrong := view
				alter(&wrong)
				refuse(enrollment, ref, wrong, contracts.CodeConflict)
			}
			other := enrollment
			other.EpochID = "different-epoch"
			refuse(other, ref, view, contracts.CodeConflict)
			manifestFile := filepath.Join(snapshot.Directory, "manifest.json")
			recorded, err := os.ReadFile(manifestFile)
			if err != nil {
				t.Fatal(err)
			}
			edited := bytes.Replace(recorded, []byte(change.Tree), []byte(enrollment.BaseRevision), 1)
			if bytes.Equal(recorded, edited) {
				t.Fatal("could not alter stored snapshot receipt")
			}
			if err := os.WriteFile(manifestFile, edited, 0o600); err != nil {
				t.Fatal(err)
			}
			refuse(enrollment, ref, view, contracts.CodeConflict)
			if err := os.WriteFile(manifestFile, recorded, 0o600); err != nil {
				t.Fatal(err)
			}
			bundle := filepath.Join(snapshot.Directory, "candidate.bundle")
			if err := os.Rename(bundle, bundle+".saved"); err != nil {
				t.Fatal(err)
			}
			refuse(enrollment, ref, view, contracts.CodeUnknown)
			if err := os.Rename(bundle+".saved", bundle); err != nil {
				t.Fatal(err)
			}
			if err := os.Truncate(bundle, snapshot.Manifest.BundleBytes/2); err != nil {
				t.Fatal(err)
			}
			refuse(enrollment, ref, view, contracts.CodeConflict)
		})
	}
}
