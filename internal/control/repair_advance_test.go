package control

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func advanceFixture(t *testing.T) (trialJournal, contracts.Enrollment, repairPublication, repairAdvancePlan, time.Time) {
	t.Helper()
	hash := func(v string) string { return contracts.SHA256([]byte(v)) }
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	w := github.TrialWriteScope{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "source", ID: 23}, Issue: 66, Criteria: hash("criteria"), Publisher: 32, Branch: "joel/unattended-69-candidate-66", Base: hash("base")}
	j, err := startTrialJournal(filepath.Join(dir, "trial-23-66"), w, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	rev := hash("settings")
	e := contracts.Enrollment{Scope: contracts.Scope{ProjectID: "factory", RepositoryID: "source", SourceID: "fixture"}, BaseRevision: w.Base, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), Delivery: &contracts.DeliveryTarget{RepairGrant: contracts.DraftRepairGrant{SettingsRevision: rev, Check: contracts.ReviewCheck{Name: "check", AppID: 15368}}}}
	app := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: w.Publisher, InstallationID: 42, AccountID: 15}
	original := contracts.DraftRepair{OriginalRun: contracts.RunRef{WorkflowID: "worker", RunID: "original"}, OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: hash("first")}, HandoffEvidenceSHA256: hash("handoff")}
	d, err := j.draftIntent(e, original, app)
	if err != nil {
		t.Fatal(err)
	}
	pull := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 54, PullNumber: 16, Base: w.Base, Head: d.Intent.Head}
	target := github.Target{SchemaVersion: contracts.Version, Scope: e.Scope, EnrollmentSHA256: d.Enrollment, Owner: w.Repository.Owner, Repository: w.Repository.Name, RepositoryID: w.Repository.ID, HeadRepositoryID: w.Repository.ID, BaseBranch: github.TrialBase, HeadBranch: w.Branch, BaseSHA: w.Base, HeadSHA: pull.Head, CheckName: e.Delivery.RepairGrant.Check.Name, CheckAppID: e.Delivery.RepairGrant.Check.AppID, Deadline: e.ExpiresAt}
	cleanup := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: app, Effect: "draft", Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
	if j.record("admitted", trialAdmission{Issue: w.Issue, Base: w.Base, Revision: rev, At: now}) != nil || j.reserveRepairDraft(d) != nil || j.recordRepairDispatch(d, e, cleanup, now) != nil || j.record("opened", pull) != nil {
		t.Fatal("original publication")
	}
	p, err := j.repairRecords(d, e, now)
	if err != nil {
		t.Fatal(err)
	}
	pin, err := contracts.Digest(p)
	if err != nil {
		t.Fatal(err)
	}
	return j, e, p, repairAdvancePlan{Publication: pin, Decision: hash("signed"), Run: contracts.RunRef{WorkflowID: original.WorkflowID(), RunID: "second"}, Handoff: hash("second bundle"), Successor: hash("second")}, now
}

