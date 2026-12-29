package control

import (
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairPublicationJournal(t *testing.T) {
	for _, scenario := range []string{"restored", "changed during read", "wrong digest", "expired during read", "ready", "unknown response", "different admission", "stale settings", "future", "early", "paid", "other app", "other run", "other enrollment", "other proof", "different request", "wrong head", "wrong base", "wrong repository", "missing number", "symlink", "shared", "truncated"} {
		t.Run(scenario, func(t *testing.T) {
			h := func(v string) string { return contracts.SHA256([]byte(v)) }
			dir, err := filepath.EvalSymlinks(t.TempDir())
			if err != nil {
				t.Fatal(err)
			}
			scope := contracts.Scope{ProjectID: "factory", RepositoryID: "source", SourceID: "fixture"}
			w := github.TrialWriteScope{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "source", ID: 23}, Issue: 66, Criteria: h("criteria"), Publisher: 32, Branch: "candidate", Base: h("base")}
			j, err := startTrialJournal(filepath.Join(dir, "trial-23-66"), w, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			now := time.Now().UTC()
			revision := h("settings")
			a := trialAdmission{Issue: w.Issue, Base: w.Base, Revision: revision, At: now}
			pull := contracts.ReviewPullIdentity{Scope: scope, PullID: 54, PullNumber: 16, Base: w.Base, Head: h("commit")}
			first := contracts.DraftRepair{OriginalRun: contracts.RunRef{WorkflowID: "worker", RunID: "original"}, OriginalReview: contracts.DeliveryReviewInput{CandidateRevision: pull.Head}, HandoffEvidenceSHA256: h("proof")}
			want, err := j.draftIntent(contracts.Enrollment{Scope: scope, BaseRevision: w.Base}, first)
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
			if scenario != "unknown response" {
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
			reopened := trialJournal{dir: j.dir, scope: w}
			e := contracts.Enrollment{Scope: scope, IssuedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Minute), Delivery: &contracts.DeliveryTarget{RepairGrant: contracts.DraftRepairGrant{SettingsRevision: revision}}}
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
			case "restored", "changed during read", "wrong digest", "expired during read":
				if reads != 1 {
					t.Fatal("did not exercise reader")
				}
			default:
				if reads != 0 {
					t.Fatal("called reader with incomplete journal")
				}
			}
			if scenario == "restored" {
				if err != nil || got != (repairPublication{Admission: a, Draft: d, Pull: pull}) || feedback.PublicationSHA256 == "" {
					t.Fatalf("unavailable after restart: %v", err)
				}
			} else if err == nil || got != (repairPublication{}) || feedback != (contracts.DraftRepairFeedback{}) {
				t.Fatal("returned unconfirmed publication")
			}
		})
	}
}
