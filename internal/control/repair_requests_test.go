package control

import (
	"context"
	"errors"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"os"
	"testing"
	"time"
)

func TestRepairRequestsRecovery(t *testing.T) {
	for _, name := range []string{"original", "corrected", "both automatic", "one automatic", "late automatic", "lost reply", "quota after write", "missing comment", "wrong publisher", "cleanup", "interrupted", "mutated", "disappeared", "wrong event", "other intent", "unbound comment", "canceled", "expired", "revoked", "changed ID", "wrong time", "later stage", "damaged completion", "automatic disappeared"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, _, ci, now := readyFixture(t, name != "original")
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			i := github.TrialWriteIntent{Operation: "ready", TrialWriteScope: j.scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: contracts.SHA256([]byte("ready"))}
			ready := github.ReadyReceipt{Intent: i, At: now, Event: 13}
			w := github.RepairReviewWindow{CI: ci, First: p.Pull.Head, Ready: ready}
			hold := errors.New("held")
			live := github.RepairRequestStatus{Ready: ready}
			if name == "unbound comment" {
				live.Ready.CodeRequest = 31
				live.CodeAt = now
			}
			if name == "later stage" {
				if err := j.record("decision", true); err != nil {
					t.Fatal(err)
				}
			}
			reads, writes := 0, 0
			automatic := name == "automatic disappeared"
			revoked := false
			ops := requestOperations{
				now: func() time.Time {
					if name == "expired" {
						return e.ExpiresAt
					}
					return now
				},
				guard: func(context.Context) error {
					if revoked {
						return hold
					}
					return nil
				},
				inspect: func(ctx context.Context) (github.RepairRequestStatus, error) {
					reads++
					if reads > 20 {
						t.Fatal("unbounded polling")
					}
					if name == "canceled" {
						cancel()
					}
					if name == "quota after write" && reads == 3 {
						return github.RepairRequestStatus{}, hold
					}
					status := live
					if name == "wrong event" {
						status.Ready.Event++
					}
					op := "request-code"
					switch {
					case automatic || name == "both automatic" || name == "late automatic" && reads >= 2 || live.Ready.SecurityRequest != 0:
						status.Done = true
						return status, nil
					case name == "one automatic" || live.Ready.CodeRequest != 0:
						op = "request-security"
					}
					var err error
					status.Next, err = github.RepairRequestIntent(i, op)
					if name == "other intent" {
						status.Next.Head = ci.Pull.Base
					}
					return status, err
				},
				send: func(ctx context.Context, status github.RepairRequestStatus, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
					var empty github.AppScopeObservation
					if reads < 2 {
						t.Fatal("no stable observations")
					}
					if err := reserve(status.Next); err != nil {
						return empty, err
					}
					if reserve(status.Next) == nil {
						t.Fatal("duplicate reservation")
					}
					if name == "interrupted" {
						return empty, hold
					}
					if name == "revoked" {
						revoked = true
					}
					if err := guard(ctx); err != nil {
						return empty, err
					}
					writes++
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: p.advanceTarget(ci.Pull.Head, e), Installation: p.Draft.Publisher, Effect: status.Next.Operation, Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					if name == "wrong publisher" {
						app.Installation.AppID++
					}
					if name == "cleanup" {
						app.RevocationStatus = "unconfirmed"
					}
					if name == "missing comment" {
						return app, hold
					}
					if status.Next.Operation == "request-code" {
						live.Ready.CodeRequest, live.CodeAt = 31, now
						if name == "wrong time" {
							live.CodeAt = now.Add(-time.Hour)
						}
					} else {
						live.Ready.SecurityRequest, live.SecurityAt = 32, now
					}
					if name == "lost reply" {
						return app, hold
					}
					return app, nil
				},
			}
			run := func() error { _, err := j.ensureRepairRequests(ctx, e, p, w, ops); return err }
			err := run()
			if name == "quota after write" {
				if !errors.Is(err, hold) || writes != 1 {
					t.Fatal("expected one write and a read hold", err, writes)
				}
				err = run()
			}
			expected := 2
			switch name {
			case "both automatic", "late automatic", "automatic disappeared":
				expected = 0
			case "one automatic":
				expected = 1
			case "damaged completion", "original", "corrected", "lost reply", "quota after write", "mutated", "disappeared", "changed ID":
			default:
				if err == nil {
					t.Fatal("unexpected success")
				}
				prior := writes
				if err := run(); err == nil || writes != prior {
					t.Fatal("replayed or skipped a held request", err, writes)
				}
				return
			}
			if err != nil || writes != expected {
				t.Fatal("first run", err, writes)
			}
			ok := true
			switch name {
			case "automatic disappeared":
				automatic = false
				ok = false
			case "damaged completion":
				err = os.Truncate(j.path("requests_checked"), 0)
				ok = false
			case "mutated":
				err = os.Truncate(j.path("request-code-confirmed"), 0)
				ok = false
			case "disappeared":
				live.Ready.CodeRequest, live.CodeAt = 0, time.Time{}
				ok = false
			case "changed ID":
				live.Ready.SecurityRequest++
				ok = false
			}
			if err != nil {
				t.Fatal(err)
			}
			if err := run(); (err == nil) != ok || writes != expected {
				t.Fatal("restart", err, writes)
			}
		})
	}
}
