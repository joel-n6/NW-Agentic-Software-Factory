package control

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestRepairServiceRecovery(t *testing.T) {
	for _, name := range []string{"complete", "lost reply", "signed only", "renewed proof", "unverified", "wrong statement", "missing request", "changed request", "expired during signing", "orphan decision", "orphan dispatch", "orphan remote", "paused", "corrupt signature", "verify only", "merging"} {
		t.Run(name, func(t *testing.T) {
			j, e, _, _, ci, now := readyFixture(t, true)
			hash := func(s string) string { return contracts.SHA256([]byte(s)) }
			ready := github.ReadyReceipt{Intent: github.TrialWriteIntent{Operation: "ready", TrialWriteScope: j.scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: hash("ready")}, Event: 40, At: now}
			review := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 71, InstallationID: 72, AccountID: 73}
			s := repairCheckSession{CI: ci, Ready: ready, Reviewer: review, Evidence: hash("proof"), Decision: hash("decision"), Expires: e.ExpiresAt}
			live := github.RepairReviewState{Pull: ci.Pull, Proof: s.Evidence, Ready: ready, CI: ci.ChecksSHA256, References: contracts.TrialReferences{Repository: j.scope.Repository, Application: review.AppID, Code: 501, Security: 502, Checks: [7]string{"1", "2", "3", "4"}}}
			live.Ready.Intent = github.TrialWriteIntent{}
			d := providerconfig.ServiceDecision{Statement: providerconfig.DelegatedStatement{Evidence: s.Evidence}, Signature: []byte("verified")}
			var err error
			s.Decision, err = contracts.Digest(d.Statement)
			if err != nil {
				t.Fatal(err)
			}
			save := func(key string, v any) {
				t.Helper()
				if err := j.record(key, v); err != nil {
					t.Fatal(err)
				}
			}
			if name != "missing request" {
				receipt := ready
				if name == "changed request" {
					receipt.CodeRequest++
				}
				save("requests_checked", receipt)
			}
			calls := 0
			hold := errors.New("hold")
			ops := repairDecisionOps{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if name == "paused" {
						return hold
					}
					return nil
				},
				decide: func(_ context.Context, out *providerconfig.ServiceDecision) error {
					calls++
					*out = d
					switch name {
					case "expired during signing":
						now = e.ExpiresAt
					case "lost reply":
						if calls == 1 {
							return hold
						}
					case "wrong statement":
						out.Statement.Evidence = hash("wrong")
					case "unverified":
						out.Signature = nil
					}
					return nil
				},
				verify: func(got providerconfig.ServiceDecision) bool { return string(got.Signature) == "verified" },
			}
			switch name {
			case "orphan decision":
				save("decision", s.Decision)
			case "orphan dispatch":
				save("dispatch-security", "reserved")
			case "merging":
				save("intent-merge", "reserved")
			case "orphan remote":
				live.Published[0].ID = 1
			case "verify only":
				ops.decide = nil
			case "renewed proof":
				save("review-ready", trialReviewTiming{At: now, Evidence: hash("old")})
			case "signed only", "corrupt signature":
				save("review-ready", trialReviewTiming{At: now, Evidence: s.Evidence})
				if name == "corrupt signature" {
					d.Signature = nil
				}
				save("signed", d)
			}
			run := func() error { return j.ensureRepairDecision(t.Context(), s, live, ops) }
			if name == "lost reply" && !errors.Is(run(), hold) {
				t.Fatal("lost reply accepted")
			}
			err = run()
			switch name {
			case "complete", "lost reply", "signed only":
				want := map[string]int{"complete": 1, "lost reply": 2, "signed only": 0}[name]
				if err != nil || calls != want {
					t.Fatalf("calls %d: %v", calls, err)
				}
				if err := run(); err != nil || calls != want {
					t.Fatalf("replay calls %d: %v", calls, err)
				}
				ops.decide = nil
				if err := run(); err != nil {
					t.Fatal(err)
				}
				ops.verify = func(providerconfig.ServiceDecision) bool { return false }
				if run() == nil {
					t.Fatal("trusted revoked signature")
				}
			default:
				if err == nil {
					t.Fatal("unexpected decision")
				}
				if name != "orphan decision" {
					if found, err := j.hasPublicationRecord("decision"); err != nil || found && name != "orphan dispatch" && name != "merging" {
						t.Fatal("unexpected publication state")
					}
				}
				if calls != 0 && name != "expired during signing" && name != "wrong statement" && name != "unverified" {
					t.Fatal("unexpected signing")
				}
			}
		})
	}
}
