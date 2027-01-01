package providerconfig

import (
	"context"
	"crypto/ed25519"
	"encoding/json"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func checkRepairReader(t *testing.T, base Snapshot, req AcceptanceRequest, ownerKey, serviceKey, observerKey ed25519.PrivateKey) {
	t.Helper()
	digest := func(s string) string { return contracts.SHA256([]byte(s)) }
	app := func(id uint64) github.AppInstallationTarget {
		return github.AppInstallationTarget{SchemaVersion: contracts.Version, AccountID: 10, AppID: id, InstallationID: id + 100}
	}
	for _, name := range []string{"current", "missing opt-in", "legacy grant", "other correction", "other manifest", "other task", "other file", "other epoch", "extended", "other producer", "other check", "expired", "wrong issue", "wrong base", "wrong scope", "unapproved path", "held path", "unselected", "disabled", "paid route", "different signer", "revoked", "reader changed", "publisher as reader", "disabled after read", "expiry during read", "cancelled", "ask", "blocked", "no repairs", "reader failed"} {
		t.Run(name, func(t *testing.T) {
			// Copy the editor-approved test policy. Changes here never reach disk.
			s := base
			policy := *base.Config.Repositories[0].Release
			d := *policy.Delegation
			trial := *d.Trial
			d.Trial = &trial
			policy.Delegation = &d
			reader := github.ServiceReader{App: app(41), BinarySHA256: digest("binary"), PublicSHA256: digest("reader")}
			trial.Signing = &TrialSigning{Reader: &reader, Reviewer: app(policy.Reviews.Code.AppID), ReviewerKey: digest("reviewer"), PublisherKey: digest("publisher")}
			pull := req.Pull
			s.Config.Involvement = Involvement{"repair": "automatic"}
			s.Config.Connections = []Connection{{ID: "fixture", Enabled: true, RouteID: SyntheticRoute}}
			s.Config.Repositories = []Repository{{Scope: pull.Scope, Release: &policy, Selection: "fixture", Allowed: []string{"fixture"}}}
			now := time.Now().UTC()
			g := contracts.DraftRepairGrant{Version: 1, Repository: *policy.GitHub, ManifestSHA256: digest("manifest"), Issue: req.Issue, CriteriaSHA256: req.Criteria, SettingsRevision: s.Revision, Service: d.Service, Attempts: 2, CorrectionSHA256: digest("correction"), Check: contracts.ReviewCheck{Name: "check", AppID: 15368}}
			delivery := contracts.DeliveryTarget{ConfigSHA256: digest("config"), TaskSHA256: digest("task"), File: "docs/trials/percent.py", RepairGrant: g}
			e := contracts.Enrollment{SchemaVersion: contracts.Version, Scope: pull.Scope, BaseRevision: pull.Base, Delivery: &delivery, EpochID: "epoch", IssuedAt: now.Add(-time.Hour), ExpiresAt: now.Add(time.Hour), RepositoryPath: "/fixture", EvidenceRoot: "/evidence", TemporalAddress: "localhost:7233", Namespace: "default"}
			trial.Repair = &TrialRepairScope{EpochID: e.EpochID, IssuedAt: e.IssuedAt, ExpiresAt: e.ExpiresAt, File: delivery.File, TaskSHA256: delivery.TaskSHA256, ManifestSHA256: g.ManifestSHA256, CorrectionSHA256: g.CorrectionSHA256, Check: g.Check}
			if name == "current" {
				checkTrialProbe(t, s, pull.Scope, now)
				checkRepairPolicyEdits(t, s)
				checkLocalHandoff(t, s, e, now)
				checkRepairAcceptance(t, s, req, observerKey, now)
				checkServiceRepair(t, s, e, pull, ownerKey, serviceKey, now)
			}
			wantReads := 0
			switch name {
			case "legacy grant":
				trial.Repair = nil
			case "other correction":
				delivery.RepairGrant.CorrectionSHA256 = digest("other")
			case "other manifest":
				delivery.RepairGrant.ManifestSHA256 = digest("other")
			case "other task":
				delivery.TaskSHA256 = digest("other")
			case "other file":
				delivery.File = "docs/trials/other.py"
			case "other epoch":
				e.EpochID = "other"
			case "extended":
				e.ExpiresAt = e.ExpiresAt.Add(time.Minute)
			case "other producer":
				delivery.RepairGrant.Check.AppID++
			case "other check":
				delivery.RepairGrant.Check.Name = "Go checks"
			case "missing opt-in":
				delivery.RepairGrant = contracts.DraftRepairGrant{}
			case "expired":
				now = e.ExpiresAt
			case "wrong issue":
				delivery.RepairGrant.Issue++
			case "wrong base":
				pull.Base = digest("new")
			case "wrong scope":
				pull.Scope.ProjectID = "other"
			case "unapproved path":
				delivery.File = "docs/other/percent.py"
			case "held path":
				policy.SoloHoldPaths = []string{"docs/trials"}
			case "unselected":
				s.Config.Repositories[0].Selection = ""
			case "disabled":
				s.Config.Connections[0].Enabled = false
			case "paid route":
				s.Config.Connections[0].RouteID = BrokerRoute
				s.Config.Connections[0].CredentialRef = BrokerKeyRef
			case "different signer":
				delivery.RepairGrant.Service = d.Observer
			case "publisher as reader":
				reader.App = trial.Publisher
			case "ask":
				s.Config.Repositories[0].Involvement = Involvement{"repair": "ask"}
			case "blocked":
				s.Config.Involvement["repair"] = "block"
			case "no repairs":
				s.Config.Budget = &contracts.BudgetPolicy{Installation: contracts.BudgetLimits{Warning: 80}, Providers: map[string]contracts.BudgetLimits{}, Repositories: []contracts.RepositoryBudget{}}
			default:
				wantReads = 1
			}
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, delivery)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			reads := 0
			proof := github.DraftCI{ChecksSHA256: digest("proof")}
			got, err := observeRepairCI(ctx, e, pull, digest("publication"), func() (Snapshot, error) { return s, nil }, func() time.Time { return now },
				func(_ context.Context, target github.DelegatedTarget, pin github.ServiceReader) (github.DraftCI, error) {
					reads++
					if target.Pull != req.Pull || target.Repository != g.Repository || pin != reader {
						t.Fatal("incorrect target")
					}
					switch name {
					case "revoked":
						s.Revision = digest("replacement")
					case "reader changed":
						reader.PublicSHA256 = digest("replacement")
					case "disabled after read":
						s.Config.Connections[0].Enabled = false
					case "expiry during read":
						now = e.ExpiresAt
					case "cancelled":
						cancel()
					case "reader failed":
						return proof, ErrDenied
					}
					return proof, nil
				})
			if reads != wantReads {
				t.Fatalf("reads=%d expected %d, err=%v", reads, wantReads, err)
			}
			if name == "current" {
				if err != nil || got != proof {
					t.Fatal("valid read failed", err)
				}
				for _, stage := range []string{"push", "draft", "ready", "request_reviews"} {
					t.Run(stage, func(t *testing.T) {
						local := s
						prev := trial.RequestReviews
						defer func() { trial.RequestReviews = prev }()
						trial.RequestReviews = true
						local.Config.Repositories = []Repository{s.Config.Repositories[0]}
						local.Config.Involvement = Involvement{"repair": "automatic"}
						other := "push"
						if stage == other {
							other = "draft"
						}
						check := func(label string, want bool) {
							t.Helper()
							_, err := local.RepairWritePolicy(e, stage, now)
							if (err == nil) != want {
								t.Fatalf("%s: %v", label, err)
							}
						}
						check("default", false)
						local.Config.Involvement[other] = "automatic"
						check("other stage only", false)
						local.Config.Involvement[stage] = "automatic"
						check("explicit opt-in", true)
						trial.RequestReviews = false
						check("no signed review requests", stage == "push" || stage == "draft")
						trial.RequestReviews = true
						local.Config.Repositories[0].Involvement = Involvement{stage: "ask"}
						check("repo ask", false)
						local.Config.Repositories[0].Involvement[stage] = "block"
						check("repo hold", false)
						local.Config.Repositories[0].Involvement[stage] = "automatic"
						local.Config.Involvement[stage] = "block"
						check("installation hold", false)
						local.Config.Involvement[stage] = "automatic"
						local.Config.Involvement["repair"] = "ask"
						check("repair permission withdrawn", false)
					})
				}
				if _, err := s.RepairWritePolicy(e, "merge", now); err == nil {
					t.Fatal("granted an unrelated stage")
				}
			} else if err == nil || got != (github.DraftCI{}) {
				t.Fatal("released stale evidence")
			}
		})
	}
}

