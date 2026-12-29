package control

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairPublicationJournal(t *testing.T) {
	for _, scenario := range []string{"restored", "changed during read", "wrong digest", "expired during read", "ready", "unknown response", "missing cleanup", "unconfirmed cleanup", "wrong token", "wrong installation", "late cleanup", "changed dispatch", "other branch", "stale cleanup", "wrong permission", "wrong publisher effect", "recovery exact", "recovery interrupted", "recovery unrevoked", "recovery after grant", "recovery quota", "recovery stale", "recovery expired", "recovery competing", "different admission", "stale settings", "future", "early", "paid", "other app", "other run", "other enrollment", "other proof", "different request", "wrong head", "wrong base", "wrong repository", "missing number", "symlink", "shared", "truncated"} {
		t.Run(scenario, func(t *testing.T) {
			h := func(v string) string { return contracts.SHA256([]byte(v)) }
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			scope := contracts.Scope{ProjectID: "factory", RepositoryID: "source", SourceID: "fixture"}
			w := github.TrialWriteScope{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "source", ID: 23}, Issue: 66, Criteria: h("criteria"), Publisher: 32, Branch: "joel/unattended-69-candidate-66", Base: h("base")}
			j, err := startTrialJournal(filepath.Join(dir, "trial-23-66"), w, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			revision := h("settings")
			a := trialAdmission{Issue: w.Issue, Base: w.Base, Revision: revision, At: now}
			pull := contracts.ReviewPullIdentity{Scope: scope, PullID: 54, PullNumber: 16, Base: w.Base, Head: h("commit")}
			first := contracts.DraftRepair{OriginalRun: contracts.RunRef{WorkflowID: "worker", RunID: "original"}, OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: pull.Head}, HandoffEvidenceSHA256: h("proof")}
			app := github.AppInstallationTarget{SchemaVersion: contracts.Version, AppID: w.Publisher, InstallationID: 42, AccountID: 15}
			e := contracts.Enrollment{Scope: scope, BaseRevision: w.Base, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), Delivery: &contracts.DeliveryTarget{RepairGrant: contracts.DraftRepairGrant{SettingsRevision: revision}}}
			want, err := j.draftIntent(e, first, app)
			if err != nil {
				t.Fatal(err)
			}
			d := want
			ready := d.Intent
			ready.Operation = "pull"
			switch scenario {
			case "different admission":
				a.Issue++
			case "stale settings":
				a.Revision = h("old")
			case "future":
				a.At = now.Add(time.Second)
			case "early":
				a.At = now.Add(-time.Hour)
			case "paid":
				a.Paid++
			case "other app":
				want.Intent.Publisher++
			case "other run":
				d.Run.RunID = "second"
			case "other enrollment":
				d.Enrollment = h("different")
			case "other proof":
				d.Handoff = h("different")
			case "different request":
				d.Intent.RequestSHA256 = h("different")
			case "wrong head":
				pull.Head = h("new commit")
			case "wrong base":
				pull.Base = h("new base")
			case "wrong repository":
				pull.Scope.RepositoryID = "other"
			case "missing number":
				pull.PullNumber = 0
			}
			if err := j.record("admitted", a); err != nil {
				t.Fatal(err)
			}
			if scenario == "ready" {
				if err := j.reserveWrite(ready); err != nil {
					t.Fatal(err)
				}
			} else if err := j.reserveRepairDraft(d); err != nil {
				t.Fatal(err)
			}
			if j.reserveWrite(ready) == nil || j.reserveRepairDraft(d) == nil {
				t.Fatal("reused publication slot")
			}
			pin, err := contracts.Digest(d)
			if err != nil {
				t.Fatal(err)
			}
			expires := now.Add(time.Minute)
			target := github.Target{SchemaVersion: contracts.Version, Scope: scope, EnrollmentSHA256: d.Enrollment, Owner: w.Repository.Owner, Repository: w.Repository.Name, RepositoryID: w.Repository.ID, HeadRepositoryID: w.Repository.ID, BaseBranch: github.TrialBase, HeadBranch: w.Branch, BaseSHA: w.Base, HeadSHA: d.Intent.Head, Deadline: expires}
			dispatch := repairDispatch{IntentSHA256: pin, App: github.AppScopeObservation{SchemaVersion: contracts.Version, Target: target, Installation: app, Effect: "draft", Permission: "pull_requests:write", State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: now, ExpiresAt: &expires}}
			switch scenario {
			case "unconfirmed cleanup":
				dispatch.App.RevocationStatus = "unconfirmed"
			case "wrong token":
				dispatch.App.MintStatus = "attempted_unknown"
			case "wrong installation":
				dispatch.App.Installation.InstallationID++
			case "late cleanup":
				dispatch.App.Target.Deadline = now
			case "changed dispatch":
				dispatch.IntentSHA256 = h("different")
			case "other branch":
				dispatch.App.Target.HeadBranch = "other"
			case "stale cleanup":
				dispatch.App.ObservedAt = now.Add(-time.Minute)
			case "wrong permission":
				dispatch.App.Permission = "contents:write"
			case "wrong publisher effect":
				dispatch.App.Effect = "push"
			}
			if strings.HasPrefix(scenario, "recovery ") {
				if scenario == "recovery unrevoked" {
					dispatch.App.RevocationStatus = "unconfirmed"
				}
				if scenario == "recovery after grant" {
					dispatch.App.Target.Deadline = e.ExpiresAt.Add(time.Second)
				}
				if scenario != "recovery interrupted" {
					err := j.recordRepairDispatch(d, e, dispatch.App, now)
					if scenario == "recovery unrevoked" || scenario == "recovery after grant" {
						if err == nil {
							t.Fatal("retained invalid publisher cleanup")
						}
					} else if err != nil || j.recordRepairDispatch(d, e, dispatch.App, now) == nil {
						t.Fatal("expected one durable dispatch", err)
					}
				}
			} else if scenario != "missing cleanup" {
				if err := j.record("draft-dispatch", dispatch); err != nil {
					t.Fatal(err)
				}
			}
			dispatchPin, err := contracts.Digest(dispatch)
			if err != nil {
				t.Fatal(err)
			}
			if scenario != "unknown response" && !strings.HasPrefix(scenario, "recovery ") {
				if err := j.record("opened", pull); err != nil {
					t.Fatal(err)
				}
			}
			path := j.path("opened")
			switch scenario {
			case "shared":
				err = os.Chmod(path, 0644)
			case "truncated":
				err = os.Truncate(path, 10)
			case "symlink":
				if err = os.Rename(path, path+".original"); err == nil {
					err = os.Symlink(path+".original", path)
				}
			}
			if err != nil {
				t.Fatal(err)
			}
			reopened := trialJournal{dir: j.dir, scope: w, output: io.Discard}

			if strings.HasPrefix(scenario, "recovery ") {
				calls := 0
				recoverOnce := func() error {
					return reopened.reconcileDraft(t.Context(), want, e, func() time.Time { return now }, func(admitted time.Time) (contracts.ReviewPullIdentity, error) {
						calls++
						if admitted != a.At {
							t.Fatal("admission time changed")
						}
						id := pull
						switch scenario {
						case "recovery quota":
							return contracts.ReviewPullIdentity{}, &contracts.DraftRepairReadLimitError{}
						case "recovery stale":
							id.Head = h("other")
						case "recovery expired":
							now = e.ExpiresAt
						case "recovery competing":
							if err := j.record("opened", pull); err != nil {
								t.Fatal(err)
							}
						}
						return id, nil
					})
				}
				err := recoverOnce()
				if scenario == "recovery interrupted" || scenario == "recovery unrevoked" || scenario == "recovery after grant" {
					if err == nil || calls != 0 {
						t.Fatal("looked up a draft with unconfirmed publisher cleanup")
					}
					if _, err := os.Lstat(path); !os.IsNotExist(err) {
						t.Fatal("wrote a receipt from intent alone")
					}
					return
				}
				if scenario == "recovery exact" {
					if err != nil || recoverOnce() != nil || calls != 1 {
						t.Fatal("recovered identity was not reused", err)
					}
				} else {
					if err == nil || calls != 1 {
						t.Fatal("accepted uncertain recovery")
					}
					if scenario != "recovery competing" {
						if _, err := os.Lstat(path); !os.IsNotExist(err) {
							t.Fatal("wrote unconfirmed receipt")
						}
					}
					if j.reserveRepairDraft(want) == nil {
						t.Fatal("repeated draft creation after uncertainty")
					}
					return
				}
			}
			reads := 0
			got, feedback, err := reopened.observeRepair(t.Context(), want, e, func() time.Time { return now }, func(id contracts.ReviewPullIdentity, pin string) (contracts.DraftRepairFeedback, error) {
				reads++
				if id != pull || !contracts.IsDigest(pin) {
					t.Fatal("unbound reader request")
				}
				switch scenario {
				case "changed during read":
					changed := pull
					changed.PullNumber++
					if err := os.Rename(path, path+".old"); err != nil {
						t.Fatal(err)
					}
					if err := j.record("opened", changed); err != nil {
						t.Fatal(err)
					}
				case "wrong digest":
					pin = h("different")
				case "expired during read":
					now = e.ExpiresAt
				}
				return contracts.DraftRepairFeedback{PublicationSHA256: pin}, nil
			})
			switch scenario {
			case "restored", "recovery exact", "changed during read", "wrong digest", "expired during read":
				if reads != 1 {
					t.Fatal("did not exercise reader")
				}
			default:
				if reads != 0 {
					t.Fatal("called reader with incomplete journal")
				}
			}
			if scenario == "restored" || scenario == "recovery exact" {
				if err != nil || got != (repairPublication{DispatchSHA256: dispatchPin, Admission: a, Draft: d, Pull: pull}) || feedback.PublicationSHA256 == "" {
					t.Fatalf("unavailable after restart: %v", err)
				}
			} else if err == nil || got != (repairPublication{}) || feedback != (contracts.DraftRepairFeedback{}) {
				t.Fatal("returned unconfirmed publication")
			}
		})
	}
}
