package control

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestOriginalPublicationRestart(t *testing.T) {
	for _, name := range []string{"both replies lost", "retry after reader cleanup failure", "quota after push", "quota after draft", "between writes", "revoked after branch", "prior trial", "interrupted claim", "wrong run", "expired", "missing confirmation", "push disabled", "draft disabled", "uncertain cleanup", "changed claim", "changed branch receipt", "unavailable installation", "missing probe", "pause during probe", "expired during probe"} {
		t.Run(name, func(t *testing.T) {
			prior, e, p, _, now := advanceFixture(t)
			home, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			if err = os.Chmod(home, 0700); err != nil {
				t.Fatal(err)
			}
			j := trialJournal{dir: filepath.Join(home, "trial-23-66"), scope: prior.scope, output: io.Discard}
			d := p.Draft
			first, err := github.FirstBranchIntent(d.Intent, d.marker())
			if err != nil {
				t.Fatal(err)
			}
			if name == "prior trial" || name == "interrupted claim" {
				consumed, err := startTrialJournal(j.dir, j.scope, io.Discard)
				if err != nil {
					t.Fatal(err)
				}
				if name == "prior trial" {
					if err := consumed.record("admitted", p.Admission); err != nil {
						t.Fatal(err)
					}
					if err := consumed.reserveWrite(first); err != nil {
						t.Fatal(err)
					}
				}
			}
			hold := errors.New("hold")
			clock := func() time.Time { return now }
			interrupt := name == "between writes"
			pushes, opens, branchReads, draftReads := 0, 0, 0, 0
			send := func(i github.TrialWriteIntent) func(context.Context, func(github.TrialWriteIntent) error, func(context.Context) error) (github.AppScopeObservation, error) {
				return func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
					if i.Operation == "draft" && interrupt {
						interrupt = false
						return github.AppScopeObservation{}, hold
					}
					if err := reserve(i); err != nil {
						return github.AppScopeObservation{}, err
					}
					if err := guard(ctx); err != nil {
						return github.AppScopeObservation{}, err
					}
					target := p.advanceTarget(p.Pull.Head, e)
					target.DraftNumber, target.DraftID = 0, 0
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: d.Publisher, State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					if i.Operation == "branch" {
						pushes++
						app.Effect, app.Permission = "push", "contents:write"
						if name == "uncertain cleanup" {
							app.RevocationStatus = "unknown"
						}
					} else {
						if pushes != 1 || branchReads < 1 {
							t.Fatal("draft before verified branch")
						}
						opens++
						app.Effect, app.Permission = "draft", "pull_requests:write"
					}
					if name == "both replies lost" {
						return app, hold
					}
					return app, nil
				}
			}
			cleanupFailure := errors.New("reader cleanup failed")
			probes := 0
			b := firstBranchOperations{now: clock, push: send(first), preflight: func(context.Context) error {
				probes++
				if _, err := os.Lstat(j.dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("preflight ran after the journal was claimed")
				}
				switch name {
				case "retry after reader cleanup failure":
					if probes == 1 {
						return cleanupFailure
					}
				case "unavailable installation":
					return hold
				case "expired during probe":
					now = e.ExpiresAt
				}
				return nil
			}, guard: func(context.Context) error {
				if name == "push disabled" {
					return hold
				}
				return nil
			}, confirm: func(context.Context) error {
				branchReads++
				if opens != 0 {
					t.Fatal("reran branch inventory after draft")
				}
				if name == "quota after push" && branchReads == 1 {
					return hold
				}
				if name == "changed claim" {
					return os.WriteFile(j.path("original"), []byte("{}"), 0600)
				}
				return nil
			}}
			o := draftOperations{now: clock, open: send(d.Intent), guard: func(context.Context) error {
				if name == "draft disabled" || name == "pause during probe" && probes != 0 || name == "revoked after branch" && branchReads > 0 {
					return hold
				}
				return nil
			}, find: func(at time.Time) (contracts.ReviewPullIdentity, error) {
				if !at.Equal(p.Admission.At) {
					t.Fatal("changed admission")
				}
				draftReads++
				if name == "quota after draft" && draftReads == 1 {
					return contracts.ReviewPullIdentity{}, hold
				}
				if name == "changed branch receipt" {
					if err := os.WriteFile(j.path("branch-confirmed"), []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				return p.Pull, nil
			}}
			if name == "missing probe" {
				b.preflight = nil
			}
			run := func() error {
				got, err := j.publishOriginal(t.Context(), e, d, b, o)
				if err == nil && (got.Pull != p.Pull || got.Draft != p.Draft || got.Admission != p.Admission || got.DispatchSHA256 != p.DispatchSHA256) {
					t.Fatal("wrong publication")
				}
				return err
			}
			success := name == "both replies lost" || name == "wrong run" || name == "expired" || name == "missing confirmation"
			initial := run()
			if (initial == nil) != success {
				t.Fatalf("initial result: %v", initial)
			}
			switch name {
			case "retry after reader cleanup failure":
				if !errors.Is(initial, cleanupFailure) || probes != 1 || pushes != 0 || opens != 0 || branchReads != 0 || draftReads != 0 {
					t.Fatalf("cleanup failure crossed the publication boundary: %v", initial)
				}
				if _, err := os.Lstat(j.dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("reader cleanup failure consumed the journal")
				}
			case "wrong run":
				d.Run.RunID += "other"
			case "expired":
				now = e.ExpiresAt
			case "missing confirmation":
				if err := os.Remove(j.path("branch-confirmed")); err != nil {
					t.Fatal(err)
				}
			}
			good := name == "both replies lost" || name == "retry after reader cleanup failure" || name == "quota after push" || name == "quota after draft" || name == "between writes"
			for range 2 {
				if err := run(); (err == nil) != good {
					t.Fatalf("restart: %v", err)
				}
			}
			wantPush, wantOpen := 1, 1
			switch name {
			case "unavailable installation", "missing probe", "pause during probe", "expired during probe":
				if _, err := os.Lstat(j.dir); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("failed preflight consumed the journal")
				}
				wantPush, wantOpen = 0, 0
			case "prior trial", "interrupted claim", "push disabled", "draft disabled":
				wantPush, wantOpen = 0, 0
			case "revoked after branch", "uncertain cleanup", "changed claim":
				wantOpen = 0
			}
			wantProbes := 1
			if name == "retry after reader cleanup failure" {
				wantProbes = 2
			}
			if wantPush == 1 && probes != wantProbes {
				t.Fatalf("expected %d preflights across restarts, got %d", wantProbes, probes)
			}
			if pushes != wantPush || opens != wantOpen {
				t.Fatalf("%d pushes, %d drafts", pushes, opens)
			}
			if good {
				if _, err := j.originalEvidence(e, d, now); err != nil {
					t.Fatal(err)
				}
				for _, key := range []string{"original", "branch-confirmed", "branch-dispatch", "intent-branch"} {
					path := j.path(key)
					raw, err := os.ReadFile(path)
					if err != nil {
						t.Fatal(err)
					}
					if err = os.WriteFile(path, []byte("{}"), 0600); err != nil {
						t.Fatal(err)
					}
					if _, err := j.originalEvidence(e, d, now); err == nil {
						t.Fatalf("accepted damaged %s", key)
					}
					if err = os.WriteFile(path, raw, 0600); err != nil {
						t.Fatal(err)
					}
				}

				wantBranch, wantDraft := 1, 1
				if name == "quota after push" {
					wantBranch++
				}
				if name == "quota after draft" {
					wantDraft++
				}
				if branchReads != wantBranch || draftReads != wantDraft {
					t.Fatalf("%d branch reads, %d draft reads", branchReads, draftReads)
				}
			}
		})
	}
}
