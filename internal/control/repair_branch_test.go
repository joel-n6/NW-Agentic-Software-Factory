package control

import (
	"context"
	"errors"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestFirstBranchJournal(t *testing.T) {
	for _, name := range []string{"changed admission", "published", "lost response", "read quota", "changed intent", "revoked", "no cleanup", "wrong permission", "wrong app", "changed head", "changed after reserve", "prior branch", "prior pull", "crash", "lost intent", "expired", "changed dispatch", "changed confirmation", "competing"} {
		t.Run(name, func(t *testing.T) {
			old, e, p, _, now := advanceFixture(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			j, err := startTrialJournal(filepath.Join(dir, "first"), old.scope, io.Discard)
			if err != nil || j.record("admitted", p.Admission) != nil {
				t.Fatal("admission")
			}
			d := p.Draft
			intent, err := github.FirstBranchIntent(d.Intent, d.marker())
			if err != nil {
				t.Fatal(err)
			}
			if name == "prior branch" || name == "prior pull" {
				existing := intent
				if name == "prior pull" {
					existing.Operation = "pull"
				}
				if err := j.reserveWrite(existing); err != nil {
					t.Fatal(err)
				}
			}
			hold := errors.New("hold")
			var revoked atomic.Bool
			var sends, reads atomic.Int32
			ops := firstBranchOperations{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if revoked.Load() {
						return hold
					}
					return nil
				},
				push: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
					var empty github.AppScopeObservation
					request := intent
					if name == "changed intent" {
						request.Head = p.Pull.Base
					}
					if err := reserve(request); err != nil {
						return empty, err
					}
					if name == "changed after reserve" {
						revoked.Store(true)
					}
					if err := guard(ctx); err != nil {
						return empty, err
					}
					sends.Add(1)
					if name == "crash" {
						return empty, hold
					}
					target := p.advanceTarget(p.Pull.Head, e)
					target.DraftNumber, target.DraftID = 0, 0
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: d.Publisher, Effect: "push", Permission: "contents:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					switch name {
					case "lost response":
						return app, hold
					case "wrong permission":
						app.Permission = "pull_requests:write"
					case "wrong app":
						app.Installation.AppID++
					case "changed head":
						app.Target.HeadSHA = p.Pull.Base
					case "no cleanup":
						app.RevocationStatus = "unconfirmed"
					}
					return app, nil
				},
				confirm: func(context.Context) error {
					n := reads.Add(1)
					switch name {
					case "read quota":
						if n == 1 {
							return hold
						}
					case "revoked":
						revoked.Store(true)
					case "expired":
						now = e.ExpiresAt
					case "changed admission":
						if err := os.WriteFile(j.path("admitted"), []byte("{}"), 0600); err != nil {
							t.Fatal(err)
						}
					case "changed dispatch":
						if err := os.WriteFile(j.path("branch-dispatch"), []byte("{}"), 0600); err != nil {
							t.Fatal(err)
						}
					}
					return nil
				},
			}
			run := func() error { return j.ensureFirstBranch(t.Context(), e, d, ops) }
			if name == "competing" {
				results := make(chan error, 2)
				for range 2 {
					go func() { results <- run() }()
				}
				one, two := <-results, <-results
				if one != nil && two != nil {
					t.Fatalf("no successful caller: %v %v", one, two)
				}
			} else {
				err := run()
				ok := name == "published" || name == "lost response" || name == "lost intent" || name == "changed confirmation"
				if (err == nil) != ok {
					t.Fatalf("first: %v", err)
				}
			}
			if name == "lost intent" {
				if err := os.Remove(j.path("intent-branch")); err != nil {
					t.Fatal(err)
				}
			}
			if name == "changed confirmation" {
				if err := os.WriteFile(j.path("branch-confirmed"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			good := name == "published" || name == "lost response" || name == "read quota" || name == "competing"
			if err := run(); (err == nil) != good {
				t.Fatalf("restart: %v", err)
			}
			if _, err := j.branchEvidence(e, d, now, true); (err == nil) != good {
				t.Fatalf("evidence: %v", err)
			}
			if good {
				changed := d
				changed.Run.RunID += "other"
				if _, err := j.branchEvidence(e, changed, now, true); err == nil {
					t.Fatal("accepted another run")
				}
				changed = d
				changed.Publisher.InstallationID++
				if _, err := j.branchEvidence(e, changed, now, true); err == nil {
					t.Fatal("accepted another installation")
				}
			}
			want := int32(1)
			switch name {
			case "prior pull", "prior branch", "changed intent", "changed after reserve":
				want = 0
			}
			if sends.Load() != want {
				t.Fatalf("sent %d times", sends.Load())
			}
		})
	}
}