func TestRepairAdvanceJournal(t *testing.T) {
	for _, scenario := range []string{"confirmed", "lost response", "quota", "process exit", "revoked grant", "wrong check", "wrong producer", "wrong permission", "wrong app", "wrong PR", "wrong commit", "stale cleanup", "unrevoked", "expired", "other PR read", "old head", "changed original", "changed dispatch", "missing intent", "truncated intent", "changed successor", "changed decision", "changed handoff", "changed receipt", "wrong child", "zero head", "race"} {
		t.Run(scenario, func(t *testing.T) {
			j, e, p, plan, now := advanceFixture(t)
			if scenario == "wrong child" {
				plan.Run.WorkflowID = "other"
			}
			if scenario == "zero head" {
				plan.Successor = strings.Repeat("0", len(p.Pull.Head))
			}
			var sends, guards, reads atomic.Int32
			hold := errors.New("hold")
			damage := func(key string) {
				if err := os.Truncate(j.path(key), 3); err != nil {
					t.Fatal(err)
				}
			}
			ops := advanceOperations{
				now: func() time.Time { return now },
				guard: func(context.Context) error {
					if guards.Add(1) == 2 && scenario == "revoked grant" {
						return hold
					}
					return nil
				},
				push: func(_ context.Context, target github.Target) (github.AppScopeObservation, error) {
					sends.Add(1)
					if target.CheckName != "check" || target.CheckAppID != 15368 {
						t.Error("missing enrolled producer")
					}
					if _, err := os.Stat(j.path("intent-advance")); err != nil {
						t.Error("push before reservation")
					}
					a := github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: p.Draft.Publisher, Effect: "push", Permission: "contents:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &e.ExpiresAt}
					switch scenario {
					case "process exit":
						return github.AppScopeObservation{}, hold
					case "lost response":
						return a, hold
					case "wrong permission":
						a.Permission = "pull_requests:write"
					case "wrong check":
						a.Target.CheckName = "other"
					case "wrong producer":
						a.Target.CheckAppID++
					case "wrong app":
						a.Installation.AppID++
					case "wrong PR":
						a.Target.DraftNumber++
					case "wrong commit":
						a.Target.HeadSHA = p.Pull.Head
					case "stale cleanup":
						a.ObservedAt = now.Add(-time.Second)
					case "unrevoked":
						a.RevocationStatus = "unconfirmed"
					}
					return a, nil
				},
				confirm: func(_ context.Context, advance github.RepairAdvance) (contracts.ReviewPullIdentity, error) {
					if advance.Original != p.Pull || advance.Successor != plan.Successor {
						t.Error("unexpected advance")
					}
					id := p.Pull
					id.Head = plan.Successor
					first := reads.Add(1) == 1
					switch scenario {
					case "expired":
						now = e.ExpiresAt
					case "quota":
						if first {
							return contracts.ReviewPullIdentity{}, hold
						}
					case "other PR read":
						id.PullID++
					case "old head":
						id = p.Pull
					case "changed original":
						damage("opened")
					case "changed dispatch":
						damage("advance-dispatch")
					}
					return id, nil
				},
			}
			ctx := t.Context()
			if scenario == "race" {
				done := make(chan error, 2)
				for range 2 {
					go func() { done <- j.advanceRepair(ctx, e, p, plan, ops) }()
				}
				first, second := <-done, <-done
				if first != nil && second != nil || sends.Load() != 1 {
					t.Fatalf("race %v %v sends=%d", first, second, sends.Load())
				}
				return
			}
			first := j.advanceRepair(ctx, e, p, plan, ops)
			success := false
			switch scenario {
			case "confirmed", "missing intent", "truncated intent", "changed successor", "changed decision", "changed handoff", "changed receipt":
				success = true
			}
			if (first == nil) != success {
				t.Fatalf("first result %v", first)
			}
			switch scenario {
			case "missing intent":
				if err := os.Remove(j.path("intent-advance")); err != nil {
					t.Fatal(err)
				}
			case "truncated intent":
				damage("intent-advance")
			case "changed successor":
				plan.Successor = contracts.SHA256([]byte("other"))
			case "changed decision":
				plan.Decision = contracts.SHA256([]byte("other"))
			case "changed handoff":
				plan.Handoff = contracts.SHA256([]byte("other"))
			case "changed receipt":
				damage("advanced")
			}
			reopened := trialJournal{dir: j.dir, scope: j.scope, output: io.Discard}
			again := reopened.advanceRepair(ctx, e, p, plan, ops)
			valid := scenario == "confirmed" || scenario == "lost response" || scenario == "quota"
			if (again == nil) != valid {
				t.Fatalf("recovery result %v", again)
			}
			expected := int32(1)
			if scenario == "revoked grant" || scenario == "wrong child" || scenario == "zero head" {
				expected = 0
			}
			if sends.Load() != expected {
				t.Fatalf("sends=%d", sends.Load())
			}
			if valid && reads.Load() == 0 {
				t.Fatal("no independent readback")
			}
			if !valid && !success {
				if _, err := os.Stat(j.path("advanced")); !errors.Is(err, os.ErrNotExist) {
					t.Fatal("unexpected receipt")
				}
			}
		})
	}
}
