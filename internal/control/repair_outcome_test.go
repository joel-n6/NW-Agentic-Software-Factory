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

func TestCorrectedCIRecovery(t *testing.T) {
	for _, scenario := range []string{"green", "second failure", "quota", "old head", "changed receipt", "revoked", "changed inventory"} {
		t.Run(scenario, func(t *testing.T) {
			j, e, p, plan, now := advanceFixture(t)
			next := p.Pull
			next.Head = plan.Successor
			sends, reads := 0, 0
			ops := advanceOperations{
				now:   func() time.Time { return now },
				guard: func(context.Context) error { return nil },
				push: func(_ context.Context, target github.Target) (github.AppScopeObservation, error) {
					sends++
					return github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: p.Draft.Publisher, Effect: "push", Permission: "contents:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}, nil
				},
				confirm: func(context.Context, github.RepairAdvance) (contracts.ReviewPullIdentity, error) { return next, nil },
			}
			hold := errors.New("hold")
			guard := func(context.Context) error {
				if scenario == "revoked" && reads > 0 {
					return hold
				}
				return nil
			}
			read := func(_ context.Context, id contracts.ReviewPullIdentity, pin string) (github.DraftCI, error) {
				reads++
				if id != next || !contracts.IsDigest(pin) || pin == plan.Publication {
					t.Fatal("wrong observation target")
				}
				ci := github.DraftCI{Pull: id, PublicationSHA256: pin, ChecksSHA256: contracts.SHA256([]byte("inventory"))}
				switch scenario {
				case "second failure":
					if reads == 1 {
						ci.Failure = contracts.DraftRepairFeedback{Kind: contracts.DraftRepairCheckFailure, HeadRevision: id.Head, PublicationSHA256: pin}
					}
				case "quota":
					if reads == 1 {
						return ci, hold
					}
				case "old head":
					ci.Pull = p.Pull
				case "changed receipt":
					if err := os.Truncate(j.path("advanced"), 0); err != nil {
						t.Fatal(err)
					}
				case "changed inventory":
					if reads > 1 {
						ci.ChecksSHA256 = contracts.SHA256([]byte("replacement"))
					}
				}
				return ci, nil
			}
			for pass := range 2 {
				err := j.advanceRepair(t.Context(), e, p, plan, ops)
				if err == nil {
					err = j.correctedCI(t.Context(), p, plan, guard, read)
				}
				success := scenario == "green" || scenario == "quota" && pass == 1 || scenario == "changed inventory" && pass == 0
				if (err == nil) != success || errors.Is(err, errRepairExhausted) != (scenario == "second failure") {
					t.Fatalf("pass %d: %v", pass, err)
				}
				if !success && scenario != "second failure" && scenario != "changed inventory" {
					if _, err := os.Stat(j.path("corrected-ci")); !os.IsNotExist(err) {
						t.Fatal("retained invalid CI evidence")
					}
				}
				j = trialJournal{dir: j.dir, scope: j.scope, output: j.output}
			}
			if sends != 1 || scenario == "second failure" && reads != 1 {
				t.Fatalf("pushes %d reads %d", sends, reads)
			}
		})
	}
}
