package candidate

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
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
				err = WithReviewedCandidate(ctx, root, e, ref, view, func(context.Context, ReviewedCandidate) error {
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
			if format == "sha256" {
				t.Run("early Git leader exit stops its bundle child", func(t *testing.T) {
					actualGit, err := exec.LookPath("git")
					if err != nil {
						t.Fatal(err)
					}
					probe := t.TempDir()
					pidFile := filepath.Join(probe, "child.pid")
					wrapper := `#!/bin/sh
for arg do
	if [ "$arg" = unbundle ]; then
		/bin/sleep 30 &
		printf '%s\n' "$!" > ` + strconv.Quote(pidFile) + `
		exit 7
	fi
done
exec ` + strconv.Quote(actualGit) + ` "$@"
`
					if err := os.WriteFile(filepath.Join(probe, "git"), []byte(wrapper), 0o700); err != nil {
						t.Fatal(err)
					}
					t.Setenv("PATH", probe+string(os.PathListSeparator)+os.Getenv("PATH"))
					before, after, err := InspectReviewSource(t.Context(), root, enrollment, ref, view)
					if err == nil || before != "" || after != "" {
						t.Fatalf("an interrupted bundle restore returned source: %v", err)
					}
					data, err := os.ReadFile(pidFile)
					if err != nil {
						t.Fatal(err)
					}
					pid := strings.TrimSpace(string(data))
					if id, err := strconv.Atoi(pid); err != nil || id <= 1 {
						t.Fatalf("expected the exact fixture child, got %q", pid)
					}
					assertGitChildStopped(t, pid)
				})
			}
			func() {
				// The builder reads from the sealed draft even when its checkout no longer exists.
				retired := p.Worktree + "-during-repair"
				if err := os.Rename(p.Worktree, retired); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := os.Rename(retired, p.Worktree); err != nil {
						t.Error(err)
					}
				}()
				successor := ref
				successor.Run.RunID = "two"
				successor.StepID, successor.AttemptID = "builder-repair", "two"
				start, err := PrepareDraftRepair(ctx, root, enrollment, successor, ref, view)
				if err != nil {
					t.Fatal(err)
				}
				if start.Candidate != view.CandidateRevision || start.Binding.BaseRevision != enrollment.BaseRevision ||
					start.Binding.ParentRevision != view.CandidateRevision ||
					run(start.Worktree, "rev-parse", "HEAD") != view.CandidateRevision {
					t.Fatalf("wrong prepared repair source: %+v", start)
				}
				if _, err := Prepare(ctx, root, enrollment, successor); err == nil {
					t.Fatal("ordinary preparation accepted the repair checkout")
				}
				if err := VerifyProposalPreimage(ctx, start, file, view.BlobSHA256); err != nil {
					t.Fatal(err)
				}
				repairScope := ProposalScope{SchemaVersion: contracts.Version, Launch: successor, EnrollmentSHA256: start.Binding.EnrollmentSHA256,
					WorkspaceSHA256: start.WorkspaceSHA256, BaseRevision: enrollment.BaseRevision, ParentRevision: view.CandidateRevision,
					BaseTree: start.Tree, File: file, PreimageSHA256: view.BlobSHA256}
				fixed := []byte("Corrected reviewed candidate.\n")
				artifact := ProposalArtifact{Launch: successor, Text: fixed, SHA256: contracts.SHA256(fixed), Source: WorkerProposal}
				wrongScope := repairScope
				wrongScope.ParentRevision = ""
				if _, err := ApplyProposal(ctx, root, enrollment, successor, wrongScope, artifact); err == nil {
					t.Fatal("repair accepted a proposal for the enrolled base as parent")
				}
				repaired, err := ApplyProposal(ctx, root, enrollment, successor, repairScope, artifact)
				if err != nil {
					t.Fatal(err)
				}
				if run(start.Worktree, "rev-list", "--parents", "-n", "1", repaired.CandidateRevision) != repaired.CandidateRevision+" "+view.CandidateRevision {
					t.Fatal("successor does not have the reviewed draft as its sole parent")
				}
				_, successorView := makeView(successor, repaired.CandidateRevision, fixed)
				refuse(enrollment, successor, successorView, contracts.CodeConflict)
				successorView.ParentRevision = view.CandidateRevision
				before, after, err := InspectReviewSource(ctx, root, enrollment, successor, successorView)
				if err != nil || before != string(base) || after != string(fixed) {
					t.Fatalf("repaired source unavailable: %v", err)
				}
				var restoredSource ReviewedCandidate
				err = WithReviewedCandidate(ctx, root, enrollment, successor, successorView, func(_ context.Context, checked ReviewedCandidate) error {
					restoredSource = checked
					return nil
				})
				if err != nil || restoredSource.Before != string(base) || restoredSource.After != string(fixed) {
					t.Fatalf("repaired restore did not return the exact base and successor source: %v", err)
				}
				another := successor
				another.Run.RunID = "three"
				if _, err := PrepareDraftRepair(ctx, root, enrollment, another, successor, successorView); err == nil {
					t.Fatal("successor mistakenly offered a third build")
				}
				missing := view
				missing.Bundle.SHA256 = successorView.Bundle.SHA256
				if _, err := PrepareDraftRepair(ctx, root, enrollment, successor, ref, missing); err == nil {
					t.Fatal("prepared repair accepted a different retained bundle")
				}
			}()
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
			err = WithReviewedCandidate(ctx, root, enrollment, ref, view, func(_ context.Context, checked ReviewedCandidate) error {
				if checked.ObjectFormat != format || run(checked.ObjectDirectory, "rev-parse", "--is-bare-repository") != "true" ||
					run(checked.ObjectDirectory, "rev-parse", view.CandidateRevision+"^{tree}") != view.Tree {
					t.Fatal("consumer did not receive the exact restored bare Git repository")
				}
				if checked.Before != string(base) || checked.After != string(text) {
					t.Fatal("consumer did not receive the exact reviewed source from the restored repository")
				}
				restored = checked.ObjectDirectory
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
				err := WithReviewedCandidate(t.Context(), root, enrollment, ref, view, func(context.Context, ReviewedCandidate) error {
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
