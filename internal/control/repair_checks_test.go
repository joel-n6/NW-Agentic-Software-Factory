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

func TestRepairChecksRecovery(t *testing.T) {
	for _, name := range []string{"complete", "restart code", "restart security", "restart policy", "missing cleanup", "lost reply", "no readback", "other app", "other PR", "revoked", "expired", "failed gate", "changed decision", "unclaimed result", "stale proof", "different ready", "different CI", "missing earlier result", "partial receipt", "other result ID", "gap", "other reviewer", "different pull", "already merging", "paused after reservation"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, _, ci, now := readyFixture(t, true)
			hash := func(s string) string { return contracts.SHA256([]byte(s)) }
			ready := github.ReadyReceipt{Intent: github.TrialWriteIntent{Operation: "ready", TrialWriteScope: j.scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: hash("ready")}, Event: 40, At: now}
			review := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 71, InstallationID: 72, AccountID: 73}
			s := repairCheckSession{CI: ci, Ready: ready, Reviewer: review, Evidence: hash("proof"), Decision: hash("decision"), Expires: e.ExpiresAt}
			live := github.RepairReviewState{Pull: ci.Pull, Proof: s.Evidence, Ready: ready, CI: ci.ChecksSHA256, References: contracts.TrialReferences{Repository: j.scope.Repository, Application: review.AppID, Code: 501, Security: 502, Checks: [7]string{"1", "2", "3", "4"}}}
			live.Ready.Intent = github.TrialWriteIntent{}
			save := func(key string, value any) {
				t.Helper()
				if err := j.record(key, value); err != nil {
					t.Fatal(err)
				}
			}
			if name == "complete" {
				live.First = p.Pull.Head
				d := providerconfig.ServiceDecision{Statement: providerconfig.DelegatedStatement{Evidence: s.Evidence}, Signature: []byte("fixture")}
				save("signed", d)
				var err error
				s.Decision, err = contracts.Digest(d.Statement)
				if err != nil {
					t.Fatal(err)
				}
			}
			timing := trialReviewTiming{At: now, Evidence: s.Evidence}
			save("review-ready", timing)
			save("decision", s.Decision)
			switch name {
			case "different pull":
				live.Pull.PullID++
			case "already merging":
				save("intent-merge", "prior")
			case "gap":
				save("dispatch-policy", timing)
			case "changed decision":
				s.Decision = hash("other")
			case "unclaimed result":
				live.Published[0].ID = 51
			case "other reviewer":
				live.References.Application++
			case "different CI":
				live.CI = hash("different")
			case "different ready":
				live.Ready.Event++
			case "expired":
				s.Expires = now
			}
			hold := errors.New("hold")
			calls, gates := 0, 0
			stopped, revoked := false, false
			ops := repairCheckOps{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if name == "paused after reservation" {
						if _, err := os.Stat(j.path("dispatch-code")); err == nil {
							return hold
						}
					}
					if revoked {
						return hold
					}
					return nil
				},
				read: func(context.Context) (github.RepairReviewState, error) {
					if calls > 0 && name == "restart "+repairCheckRoles[calls-1] && !stopped {
						stopped = true
						return github.RepairReviewState{}, hold
					}
					if calls == 1 && name == "stale proof" {
						live.Proof = hash("different")
					}
					if calls == 1 && name == "revoked" {
						revoked = true
					}
					if calls == 1 && name == "other result ID" {
						live.Published[0].ID++
					}
					if calls == 2 && name == "missing earlier result" {
						live.Published[0] = github.Check{}
					}
					if calls == 1 && name == "partial receipt" && !stopped {
						save("code-receipt", "damaged")
						stopped = true
					}
					return live, nil
				},
				publish: func(ctx context.Context, role string) (github.ReviewCheckPublication, error) {
					if calls >= 3 || repairCheckRoles[calls] != role {
						t.Fatal("duplicate or out of order", role, calls)
					}
					i := calls
					calls++
					names := [3]string{"Codex code review", "Codex Security", contracts.SoloCheckName}
					check := github.Check{ID: uint64(51 + i), AppID: s.Reviewer.AppID, Name: names[i], HeadSHA: ci.Pull.Head, Status: "completed", Conclusion: "success", CompletedAt: &now}
					repo := j.scope.Repository
					target := github.Target{Owner: repo.Owner, Repository: repo.Name, RepositoryID: repo.ID, HeadRepositoryID: repo.ID, Scope: ci.Pull.Scope, DraftID: ci.Pull.PullID, DraftNumber: ci.Pull.PullNumber, HeadSHA: ci.Pull.Head, BaseSHA: ci.Pull.Base, BaseBranch: github.TrialBase, CheckName: check.Name, CheckAppID: check.AppID}
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Installation: s.Reviewer, Effect: "review-check", Permission: "checks:write", Target: target, ObservedAt: now, ExpiresAt: &e.ExpiresAt, State: "verified", MintStatus: "issued", RevocationStatus: "revoked"}
					if name != "no readback" {
						live.Published[i] = check
					}
					switch name {
					case "missing cleanup":
						app.RevocationStatus = "unconfirmed"
					case "other app":
						app.Installation.AppID++
					case "other PR":
						app.Target.DraftID++
					case "lost reply":
						return github.ReviewCheckPublication{}, hold
					}
					return github.ReviewCheckPublication{Role: role, SchemaVersion: contracts.Version, State: "observed", Check: &check, App: &app}, nil
				},
				gate: func(_ context.Context, digest string) error {
					if calls != 3 || digest != s.Decision {
						t.Fatal("premature gate")
					}
					gates++
					if name == "failed gate" {
						return hold
					}
					return nil
				},
			}
			run := func() error { return j.ensureRepairChecks(t.Context(), s, ops) }
			err := run()
			if name == "complete" || name == "restart code" || name == "restart security" || name == "restart policy" {
				if name != "complete" {
					if !errors.Is(err, hold) || !stopped {
						t.Fatal("expected interrupted read", err)
					}
					err = run()
				}
				if err != nil || calls != 3 || gates != 1 {
					t.Fatal(err, calls, gates)
				}
				if err := run(); err != nil || calls != 3 || gates != 2 {
					t.Fatal("must refresh gate without republishing", err, calls, gates)
				}
				if name == "complete" {
					exerciseMergeHandoff(t, j, e, p, s, live, now)
				}
				return
			}
			if err == nil {
				t.Fatal("unexpected success")
			}
			before := calls
			if err := run(); err == nil || before != calls {
				t.Fatal("repeated uncertain dispatch", err, before, calls)
			}
			if _, err := os.Lstat(j.path("verified")); !os.IsNotExist(err) {
				t.Fatal("invalid completion")
			}
		})
	}
}
