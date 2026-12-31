package control

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func readyFixture(t *testing.T, corrected bool) (trialJournal, contracts.Enrollment, repairPublication, *contracts.Admission, github.DraftCI, time.Time) {
	t.Helper()
	j, e, p, plan, now := advanceFixture(t)
	save := func(key string, v any) {
		t.Helper()
		if err := j.record(key, v); err != nil {
			t.Fatal(err)
		}
	}
	digest := func(v any) string {
		t.Helper()
		s, err := contracts.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	save("original", originalClaim{Admission: p.Admission, Draft: p.Draft})
	i, err := github.FirstBranchIntent(p.Draft.Intent, p.Draft.marker())
	if err != nil {
		t.Fatal(err)
	}
	b := firstBranchReservation{Admission: p.Admission, Draft: p.Draft, Intent: i}
	save("intent-branch", b)
	target := p.advanceTarget(p.Pull.Head, e)
	target.DraftID, target.DraftNumber = 0, 0
	app := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: p.Draft.Publisher, Effect: "push", Permission: "contents:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
	dispatch := repairDispatch{IntentSHA256: digest(b), App: app}
	save("branch-dispatch", dispatch)
	save("branch-confirmed", digest(dispatch))
	ci := github.DraftCI{Pull: p.Pull, PublicationSHA256: digest(p), ChecksSHA256: digest("first checks")}
	if !corrected {
		save("original-ci", ci)
		return j, e, p, nil, ci, now
	}
	child := restoredChildFixture(p, plan)
	ci.Failure = child.DraftRepair.Feedback
	save("original-ci", ci)
	plan.Decision = digest(child.DraftRepair)
	a := advanceReservation{Plan: plan, At: now}
	save("intent-advance", a)
	app.Target = p.advanceTarget(plan.Successor, e)
	dispatch = repairDispatch{IntentSHA256: digest(a), App: app}
	save("advance-dispatch", dispatch)
	receipt := advanceReceipt{Dispatch: digest(dispatch), Pull: p.Pull}
	receipt.Pull.Head = plan.Successor
	save("advanced", receipt)
	ci = github.DraftCI{Pull: receipt.Pull, PublicationSHA256: digest(receipt), ChecksSHA256: digest("corrected checks")}
	save("corrected-ci", ci)
	return j, e, p, &child, ci, now
}

func TestRepairReadyRecovery(t *testing.T) {
	for _, name := range []string{"original", "corrected", "lost response", "quota", "missing intent", "lost cleanup", "unsent", "later evidence", "missing dispatch", "changed receipt", "expired", "revoked", "wrong effect", "wrong publisher", "wrong head", "wrong CI", "wrong pull", "changed branch", "changed advance", "changed during read", "other event", "duplicate reservation", "race"} {
		t.Run(name, func(t *testing.T) {
			j, e, p, child, ci, now := readyFixture(t, name != "original")
			hold := errors.New("instrumented hold")
			var sends, reads atomic.Int32
			var revoked atomic.Bool
			damage := func(key string) error { return os.Truncate(j.path(key), 0) }
			if name == "later evidence" {
				if err := j.record("signed", "unexpected"); err != nil {
					t.Fatal(err)
				}
			}
			if name == "wrong CI" {
				ci.ChecksSHA256 = contracts.SHA256([]byte("unrelated"))
			}
			ops := readyOperations{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if revoked.Load() {
						return hold
					}
					return nil
				},
				send: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
					i := github.TrialWriteIntent{Operation: "ready", TrialWriteScope: j.scope, Head: ci.Pull.Head, PullNumber: ci.Pull.PullNumber, RequestSHA256: contracts.SHA256([]byte("mutation"))}
					if name == "wrong pull" {
						i.PullNumber++
					}
					if err := reserve(i); err != nil {
						return github.AppScopeObservation{}, err
					}
					if name == "duplicate reservation" && reserve(i) == nil {
						t.Fatal("reserved twice")
					}
					if name == "revoked" {
						revoked.Store(true)
					}
					if err := guard(ctx); err != nil {
						return github.AppScopeObservation{}, err
					}
					if name != "unsent" {
						sends.Add(1)
					}
					app := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: p.advanceTarget(ci.Pull.Head, e), Installation: p.Draft.Publisher, Effect: "ready", Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					switch name {
					case "unsent":
						app.State = "unconfirmed"
						return app, hold
					case "lost response":
						return app, hold
					case "lost cleanup":
						app.RevocationStatus = "unconfirmed"
					case "wrong effect":
						app.Effect = "draft"
					case "wrong publisher":
						app.Installation.InstallationID++
					case "wrong head":
						app.Target.HeadSHA = p.Pull.Head
					}
					return app, nil
				},
				confirm: func(_ context.Context, r readyReservation) (github.ReadyReceipt, error) {
					attempt := reads.Add(1)
					if name == "quota" && attempt == 1 {
						return github.ReadyReceipt{}, hold
					}
					if name == "changed during read" {
						if err := damage("ready-dispatch"); err != nil {
							t.Fatal(err)
						}
					}
					result := github.ReadyReceipt{Intent: r.Intent, Event: 44, At: r.At}
					if attempt > 1 {
						result.CodeRequest = 98
						if name == "other event" {
							result.Event++
						}
					}
					return result, nil
				},
			}
			run := func() (github.ReadyReceipt, error) { return j.ensureReady(t.Context(), e, p, child, ci, ops) }
			if started, err := j.readyStarted(); started != (name == "later evidence") || err != nil {
				t.Fatal(started, err)
			}
			if name == "race" {
				results := make(chan error, 4)
				for range 4 {
					go func() { _, err := run(); results <- err }()
				}
				successes := 0
				for range 4 {
					if <-results == nil {
						successes++
					}
				}
				if successes == 0 || sends.Load() != 1 {
					t.Fatal(successes, sends.Load())
				}
				return
			}
			got, err := run()
			good := true
			switch name {
			case "unsent", "later evidence", "wrong CI", "wrong pull", "revoked", "lost cleanup", "wrong publisher", "wrong effect", "wrong head", "changed during read", "quota":
				good = false
			}
			if (err == nil) != good || good && got.Event != 44 || !good && got != (github.ReadyReceipt{}) {
				t.Fatal("first", got, err)
			}
			switch name {
			case "missing intent":
				err = os.Remove(j.path("intent-ready"))
			case "missing dispatch":
				err = os.Remove(j.path("ready-dispatch"))
			case "changed receipt":
				err = damage("ready-confirmed")
			case "changed branch":
				err = damage("branch-confirmed")
			case "changed advance":
				err = damage("advanced")
			case "expired":
				now = e.ExpiresAt
			}
			if good && err != nil {
				t.Fatal(err)
			}
			j = trialJournal{dir: j.dir, scope: j.scope, output: j.output}
			started, err := j.readyStarted()
			if err != nil || started != (name != "wrong CI" && name != "wrong pull") {
				t.Fatal("restart boundary", started, err)
			}
			got, err = run()
			recoverable := name == "original" || name == "corrected" || name == "lost response" || name == "quota" || name == "duplicate reservation"
			if (err == nil) != recoverable || recoverable && (got.Intent.Head != ci.Pull.Head || got.CodeRequest != 98) || !recoverable && got != (github.ReadyReceipt{}) {
				t.Fatal("restart", got, err)
			}
			expected := int32(1)
			if name == "unsent" || name == "later evidence" || name == "wrong CI" || name == "wrong pull" || name == "revoked" {
				expected = 0
			}
			if sends.Load() != expected {
				t.Fatal("writes", sends.Load())
			}
		})
	}
}