func checkRepairPolicyEdits(t *testing.T, approved Snapshot) {
	t.Helper()
	prior := *approved.Config.Repositories[0].Release.Delegation.Trial.Repair
	for _, change := range []string{"remove", "correction", "task", "check", "expiry", "invalid check", "invalid window", "invalid file"} {
		t.Run(change, func(t *testing.T) {
			config := approved.Config
			config.Repositories = []Repository{approved.Config.Repositories[0]}
			release := *config.Repositories[0].Release
			config.Repositories[0].Release = &release
			delegation := *release.Delegation
			release.Delegation = &delegation
			trial := *delegation.Trial
			delegation.Trial = &trial
			pin := prior
			trial.Repair = &pin
			switch change {
			case "remove":
				trial.Repair = nil
			case "correction":
				pin.CorrectionSHA256 = contracts.SHA256([]byte("different correction"))
			case "task":
				pin.TaskSHA256 = contracts.SHA256([]byte("different task"))
			case "check":
				pin.Check.Name = "Go checks"
			case "expiry":
				pin.ExpiresAt = pin.ExpiresAt.Add(time.Minute)
			case "invalid check":
				pin.Check = release.Reviews.Security
			case "invalid window":
				pin.ExpiresAt = pin.IssuedAt.Add(25 * time.Hour)
			case "invalid file":
				pin.File = "docs/other/percent.py"
			}
			edits, err := PreviewPolicyChanges(approved, config)
			if change == "invalid check" || change == "invalid window" || change == "invalid file" {
				if err == nil {
					t.Fatal("accepted invalid repair scope")
				}
				return
			}
			if err != nil || len(edits) != 1 || edits[0].Principal != release.PolicyEditor.Principal || verifyPolicyChanges(approved, config, nil) == nil {
				t.Fatalf("missing policy editor check: %v", err)
			}
		})
	}
}

