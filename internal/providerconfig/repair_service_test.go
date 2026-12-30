package providerconfig

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

func checkServiceRepair(t *testing.T, base Snapshot, e contracts.Enrollment, pull contracts.ReviewPullIdentity, owner, service ed25519.PrivateKey, now time.Time) {
	t.Helper()
	hash := func(text string) string { return contracts.SHA256([]byte(text)) }
	for _, name := range []string{"approved", "changed CI", "other pull", "unavailable", "changed policy", "expired during read", "wrong signer", "wrong installation", "wrong pin", "unknown correction", "changed issue", "stale handoff", "extended deadline", "unapproved task", "lost reply", "repeated call", "different config", "cancelled delivery", "other epoch"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			e := e
			delivery := *e.Delivery
			e.Delivery = &delivery
			g := &delivery.RepairGrant
			m := contracts.Manifest{SchemaVersion: contracts.Version, Scope: e.Scope, BaseRevision: e.BaseRevision, IssuedAt: e.IssuedAt, EpochID: e.EpochID, TaskID: "task", SubmissionID: "submit", Message: "Check percentage", DeliverCandidate: true}
			g.ManifestSHA256, _ = contracts.Digest(m)
			config := base.Config
			config.Repositories = []Repository{base.Config.Repositories[0]}
			p := *config.Repositories[0].Release
			config.Repositories[0].Release = &p
			d := *p.Delegation
			trial := *d.Trial
			pin := *trial.Repair
			pin.ManifestSHA256 = g.ManifestSHA256
			trial.Repair = &pin
			d.Trial = &trial
			p.Delegation = nil
			_, err := Save(ctx, dir, "", config)
			if err != nil {
				t.Fatal(err)
			}
			prev, err := Load(dir)
			if err != nil {
				t.Fatal(err)
			}
			p.Delegation = &d
			edits, err := PreviewPolicyChanges(prev, config)
			if err != nil || len(edits) != 1 {
				t.Fatal("policy preview", err)
			}
			raw, err := base64.StdEncoding.DecodeString(edits[0].Message)
			if err != nil {
				t.Fatal(err)
			}
			active, err := SaveWithPolicyApprovals(ctx, dir, prev.Revision, config, []PolicyApproval{{Scope: e.Scope, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(owner, raw))}})
			if err != nil {
				t.Fatal(err)
			}
			g.SettingsRevision = active.Revision
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, delivery)
			id := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ab"}
			h := hash("proof")
			view := contracts.DeliveryReviewInput{BaseRevision: pull.Base, CandidateRevision: pull.Head, Tree: h, File: delivery.File, BlobSHA256: h, ProposalSHA256: h, VerificationSHA256: h, ObservedSHA256: h, Bundle: contracts.Artifact{RelativePath: "snapshot/candidate.bundle", Size: 7, SHA256: h}}
			proof, _ := contracts.Digest(view)
			approval := contracts.DeliveryDecision{ID: "review", Action: contracts.DeliveryApprove, Candidate: pull.Head, Run: id, RequestSHA256: g.ManifestSHA256, EvidenceSHA256: proof, FindingsSHA256: h}
			call := contracts.DeliveryCall{Scope: e.Scope, Run: id, RequestSHA256: g.ManifestSHA256, BaseRevision: e.BaseRevision, ConfigSHA256: delivery.ConfigSHA256, File: delivery.File, TaskSHA256: delivery.TaskSHA256, Stage: contracts.DeliveryHandoff, Attempt: 1, IssuedAt: now.Add(-time.Second), Deadline: now.Add(time.Second), Candidate: pull.Head, Predecessor: proof, Decision: &approval}
			callHash, _ := contracts.Digest(call)
			receipt := contracts.DeliveryStageResult{CallSHA256: callHash, Outcome: contracts.DeliveryAccepted, Candidate: pull.Head, EvidenceSHA256: proof, Review: &view, Artifact: &view.Bundle}
			a := contracts.Admission{SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: e.EpochID, TaskID: m.TaskID, SubmissionID: m.SubmissionID, Run: id, RequestDigest: g.ManifestSHA256, State: "SUCCEEDED", Artifact: &view.Bundle, Delivery: &contracts.DeliveryProgress{State: "SUCCEEDED", Call: call, Receipt: &receipt}}
			feedback := contracts.DraftRepairFeedback{RepositoryID: "2", PullRequestID: "12", PullRequestNumber: "5", EvidenceID: "100", Kind: contracts.DraftRepairCheckFailure, PublicationSHA256: h, EvidenceSHA256: h, BaseRevision: pull.Base, HeadRevision: pull.Head}
			decision, err := contracts.PrepareServiceRepair(e, m, a, pull, h, feedback, "correction", now)
			if err != nil {
				t.Fatal(err)
			}
			req := RepairServiceRequest{e, m, a, pull, decision}
			wire, err := json.Marshal(req)
			if err != nil || jsoninput.DecodeDraftRepair(wire, &req, func() bool { return req.Decision.Service.Principal != "" }) != nil || req.Validate(now) != nil {
				t.Fatal("invalid signed request fixture", err)
			}
			app, key := trial.Signing.Reviewer, trial.Signing.ReviewerKey
			when := now
			switch name {
			case "different config":
				req.Enrollment.Delivery.ConfigSHA256 = hash("replacement")
			case "cancelled delivery":
				req.Original.Delivery.CancellationRequested = true
			case "other epoch":
				req.Enrollment.EpochID = "different"
			case "wrong installation":
				app.InstallationID++
			case "wrong pin":
				key = hash("other")
			case "unknown correction":
				req.Decision.Correction += " more"
			case "changed issue":
				g.Issue++
				req.Enrollment.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, delivery)
			case "stale handoff":
				req.Original.State = "FAILED"
			case "extended deadline":
				req.Decision.Deadline = req.Decision.Deadline.Add(time.Second)
			case "unapproved task":
				g.ManifestSHA256 = hash("other")
			}
			calls := 0
			sign := func(authority contracts.LocalReviewAuthority, b []byte) ([]byte, error) {
				calls++
				if authority != d.Service {
					t.Fatal("wrong service identity")
				}
				if name == "wrong signer" {
					return ed25519.Sign(owner, b), nil
				}
				if name == "lost reply" {
					return nil, errors.New("lost reply")
				}
				return ed25519.Sign(service, b), nil
			}
			observe := func(intent github.TrialWriteIntent, marker string) (contracts.ReviewPullIdentity, contracts.DraftRepairFeedback, error) {
				id, observed := pull, feedback
				if !contracts.IsDigest(marker) || intent.Head != pull.Head || intent.Operation != "draft" || intent.Issue != trial.Issue {
					t.Fatal("bad draft request")
				}
				switch name {
				case "changed CI":
					observed.EvidenceSHA256 = hash("another check result")
				case "other pull":
					id.PullID++
				case "unavailable":
					return id, observed, ErrDenied
				case "expired during read":
					when = decision.Deadline
				case "changed policy":
					_, err := Save(ctx, dir, active.Revision, config)
					if err != nil {
						t.Fatal(err)
					}
				}
				return id, observed, nil
			}
			run := func() (string, error) {
				return authorizeServiceRepair(ctx, dir, req, app, key, sign, func() time.Time { return when }, observe)
			}
			sig, err := run()
			if name == "approved" || name == "repeated call" {
				decision.Service.Signature = sig
				if err != nil || decision.ValidateInput(e, m, a.RequestDigest) != nil {
					t.Fatalf("decision invalid: %v", err)
				}
			} else if sig != "" || err == nil {
				t.Fatal("released signature")
			}
			if name == "repeated call" || name == "lost reply" {
				if sig, err = run(); err == nil || sig != "" {
					t.Fatal("signed again")
				}
			}
			want := 0
			switch name {
			case "approved", "repeated call", "lost reply", "wrong signer":
				want = 1
			}
			if calls != want {
				t.Fatalf("got %d calls, want %d", calls, want)
			}
		})
	}
}
