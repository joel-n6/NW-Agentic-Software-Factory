package control

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairMergeRecovery(t *testing.T) {
	for _, name := range []string{"original", "corrected", "lost", "quota", "interrupted", "canceled", "other plan", "changed receipt", "other app", "wrong target", "missing gate", "expired", "unconfirmed cleanup", "orphan", "wrong revision", "wrong intent", "ambiguous", "missing reservation", "changed dispatch", "changed grant", "wrong recovery"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, _, ci, now := readyFixture(t, name != "original")
			hash := func(s string) string { return contracts.SHA256([]byte(s)) }
			plan := github.RepairMergePlan{Window: github.RepairReviewWindow{First: p.Pull.Head, CI: ci, Ready: github.ReadyReceipt{At: now}}, Observed: github.RepairReviewState{Pull: ci.Pull, Proof: hash("proof")}, Decision: hash("signed")}
			plan.Observed.Published[0] = github.Check{ID: 3, CompletedAt: &now}
			for _, key := range []string{"decision", "code", "security", "policy", "verified"} {
				if name == "missing gate" && key == "verified" {
					continue
				}
				if err := j.record(key, plan.Decision); err != nil {
					t.Fatal(err)
				}
			}
			if name == "orphan" {
				if err := j.record("merge-dispatch", true); err != nil {
					t.Fatal(err)
				}
			}
			hold := errors.New("hold")
			intent, err := github.RepairMergeIntent(j.scope, ci.Pull)
			if err != nil {
				t.Fatal(err)
			}
			revision := hash("merged")
			sends, reads := 0, 0
			revoked := false
			ops := repairMergeOps{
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
				submit: func(ctx context.Context, reserve func(github.TrialWriteIntent) error) (github.MergeAcknowledgment, github.AppScopeObservation, error) {
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Installation: p.Draft.Publisher, Effect: "merge", Permission: "contents:write", Target: p.advanceTarget(ci.Pull.Head, e), ObservedAt: now, ExpiresAt: &e.ExpiresAt, State: "verified", MintStatus: "issued", RevocationStatus: "revoked"}
					reply := github.MergeAcknowledgment{Revision: revision}
					if name == "wrong intent" {
						intent.RequestSHA256 = hash("different")
					}
					if name != "missing reservation" {
						if err := reserve(intent); err != nil {
							return reply, app, err
						}
						if reserve(intent) == nil {
							t.Fatal("duplicate reservation")
						}
					}
					if name == "canceled" {
						return reply, app, hold
					}
					sends++
					switch name {
					case "interrupted":
						return reply, app, hold
					case "lost":
						reply = github.MergeAcknowledgment{Lost: true}
					case "unconfirmed cleanup":
						app.RevocationStatus = "unconfirmed"
					case "other app":
						app.Installation.AppID++
					case "wrong target":
						app.Target.DraftID++
					case "ambiguous":
						reply.Lost = true
					case "changed grant":
						revoked = true
					}
					return reply, app, nil
				},
				read: func(ctx context.Context, ack github.MergeAcknowledgment, from, until time.Time) (github.TrialMergeResult, error) {
					reads++
					if from != now || until != now {
						t.Fatal("wrong readback window")
					}
					result := github.TrialMergeResult{Revision: revision, Reconciled: ack.Lost}
					switch name {
					case "quota", "other plan", "changed receipt":
						if reads == 1 {
							return github.TrialMergeResult{}, hold
						}
					case "wrong recovery":
						result.Reconciled = true
					case "wrong revision":
						result.Revision = hash("other")
					case "changed dispatch":
						if err := os.Truncate(j.path("merge-dispatch"), 0); err != nil {
							t.Fatal(err)
						}
					}
					return result, nil
				},
			}
			run := func() (string, error) { return j.ensureRepairMerge(t.Context(), e, p, plan, ops) }
			got, err := run()
			switch name {
			case "original", "corrected", "lost", "quota", "other plan", "changed receipt":
				if name == "quota" || name == "other plan" || name == "changed receipt" {
					if !errors.Is(err, hold) {
						t.Fatal("expected read interruption", err)
					}
				} else if err != nil || got != revision {
					t.Fatal("missing confirmation", got, err)
				}
				plan, err = j.reservedRepairMerge()
				if err != nil {
					t.Fatal(err)
				}
				ops.submit = nil
				if name == "other plan" {
					plan.Window.First = ci.Pull.Base
				}
				if name == "changed receipt" {
					plan.Observed.Published[0].ID++
				}
				got, err = run()
				if name == "other plan" || name == "changed receipt" {
					if err == nil || reads != 1 {
						t.Fatal("accepted changed plan")
					}
				} else if err != nil || got != revision || reads != 2 {
					t.Fatal("read-only recovery", got, reads, err)
				}
				if sends != 1 {
					t.Fatal("repeated merge")
				}
			default:
				if err == nil || got != "" {
					t.Fatal("unexpected success")
				}
				if _, err := os.Stat(j.path("merged")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("recorded invalid merge")
				}
				prior := sends
				ops.submit = nil
				if _, err := run(); err == nil || prior != sends {
					t.Fatal("unexpected recovery")
				}
			}
		})
	}
}
