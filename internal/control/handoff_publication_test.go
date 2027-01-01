package control

import (
	"crypto/ed25519"
	"encoding/base64"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestVerifyHandoffPublication(t *testing.T) {
	for _, name := range []string{
		"exact", "missing original", "missing branch receipt", "wrong publisher", "wrong draft identity", "wrong publication digest",
		"missing draft receipt", "missing CI", "different CI", "reserved advance", "expired enrollment",
	} {
		t.Run(name, func(t *testing.T) {
			j, e, d, publisher, now := handoffPublicationFixture(t)
			remove := func(file string) {
				t.Helper()
				if err := os.Remove(j.path(file)); err != nil {
					t.Fatal(err)
				}
			}
			switch name {
			case "missing original":
				remove("original")
			case "missing branch receipt":
				remove("branch-confirmed")
			case "wrong publisher":
				publisher.InstallationID++
			case "wrong draft identity":
				d.Feedback.PullRequestID = "57"
			case "wrong publication digest":
				d.Feedback.PublicationSHA256 = contracts.SHA256([]byte("another publication"))
			case "missing draft receipt":
				remove("opened")
			case "missing CI":
				remove("original-ci")
			case "different CI":
				ci, err := j.firstCI()
				if err != nil {
					t.Fatal(err)
				}
				ci.Failure.EvidenceID = "52"
				remove("original-ci")
				if err := j.record("original-ci", ci); err != nil {
					t.Fatal(err)
				}
			case "reserved advance":
				if err := j.record("intent-advance", struct{}{}); err != nil {
					t.Fatal(err)
				}
			case "expired enrollment":
				now = e.ExpiresAt
			}
			before, err := os.ReadDir(j.dir)
			if err != nil {
				t.Fatal(err)
			}
			admittedAt, err := verifyHandoffPublication(filepath.Dir(j.dir), e, d, publisher, now)
			if name == "exact" {
				want := now.Add(-4 * time.Minute)
				if err != nil || !admittedAt.Equal(want) || admittedAt.Equal(e.IssuedAt) {
					t.Fatalf("publication proof returned %v, want the original admission at %v: %v", admittedAt, want, err)
				}
			} else if err == nil || !admittedAt.IsZero() {
				t.Fatalf("invalid publication returned %v: %v", admittedAt, err)
			}
			after, err := os.ReadDir(j.dir)
			if err != nil || len(before) != len(after) {
				t.Fatalf("read-only verifier changed the journal inventory: %v", err)
			}
		})
	}
}

func TestHandoffDispatchCutoff(t *testing.T) {
	for _, tc := range []struct {
		name          string
		branch, draft time.Duration
		accepted      bool
	}{
		{"at authorization", 0, 0, true},
		{"late branch", time.Nanosecond, 0, false},
		{"late draft", 0, time.Nanosecond, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			j, e, d, publisher, now := timedHandoffPublication(t, tc.branch, tc.draft)
			at, err := verifyHandoffPublication(filepath.Dir(j.dir), e, d, publisher, now)
			if (err == nil) != tc.accepted || at.IsZero() == tc.accepted {
				t.Fatalf("admission=%v error=%v, want accepted=%v", at, err, tc.accepted)
			}
		})
	}
}

func handoffPublicationFixture(t *testing.T) (trialJournal, contracts.Enrollment, contracts.DraftRepair, github.AppInstallationTarget, time.Time) {
	t.Helper()
	return timedHandoffPublication(t, -time.Minute, -time.Minute)
}

