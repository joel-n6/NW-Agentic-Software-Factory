package candidate

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/fixture"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func TestScopedProposalProducesOneRealCommit(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			ctx := t.Context()
			lab := t.TempDir()
			root := filepath.Join(lab, "attempts")
			if err := os.Mkdir(root, 0o700); err != nil {
				t.Fatal(err)
			}
			pair, err := fixture.Create(ctx, fixture.Options{Directory: filepath.Join(lab, "pair"), ObjectFormat: format, ProjectMode: "shared", Port: fixture.DefaultPort})
			if err != nil {
				t.Fatal(err)
			}
			base := []byte("def clamp_percent(value):\n    return value\n")
			var enrolled [2]contracts.Enrollment
			var refs [2]contracts.LaunchRef
			var prepared [2]Result
			const file = "percent.py"
			for i, target := range pair.Repositories {
				if err := jsoninput.Load(target.Enrollment, &enrolled[i]); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(target.Repository, file), base, 0o600); err != nil {
					t.Fatal(err)
				}
				if _, err := gitText(ctx, target.Repository, "add", "--", file); err != nil {
					t.Fatal(err)
				}
				if _, err := gitText(ctx, target.Repository, "-c", "user.name=Fixture", "-c", "user.email=fixture@example.invalid", "commit", "-m", "Seed percentage helper"); err != nil {
					t.Fatal(err)
				}
				enrolled[i].BaseRevision, err = gitText(ctx, target.Repository, "rev-parse", "HEAD")
				if err != nil {
					t.Fatal(err)
				}
				refs[i] = contracts.LaunchRef{Scope: enrolled[i].Scope, Run: contracts.RunRef{WorkflowID: "proposal-test", RunID: "same-run"},
					StepID: "builder", AttemptID: "same-attempt", LaunchID: "same-launch"}
				prepared[i], err = Prepare(ctx, root, enrolled[i], refs[i])
				if err != nil {
					t.Fatal(err)
				}
			}
			original := prepared[0]
			scope := ProposalScope{SchemaVersion: contracts.Version, Launch: refs[0], EnrollmentSHA256: original.Binding.EnrollmentSHA256,
				WorkspaceSHA256: original.WorkspaceSHA256, BaseRevision: original.Candidate, BaseTree: original.Tree,
				File: file, PreimageSHA256: contracts.SHA256(base)}
			text := []byte("def clamp_percent(value):\n    if value < 0:\n        return 0\n    return min(value, 100)\n")
			output := ProposalArtifact{Launch: refs[0], Source: WorkerProposal, SHA256: contracts.SHA256(text), Text: text}
			for _, change := range []func(*ProposalScope){
				func(a *ProposalScope) { a.File = "../percent.py" },
				func(a *ProposalScope) { a.File = "new.py" },
				func(a *ProposalScope) { a.PreimageSHA256 = contracts.SHA256([]byte("wrong preimage")) },
				func(a *ProposalScope) { a.BaseTree = prepared[0].Candidate },
				func(a *ProposalScope) { a.WorkspaceSHA256 = prepared[1].WorkspaceSHA256 },
			} {
				wrong := scope
				change(&wrong)
				if _, err := ApplyProposal(ctx, root, enrolled[0], refs[0], wrong, output); err == nil {
					t.Fatalf("invalid approved scope admitted: %+v", wrong)
				}
			}
			tooLarge := output
			tooLarge.Text = []byte(strings.Repeat("x", MaxProposalBytes+1))
			tooLarge.SHA256 = contracts.SHA256(tooLarge.Text)
			_, err = ApplyProposal(ctx, root, enrolled[0], refs[0], scope, tooLarge)
			assertCode(t, err, contracts.CodeInvalid)
			foreign := output
			foreign.Launch = refs[1]
			_, err = ApplyProposal(ctx, root, enrolled[0], refs[0], scope, foreign)
			assertCode(t, err, contracts.CodeConflict)
			stalePath := filepath.Join(original.Worktree, file)
			staleText := []byte("# planned local edit\n")
			if err := os.WriteFile(stalePath, staleText, 0o600); err != nil {
				t.Fatal(err)
			}
			_, err = ApplyProposal(ctx, root, enrolled[0], refs[0], scope, output)
			assertCode(t, err, contracts.CodeConflict)
			if actual, err := os.ReadFile(stalePath); err != nil || string(actual) != string(staleText) {
				t.Fatalf("refusal overwrote the local edit: %q %v", actual, err)
			}
			if err := os.WriteFile(stalePath, base, 0o600); err != nil {
				t.Fatal(err)
			}
			result, err := ApplyProposal(ctx, root, enrolled[0], refs[0], scope, output)
			if err != nil || result.CandidateRevision == original.Candidate || result.Tree == original.Tree || result.OutputSHA256 != output.SHA256 || result.Scope != scope {
				t.Fatalf("valid proposal did not produce its exact candidate: %+v %v", result, err)
			}
			if restored, err := gitOutput(ctx, original.Worktree, MaxProposalBytes, "show", "HEAD:"+file); err != nil || string(restored) != string(text) {
				t.Fatalf("committed bytes differ: %q %v", restored, err)
			}
			if change, err := gitText(ctx, original.Worktree, "diff-tree", "--no-commit-id", "--name-status", "-r", original.Candidate, result.CandidateRevision); err != nil || change != "M\t"+file {
				t.Fatalf("proposal changed more than the single file: %q %v", change, err)
			}
			if readback, err := ReadAppliedProposal(ctx, root, enrolled[0], refs[0]); err != nil || readback != result {
				t.Fatalf("committed proposal did not read back: %+v %v", readback, err)
			}
			if _, err := ReadSnapshot(ctx, root, enrolled[0], refs[0], result.CandidateRevision); err == nil {
				t.Fatal("a readback unexpectedly created a snapshot")
			}
			snapshot, err := Snapshot(ctx, root, enrolled[0], refs[0], result.CandidateRevision)
			if err != nil {
				t.Fatal(err)
			}
			if restored, err := ReadSnapshot(ctx, root, enrolled[0], refs[0], result.CandidateRevision); err != nil || restored != snapshot {
				t.Fatalf("published snapshot did not read back: %+v %v", restored, err)
			}
			t.Run("retained proposal ignores mutable checkout", func(t *testing.T) {
				if _, err := gitText(ctx, original.Worktree, "checkout", "--detach", original.Candidate); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(stalePath, staleText, 0o600); err != nil {
					t.Fatal(err)
				}
				defer func() {
					if err := os.WriteFile(stalePath, base, 0o600); err != nil {
						t.Fatal(err)
					}
					if _, err := gitText(ctx, original.Worktree, "checkout", "--detach", result.CandidateRevision); err != nil {
						t.Fatal(err)
					}
				}()
				if _, err := ReadAppliedProposal(ctx, root, enrolled[0], refs[0]); err == nil {
					t.Fatal("live proposal reader accepted a dirty, moved checkout")
				}
				if historical, err := ReadRetainedProposal(ctx, root, enrolled[0], refs[0]); err != nil || historical != result {
					t.Fatalf("historic proposal differs from the exact retained candidate: %+v %v", historical, err)
				}
				got, err := os.ReadFile(stalePath)
				if err != nil || string(got) != string(staleText) {
					t.Fatalf("historical reading changed worktree content: %v", err)
				}
			})
			// Simulate a crash after the exact commit reached HEAD, but before
			// the output receipt could be published.
			if err := os.Remove(filepath.Join(filepath.Dir(original.Worktree), proposalResult)); err != nil {
				t.Fatal(err)
			}
			if recovered, err := ApplyProposal(ctx, root, enrolled[0], refs[0], scope, output); err != nil || recovered != result {
				t.Fatalf("retry could not reconcile the original commit: %+v %v", recovered, err)
			}
			changed := output
			changed.Text = []byte("def clamp_percent(value):\n    return max(0, min(value, 100))\n")
			changed.SHA256 = contracts.SHA256(changed.Text)
			_, err = ApplyProposal(ctx, root, enrolled[0], refs[0], scope, changed)
			assertCode(t, err, contracts.CodeConflict)
			if peer, err := Inspect(ctx, root, enrolled[1], refs[1]); err != nil || peer != prepared[1] {
				t.Fatalf("peer launch changed: %+v %v", peer, err)
			}
			for i, target := range pair.Repositories {
				if status, err := gitText(ctx, target.Repository, "status", "--porcelain"); err != nil || status != "" {
					t.Fatalf("source repository %d changed: %q %v", i, status, err)
				}
			}
		})
	}
}
