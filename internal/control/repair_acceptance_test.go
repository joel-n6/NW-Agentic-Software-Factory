package control

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestRepairAcceptanceRecovery(t *testing.T) {
	for _, name := range []string{"original", "corrected", "lost reply", "bad signature", "wrong commit", "wrong PR", "wrong revision", "wrong issue", "wrong repository", "wrong criteria", "changed target", "changed dispatch", "revoke", "cancel", "other event", "orphan request", "orphan receipt", "later stage", "partial receipt", "partial target", "stale signature", "revoked on restart"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, child, ci, now := readyFixture(t, name != "original")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			ready, err := j.ensureReady(ctx, e, p, child, ci, readyOperations{
				now:   func() time.Time { return now },
				guard: func(context.Context) error { return nil },
				send: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
					i := github.TrialWriteIntent{Operation: "ready", TrialWriteScope: j.scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: contracts.SHA256([]byte("mutation"))}
					if err := reserve(i); err != nil {
						return github.AppScopeObservation{}, err
					}
					return github.AppScopeObservation{SchemaVersion: contracts.Version, Target: p.advanceTarget(ci.Pull.Head, e), Installation: p.Draft.Publisher, Effect: "ready", Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}, guard(ctx)
				},
				confirm: func(_ context.Context, r readyReservation) (github.ReadyReceipt, error) {
					return github.ReadyReceipt{Intent: r.Intent, Event: 44, At: r.At}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			request := providerconfig.AcceptanceRequest{Revision: e.Delivery.RepairGrant.SettingsRevision, Pull: ci.Pull, Issue: j.scope.Issue, Criteria: j.scope.Criteria}
			hold := errors.New("held")
			revoked, bad := false, false
			calls := 0
			ops := acceptanceOps{
				guard: func(context.Context) error {
					if revoked {
						return hold
					}
					return nil
				},
				verify: func(a providerconfig.SignedAcceptance) error {
					if bad || string(a.Signature) != "fixture" {
						return hold
					}
					return nil
				},
				observe: func(_ context.Context, path string, out *providerconfig.SignedAcceptance) error {
					calls++
					if path != j.path("target") {
						t.Fatal("unexpected helper input")
					}
					out.Signature = []byte("fixture")
					o := &out.Observation
					o.Revision, o.Pull, o.Issue, o.Criteria, o.Repository = request.Revision, request.Pull, request.Issue, request.Criteria, j.scope.Repository
					switch name {
					case "lost reply":
						if calls == 1 {
							return hold
						}
					case "bad signature":
						out.Signature = nil
					case "wrong commit":
						o.Pull.Head = p.Pull.Head
					case "wrong PR":
						o.Pull.PullNumber++
					case "wrong revision":
						o.Revision = contracts.SHA256([]byte("other"))
					case "wrong issue":
						o.Issue++
					case "wrong repository":
						o.Repository.ID++
					case "wrong criteria":
						o.Criteria = contracts.SHA256([]byte("changed"))
					case "changed target":
						return os.Truncate(path, 0)
					case "changed dispatch":
						return os.Truncate(j.path("ready-dispatch"), 0)
					case "revoke":
						revoked = true
					case "cancel":
						cancel()
					}
					return nil
				},
			}
			run := func() error { return j.ensureRepairAcceptance(ctx, request, ready, ops) }
			switch name {
			case "other event":
				ready.Event++
			case "orphan request":
				ready.SecurityRequest = 234
			case "orphan receipt", "later stage":
				key := "acceptance"
				if name == "later stage" {
					key = "intent-request-code"
				}
				if err := j.record(key, request); err != nil {
					t.Fatal(err)
				}
			case "lost reply":
				if !errors.Is(run(), hold) {
					t.Fatal("expected uncertain observation")
				}
			}
			err = run()
			switch name {
			case "original", "corrected", "lost reply", "partial receipt", "partial target", "stale signature", "revoked on restart":
				if err != nil {
					t.Fatal(err)
				}
			default:
				if err == nil {
					t.Fatal("accepted invalid observation")
				}
				if name != "orphan receipt" {
					if _, err := os.Lstat(j.path("acceptance")); !os.IsNotExist(err) {
						t.Fatal("unexpected receipt")
					}
				}
				return
			}
			count := calls
			ready.CodeRequest = 99
			switch name {
			case "partial receipt":
				err = os.Truncate(j.path("acceptance"), 0)
			case "partial target":
				err = os.Truncate(j.path("target"), 0)
			case "stale signature":
				bad = true
			case "revoked on restart":
				revoked = true
			}
			if err != nil {
				t.Fatal(err)
			}
			ok := name == "original" || name == "corrected" || name == "lost reply"
			if err := run(); (err == nil) != ok || calls != count {
				t.Fatalf("restart err=%v calls=%d", err, calls)
			}
		})
	}
}