func checkRepairAcceptance(t *testing.T, s Snapshot, req AcceptanceRequest, key ed25519.PrivateKey, now time.Time) {
	t.Helper()
	d := s.Config.Repositories[0].Release.Delegation
	prior := d.Trial
	defer func() { d.Trial = prior }()
	trial := *prior
	repair := *trial.Repair
	trial.Repair = &repair
	trial.RequestReviews = true
	d.Trial = &trial
	task, _, err := contracts.RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := contracts.Digest(task)
	if err != nil {
		t.Fatal(err)
	}
	repair.TaskSHA256 = pin
	s.Config.Involvement = Involvement{"repair": "automatic", "ready": "automatic", "review": "automatic"}
	req.Revision = s.Revision
	if got, err := s.ObserverTask(req, now); err != nil || got != pin {
		t.Fatalf("repair selection: %v config %v", err, s.Config.Validate())
	}
	a, err := s.AttestAcceptance(req, contracts.SHA256([]byte("report")), key)
	if err != nil || a.Observation.Purpose != repairObserverPurpose {
		t.Fatalf("repair attestation: %v", err)
	}
	if _, err := s.CheckAcceptance(a); err != nil {
		t.Fatal(err)
	}
	target, err := s.AcceptedReviewTarget(a)
	if err != nil || target.Repair == nil || target.Repair.Task != pin || target.Repair.Report != a.Observation.Report || target.Repair.Publisher != trial.Publisher {
		t.Fatal("wrong accepted target", err)
	}
	t.Run("publication authority", func(t *testing.T) {
		prev := d.Merge
		defer func() { d.Merge = prev }()
		local := s
		local.Config.Repositories = []Repository{s.Config.Repositories[0]}
		local.Config.Involvement = Involvement{"repair": "automatic", "ready": "automatic", "review": "automatic", "request_reviews": "automatic", "merge": "automatic"}
		check := func(label string, want bool) {
			t.Helper()
			got, err := local.RepairPublicationTarget(a)
			if (err == nil) != want || want && got.Repair == nil {
				t.Fatal(label, err)
			}
		}
		d.Merge = "ask"
		check("private decision", false)
		d.Merge = "automatic"
		check("automatic", true)
		for _, stage := range []string{"review", "request_reviews", "merge"} {
			for _, hold := range []string{"ask", "block"} {
				local.Config.Repositories[0].Involvement = Involvement{stage: hold}
				check(stage+hold, false)
			}
			local.Config.Repositories[0].Involvement = nil
			delete(local.Config.Involvement, stage)
			check("default "+stage, false)
			local.Config.Involvement[stage] = "automatic"
		}
	})
	unsigned, err := s.AcceptanceTarget(req)
	if err != nil || unsigned.Repair != nil {
		t.Fatal("pending request gained review authority")
	}
	proof := contracts.SHA256([]byte("proof"))
	statement, err := delegatedStatement(*s.Config.Repositories[0].Release, a, proof)
	if err != nil {
		t.Fatal(err)
	}
	digest, err := contracts.Digest(statement)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := target.Repair.StatementFor(proof); err != nil || got != digest {
		t.Fatal("wrong service identity", err)
	}
	if _, err := target.Repair.StatementFor(""); err == nil {
		t.Fatal("empty proof")
	}
	for _, name := range []string{"legacy", "other session", "other report"} {
		b := a
		switch name {
		case "legacy":
			b.Observation.Purpose = "nwaf-independent-acceptance-v1"
		case "other session":
			b.Observation.Session = contracts.SHA256([]byte("wrong"))
		case "other report":
			b.Observation.Report = contracts.SHA256([]byte("changed"))
		}
		raw, err := json.Marshal(b.Observation)
		if err != nil {
			t.Fatal(err)
		}
		b.Signature = ed25519.Sign(key, raw)
		if _, err := s.AcceptedReviewTarget(b); err == nil {
			t.Fatal("derived target from " + name)
		}
		if _, err := s.CheckAcceptance(b); err == nil {
			t.Fatal("accepted " + name)
		}
	}
	if _, err := s.ObserverTask(req, repair.ExpiresAt); err == nil {
		t.Fatal("accepted expired scope")
	}
	for _, name := range []string{"other task", "no requests", "ready", "review"} {
		switch name {
		case "other task":
			repair.TaskSHA256 = contracts.SHA256([]byte("other"))
		case "no requests":
			trial.RequestReviews = false
		default:
			s.Config.Involvement[name] = "ask"
		}
		if _, err := s.ObserverTask(req, now); err == nil {
			t.Fatal("accepted " + name)
		}
		if _, err := s.CheckAcceptance(a); err == nil {
			t.Fatal("reused receipt after " + name)
		}
		repair.TaskSHA256 = pin
		trial.RequestReviews = true
		s.Config.Involvement = Involvement{"repair": "automatic", "ready": "automatic", "review": "automatic"}
	}
}
