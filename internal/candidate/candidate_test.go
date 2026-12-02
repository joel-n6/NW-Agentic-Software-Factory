package candidate

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestIndependentCandidateWorktrees(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, "attempts")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			ctx := t.Context()
			pair, err := fixture.Create(ctx, fixture.Options{
				Directory: filepath.Join(base, "fixtures"), ObjectFormat: format, ProjectMode: "shared", Port: fixture.DefaultPort,
			})
			if err != nil {
				t.Fatal(err)
			}
			var enrolled [2]contracts.Enrollment
			var ref [2]contracts.LaunchRef
			var prepared [2]Result
			var sourceHead [2]string
			for i, target := range pair.Repositories {
				if err := jsoninput.Load(target.Enrollment, &enrolled[i]); err != nil {
					t.Fatal(err)
				}
				if i == 0 {
					if err := os.WriteFile(filepath.Join(target.Repository, "new-source.txt"), []byte("Source advances after enrollment\n"), 0600); err != nil {
						t.Fatal(err)
					}
					if _, err := gitText(ctx, target.Repository, "add", "new-source.txt"); err != nil {
						t.Fatal(err)
					}
					if _, err := gitText(ctx, target.Repository, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Advance source after enrollment"); err != nil {
						t.Fatal(err)
					}
				}
				sourceHead[i], err = gitText(ctx, target.Repository, "rev-parse", "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				ref[i] = contracts.LaunchRef{Scope: enrolled[i].Scope, Run: contracts.RunRef{WorkflowID: "colliding", RunID: "run-1"},
					StepID: "builder", AttemptID: "one", LaunchID: "same-local-id"}
				prepared[i], err = Prepare(ctx, root, enrolled[i], ref[i])
				if err != nil {
					t.Fatal(err)
				}
				if prepared[i].Candidate != enrolled[i].BaseRevision || prepared[i].Binding.ObjectFormat != format {
					t.Fatalf("wrong enrolled base: %+v", prepared[i])
				}
				if i == 0 {
					if _, err := gitText(ctx, prepared[i].Worktree, "cat-file", "-e", sourceHead[i]); err == nil {
						t.Fatal("Candidate received a source commit beyond the enrolled base")
					}
				}
			}
			if prepared[0].Worktree == prepared[1].Worktree || prepared[0].Binding == prepared[1].Binding {
				t.Fatal("local launch ID collision mixed worktrees")
			}
			request := contracts.LaunchRequest{Kind: contracts.KindCandidateEdit, Ref: ref[0], Candidate: &contracts.CandidateBinding{
				EnrollmentSHA256: prepared[0].Binding.EnrollmentSHA256, BaseRevision: enrolled[0].BaseRevision,
				WorkspaceSHA256: prepared[0].WorkspaceSHA256,
			}}
			if input, err := WorkerInput(ctx, root, enrolled[0], request); err != nil || input != contracts.CandidateFixtureBase {
				t.Fatalf("cannot stage the exact prepared fixture input: %q %v", input, err)
			}
			_, err = WorkerInput(ctx, root, enrolled[1], request)
			assertCode(t, err, contracts.CodeConflict)
			path := filepath.Join(prepared[0].Worktree, "candidate.txt")
			if err := os.WriteFile(path, []byte("Operator-authorized candidate change\n"), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Inspect(ctx, root, enrolled[0], ref[0]); err == nil {
				t.Fatal("dirty candidate produced a committed identity")
			}
			_, err = WorkerInput(ctx, root, enrolled[0], request)
			assertCode(t, err, contracts.CodeConflict)
			replay, err := prepareAt(ctx, root, enrolled[0], ref[0], enrolled[0].ExpiresAt.Add(time.Second))
			if err != nil || replay != prepared[0] {
				t.Fatalf("late repeat did not recover the original preparation: %+v %v", replay, err)
			}
			if got, err := os.ReadFile(path); err != nil || string(got) != "Operator-authorized candidate change\n" {
				t.Fatalf("repeat preparation overwrote local work: %q %v", got, err)
			}
			otherEnrollment := enrolled[0]
			otherEnrollment.EpochID = "other-epoch"
			_, err = Prepare(ctx, root, otherEnrollment, ref[0])
			assertCode(t, err, contracts.CodeConflict)
			incomplete := ref[0]
			incomplete.AttemptID = "incomplete"
			_, key, err := bind(enrolled[0], incomplete)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Mkdir(filepath.Join(root, key), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err = Prepare(ctx, root, enrolled[0], incomplete)
			assertCode(t, err, contracts.CodeUnknown)
			_, err = Inspect(ctx, root, enrolled[0], incomplete)
			assertCode(t, err, contracts.CodeUnknown)
			for _, args := range [][]string{{"add", "candidate.txt"}, {"-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Synthetic candidate"}} {
				if _, err := gitText(ctx, prepared[0].Worktree, args...); err != nil {
					t.Fatal(err)
				}
			}
			result, err := Inspect(ctx, root, enrolled[0], ref[0])
			if err != nil || result.Candidate == prepared[0].Candidate || result.Tree == prepared[0].Tree || result.Binding != prepared[0].Binding {
				t.Fatalf("committed candidate did not bind the original attempt: %+v %v", result, err)
			}
			actual, err := gitText(ctx, result.Worktree, "rev-parse", "HEAD^{tree}")
			if err != nil || actual != result.Tree {
				t.Fatalf("candidate tree could not be independently checked: %s %v", actual, err)
			}
			peer, err := Inspect(ctx, root, enrolled[1], ref[1])
			if err != nil || peer != prepared[1] {
				t.Fatalf("peer checkout changed: %+v %v", peer, err)
			}
			for i, target := range pair.Repositories {
				head, err := gitText(ctx, target.Repository, "rev-parse", "HEAD")
				if err != nil || head != sourceHead[i] {
					t.Fatalf("source revision changed: %q %v", head, err)
				}
				dirty, err := gitText(ctx, target.Repository, "status", "--porcelain")
				if err != nil || dirty != "" {
					t.Fatalf("source files changed: %q %v", dirty, err)
				}
			}
			if _, err := os.Stat(filepath.Join(peer.Worktree, "candidate.txt")); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("peer received the other candidate change: %v", err)
			}
			if _, err := Inspect(ctx, root, enrolled[1], ref[0]); err == nil {
				t.Fatal("foreign enrollment retrieved the first candidate")
			}
			source := pair.Repositories[0].Repository
			if err := os.Rename(source, source+"-retired"); err != nil {
				t.Fatal(err)
			}
			if replay, err := Prepare(ctx, root, enrolled[0], ref[0]); err != nil || replay != prepared[0] {
				t.Fatalf("existing preparation depended on the retired source: %+v %v", replay, err)
			}
			t.Logf("%s candidate %s, tree %s, both source/peer worktrees unchanged", format, result.Candidate, result.Tree)
		})
	}
}

func assertCode(t *testing.T, err error, code string) {
	t.Helper()
	var coded *contracts.Error
	if !errors.As(err, &coded) || coded.Code != code {
		t.Fatalf("expected %s, got %v", code, err)
	}
}
