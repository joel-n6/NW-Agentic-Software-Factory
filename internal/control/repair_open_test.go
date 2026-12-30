package control

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestEnsureRepairDraft(t *testing.T) {
	for _, name := range []string{"created", "lost reply", "quota", "denied", "changed after reserve", "crash", "wrong check", "unrevoked", "wrong intent", "old head", "other repo", "expired", "revoked during read", "missing intent", "ready slot", "partial receipt", "competing"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, _, now := advanceFixture(t)
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			fresh, err := startTrialJournal(filepath.Join(dir, "new"), j.scope, io.Discard)
			if err != nil || fresh.record("admitted", p.Admission) != nil {
				t.Fatal("fresh journal")
			}
			d := p.Draft
			if name == "ready slot" {
				ready := d.Intent
				ready.Operation = "pull"
				if err := fresh.reserveWrite(ready); err != nil {
					t.Fatal(err)
				}
			}
			var sends, reads atomic.Int32
			var denied atomic.Bool
			denied.Store(name == "denied")
			hold := errors.New("hold")
			ops := draftOperations{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if denied.Load() {
						return hold
					}
					return nil
				},
				open: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, verify func(context.Context) error) (github.AppScopeObservation, error) {
					var empty github.AppScopeObservation
					i := d.Intent
					if name == "wrong intent" {
						i.Head = p.Pull.Base
					}
					if err := reserve(i); err != nil {
						return empty, err
					}
					if name == "changed after reserve" {
						denied.Store(true)
					}
					if err := verify(ctx); err != nil {
						return empty, err
					}
					sends.Add(1)
					if name == "crash" {
						return empty, hold
					}
					target := p.advanceTarget(p.Pull.Head, e)
					target.DraftNumber, target.DraftID = 0, 0
					a := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: d.Publisher, Effect: "draft", Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					switch name {
					case "lost reply":
						return a, hold
					case "wrong check":
						a.Target.CheckAppID++
					case "unrevoked":
						a.RevocationStatus = "unconfirmed"
					}
					return a, nil
				},
				find: func(at time.Time) (contracts.ReviewPullIdentity, error) {
					if at != p.Admission.At {
						t.Error("changed admission")
					}
					id := p.Pull
					first := reads.Add(1) == 1
					switch name {
					case "quota":
						if first {
							return contracts.ReviewPullIdentity{}, hold
						}
					case "old head":
						id.Head = id.Base
					case "other repo":
						id.Scope.RepositoryID = "other"
					case "revoked during read":
						denied.Store(true)
					case "expired":
						now = e.ExpiresAt
					}
					return id, nil
				},
			}
			ctx := t.Context()
			if name == "competing" {
				done := make(chan error, 2)
				for range 2 {
					go func() { _, err := fresh.ensureRepairDraft(ctx, e, d, ops); done <- err }()
				}
				a, b := <-done, <-done
				if (a != nil && b != nil) || sends.Load() != 1 {
					t.Fatalf("competing dispatches: %v %v sends=%d", a, b, sends.Load())
				}
				return
			}
			got, err := fresh.ensureRepairDraft(ctx, e, d, ops)
			initial := name == "created" || name == "lost reply" || name == "missing intent" || name == "partial receipt"
			if (err == nil) != initial || initial && got != p {
				t.Fatalf("first: %v match=%v", err, got == p)
			}
			if name == "missing intent" {
				if err := os.Remove(fresh.path("intent-pull")); err != nil {
					t.Fatal(err)
				}
			}
			if name == "partial receipt" {
				if err := os.Truncate(fresh.path("opened"), 3); err != nil {
					t.Fatal(err)
				}
			}
			if name == "changed after reserve" {
				denied.Store(false)
			}
			restarted := trialJournal{dir: fresh.dir, scope: fresh.scope, output: io.Discard}
			got, err = restarted.ensureRepairDraft(ctx, e, d, ops)
			good := name == "created" || name == "lost reply" || name == "quota"
			if (err == nil) != good || good && got != p {
				t.Fatalf("reopen: %v match=%v", err, got == p)
			}
			want := int32(1)
			switch name {
			case "wrong intent", "changed after reserve", "denied", "ready slot":
				want = 0
			}
			if sends.Load() != want {
				t.Fatalf("sent %d times, want %d", sends.Load(), want)
			}
			if !good && !initial {
				if _, err := os.Stat(fresh.path("opened")); !os.IsNotExist(err) {
					t.Fatal("unexpected receipt")
				}
			}
		})
	}
}