func timedHandoffPublication(t *testing.T, branchOffset, draftOffset time.Duration) (trialJournal, contracts.Enrollment, contracts.DraftRepair, github.AppInstallationTarget, time.Time) {
	t.Helper()
	pin := func(s string) string { return contracts.SHA256([]byte(s)) }
	digest := func(v any) string {
		t.Helper()
		hash, err := contracts.Digest(v)
		if err != nil {
			t.Fatal(err)
		}
		return hash
	}
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	key, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	const correction = "Correct the reviewed percentage boundary."
	check := contracts.ReviewCheck{Name: "check", AppID: 15368}
	service := contracts.LocalReviewAuthority{Principal: "fixture-service", PublicKey: base64.StdEncoding.EncodeToString(key)}
	g := contracts.DraftRepairGrant{
		Version: 1, Attempts: 2, ManifestSHA256: pin("reviewed manifest"),
		Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "percent", ID: 23}, Issue: 66,
		CriteriaSHA256: pin("criteria"), CorrectionSHA256: pin(correction), SettingsRevision: pin("settings"),
		Check: check, Service: service, LocalHandoff: contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalAndCorrected},
	}
	publisher := github.AppInstallationTarget{SchemaVersion: contracts.Version, InstallationID: 42, AccountID: 15, AppID: 32}
	now := time.Now().UTC()
	e := contracts.Enrollment{
		SchemaVersion: contracts.Version, Scope: contracts.Scope{ProjectID: "factory", RepositoryID: "percent", SourceID: "fixture"},
		EpochID: "epoch", IssuedAt: now.Add(-10 * time.Minute), ExpiresAt: now.Add(time.Hour),
		RepositoryPath: "/fixture/repository", EvidenceRoot: "/fixture/evidence", TemporalAddress: "127.0.0.1:7233", Namespace: "default",
		BaseRevision: pin("base"), Delivery: &contracts.DeliveryTarget{ConfigSHA256: pin("config"), TaskSHA256: digest(task), File: task.File, RepairGrant: g},
	}
	e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, *e.Delivery)
	if err := e.Validate(now); err != nil {
		t.Fatal(err)
	}
	pub := github.TrialPublisher{Installation: publisher, Target: github.DelegatedTarget{Repository: g.Repository, Issue: g.Issue,
		Criteria: g.CriteriaSHA256, Pull: contracts.ReviewPullIdentity{Base: e.BaseRevision}}}
	j, err := startTrialJournal(filepath.Join(home, fmt.Sprintf("trial-%d-%d", g.Repository.ID, g.Issue)), pub.WriteScope(), io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	d := contracts.DraftRepair{
		SchemaVersion: contracts.Version, OriginalRun: contracts.RunRef{WorkflowID: "fixture-original", RunID: "original"},
		OriginalRequestSHA256: g.ManifestSHA256, HandoffEvidenceSHA256: pin("original handoff"),
		OriginalReview: contracts.DeliveryReviewInput{
			BaseRevision: e.BaseRevision, CandidateRevision: pin("first"), Tree: pin("first tree"), File: task.File,
			BlobSHA256: pin("candidate blob"), ProposalSHA256: pin("proposal"), VerificationSHA256: pin("verification"), ObservedSHA256: pin("observed"),
			Bundle: contracts.Artifact{RelativePath: "fixture.bundle", Size: 7, SHA256: pin("first bundle")},
		},
		Correction: correction, AuthorizedAt: now.Add(-2 * time.Minute), Deadline: now.Add(-time.Minute),
		// The caller checks the admitted decision's signature separately.
		Service: contracts.DraftRepairServiceDecision{Principal: service.Principal, Check: check, SettingsRevision: g.SettingsRevision, Signature: "verified-by-caller"},
	}
	want, err := j.draftIntent(e, d, publisher)
	if err != nil {
		t.Fatal(err)
	}
	admit := trialAdmission{Issue: g.Issue, Base: e.BaseRevision, Revision: g.SettingsRevision, At: now.Add(-4 * time.Minute)}
	pull := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: 54, PullNumber: 16, Base: e.BaseRevision, Head: want.Intent.Head}
	p := repairPublication{Admission: admit, Draft: want, Pull: pull}
	target := p.advanceTarget(pull.Head, e)
	target.DraftID, target.DraftNumber = 0, 0
	at := d.AuthorizedAt.Add(draftOffset)
	app := github.AppScopeObservation{SchemaVersion: contracts.Version, Installation: publisher, Target: target,
		State: "verified", MintStatus: "issued", RevocationStatus: "revoked", ObservedAt: at, ExpiresAt: &e.ExpiresAt}
	intent, err := github.FirstBranchIntent(want.Intent, want.marker())
	if err != nil {
		t.Fatal(err)
	}
	reservation := firstBranchReservation{Admission: admit, Draft: want, Intent: intent}
	branch := repairDispatch{IntentSHA256: digest(reservation), App: app}
	branch.App.ObservedAt = d.AuthorizedAt.Add(branchOffset)
	branch.App.Effect, branch.App.Permission = "push", "contents:write"
	for _, record := range []struct {
		name string
		data any
	}{
		{"admitted", admit},
		{"original", originalClaim{Admission: admit, Draft: want}},
		{"intent-branch", reservation},
		{"branch-dispatch", branch},
		{"branch-confirmed", digest(branch)},
	} {
		if err := j.record(record.name, record.data); err != nil {
			t.Fatal(err)
		}
	}
	app.Effect, app.Permission = "draft", "pull_requests:write"
	if err := j.reserveRepairDraft(want); err != nil {
		t.Fatal(err)
	}
	if err := j.recordRepairDispatch(want, e, app, now); err != nil {
		t.Fatal(err)
	}
	if err := j.record("opened", pull); err != nil {
		t.Fatal(err)
	}
	p, err = j.repairRecords(want, e, now)
	if err != nil {
		t.Fatal(err)
	}
	d.Feedback = contracts.DraftRepairFeedback{
		Kind: contracts.DraftRepairCheckFailure, RepositoryID: "23", PullRequestID: "54", PullRequestNumber: "16",
		EvidenceID: "51", BaseRevision: pull.Base, HeadRevision: pull.Head,
		EvidenceSHA256: pin("failed check"), PublicationSHA256: digest(p),
	}
	if err := j.record("original-ci", github.DraftCI{Pull: pull, PublicationSHA256: digest(p), ChecksSHA256: pin("CI inventory"), Failure: d.Feedback}); err != nil {
		t.Fatal(err)
	}
	return j, e, d, publisher, now
}
