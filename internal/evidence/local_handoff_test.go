package evidence

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestServiceHandoffRecord(t *testing.T) {
	for _, corrected := range []bool{false, true} {
		name := "original"
		if corrected {
			name = "corrected"
		}
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			store := Store{Root: t.TempDir()}
			if err := os.Chmod(store.Root, 0700); err != nil {
				t.Fatal(err)
			}
			pub, key, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			at := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
			until := at.Add(3 * time.Minute)
			hash := func(s string) string { return contracts.SHA256([]byte(s)) }
			original, _ := draftRepairEvidenceFixture()
			task, _, err := contracts.RepairTrialInputs()
			if err != nil {
				t.Fatal(err)
			}
			taskPin, _ := contracts.Digest(task)
			view := *original.Delivery.Receipt.Review
			view.File = task.File
			m := contracts.Manifest{SchemaVersion: contracts.Version, Scope: original.Scope, EpochID: "epoch", BaseRevision: view.BaseRevision,
				IssuedAt: at.Add(-time.Hour), TaskID: "task", SubmissionID: "submission", Message: "Check percent", DeliverCandidate: true}
			req, _ := contracts.Digest(m)
			g := contracts.DraftRepairGrant{Version: 1, Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "docs", ID: 12},
				LocalHandoff: contracts.LocalHandoffOptIn{Version: 1, Mode: contracts.HandoffOriginalAndCorrected}, ManifestSHA256: req,
				Issue: 3, CriteriaSHA256: hash("criteria"), SettingsRevision: hash("policy"), CorrectionSHA256: hash("correction"),
				Check: contracts.ReviewCheck{Name: "check", AppID: 15368}, Attempts: 2, Service: contracts.LocalReviewAuthority{Principal: "service", PublicKey: base64.StdEncoding.EncodeToString(pub)}}
			target := contracts.DeliveryTarget{ConfigSHA256: hash("config"), TaskSHA256: taskPin, File: view.File, RepairGrant: g}
			e := contracts.Enrollment{SchemaVersion: contracts.Version, Scope: m.Scope, BaseRevision: m.BaseRevision, Delivery: &target,
				EpochID: m.EpochID, IssuedAt: m.IssuedAt, ExpiresAt: at.Add(time.Hour), RepositoryPath: "/fixture", EvidenceRoot: store.Root, TemporalAddress: "localhost:7233", Namespace: "default"}
			e.TaskQueue = contracts.ExpectedDeliveryTaskQueue(e.EvidenceRoot, e.Scope, target)
			in := contracts.FixtureInput{Enrollment: e, Manifest: m, RequestDigest: req, InstallationID: hash("install"),
				Admission: &contracts.RunRef{WorkflowID: e.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ab"}}
			run := contracts.RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ac"}
			attempt := 1
			if corrected {
				attempt = 2
				r := contracts.DraftRepair{SchemaVersion: contracts.Version, OriginalRun: run, OriginalRequestSHA256: req, HandoffEvidenceSHA256: hash("handoff"), OriginalReview: view,
					Correction: "correction", AuthorizedAt: at.Add(-time.Minute), Deadline: at.Add(-time.Second),
					Feedback: contracts.DraftRepairFeedback{RepositoryID: "12", PullRequestID: "80", PullRequestNumber: "20", Kind: contracts.DraftRepairCheckFailure,
						EvidenceID: "100", EvidenceSHA256: hash("failure"), PublicationSHA256: hash("draft"), BaseRevision: m.BaseRevision, HeadRevision: view.CandidateRevision},
					Service: contracts.DraftRepairServiceDecision{Principal: g.Service.Principal, Check: g.Check, SettingsRevision: g.SettingsRevision}}
				payload, err := r.ServiceSigningBytes(e)
				if err != nil {
					t.Fatal(err)
				}
				r.Service.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))
				in.DraftRepair = &r
				run = contracts.RunRef{WorkflowID: r.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ad"}
				view.ParentRevision = view.CandidateRevision
				view.CandidateRevision = hash("new")[:len(view.BaseRevision)]
				view.Bundle.SHA256 = hash("corrected")
			}
			call := contracts.DeliveryCall{Scope: m.Scope, Run: run, RequestSHA256: req, BaseRevision: m.BaseRevision, ConfigSHA256: target.ConfigSHA256,
				File: view.File, TaskSHA256: taskPin, Stage: contracts.DeliveryReview, Attempt: attempt, IssuedAt: at.Add(-10 * time.Second), Deadline: at.Add(time.Minute),
				Candidate: view.CandidateRevision, Predecessor: view.VerificationSHA256, DraftRepair: in.DraftRepair}
			callPin, _ := contracts.Digest(call)
			digest, _ := contracts.Digest(view)
			receipt := contracts.DeliveryStageResult{CallSHA256: callPin, Outcome: contracts.DeliveryAccepted, Candidate: call.Candidate, EvidenceSHA256: digest, Review: &view}
			p := contracts.DeliveryProgress{Call: call, Receipt: &receipt, State: "WAITING_DECISION"}
			sign := func(when time.Time) contracts.LocalHandoffDecision {
				s, err := contracts.PrepareLocalHandoff(in, p, until, when)
				if err != nil {
					t.Fatal(err)
				}
				raw, err := json.Marshal(s)
				if err != nil {
					t.Fatal(err)
				}
				return contracts.LocalHandoffDecision{Statement: s, Signature: base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))}
			}
			d, other := sign(at), sign(at.Add(time.Second))
			completed := func(service *contracts.LocalHandoffDecision, owner *contracts.DeliveryDecision) contracts.Admission {
				c := call
				c.Stage, c.IssuedAt, c.Deadline = contracts.DeliveryHandoff, at.Add(time.Second), until
				c.Predecessor, c.ServiceHandoff, c.Decision = digest, service, owner
				r := receipt
				r.CallSHA256, _ = contracts.Digest(c)
				r.Artifact = &view.Bundle
				return contracts.Admission{SchemaVersion: contracts.Version, Scope: m.Scope, EpochID: e.EpochID, Run: run,
					TaskID: m.TaskID, SubmissionID: m.SubmissionID, RequestDigest: req, State: "SUCCEEDED", DraftRepair: in.DraftRepair,
					Delivery: &contracts.DeliveryProgress{Call: c, State: "SUCCEEDED", Receipt: &r}}
			}
			accepted := completed(&d, nil)
			if store.VerifyFinalHandoff(ctx, in, accepted) == nil {
				t.Fatal("restored from the completion without the retained decision")
			}
			if store.VerifyServiceHandoff(ctx, in, d) == nil {
				t.Fatal("missing record verified")
			}
			unrelated := Store{Root: t.TempDir()}
			if err := os.Chmod(unrelated.Root, 0700); err != nil {
				t.Fatal(err)
			}
			if unrelated.RecordServiceHandoff(ctx, in, p, d, until, at) == nil {
				t.Fatal("wrote to the wrong evidence store")
			}
			bad := d
			bad.Signature = other.Signature
			if store.RecordServiceHandoff(ctx, in, p, bad, until, at) == nil {
				t.Fatal("retained unrelated signature")
			}
			var workers sync.WaitGroup
			for range 4 {
				workers.Go(func() {
					if err := store.RecordServiceHandoff(ctx, in, p, d, until, at); err != nil {
						t.Error(err)
					}
				})
			}
			workers.Wait()
			fresh := Store{Root: store.Root}
			if fresh.RecordServiceHandoff(ctx, in, p, other, until, at.Add(time.Second)) == nil || fresh.VerifyServiceHandoff(ctx, in, other) == nil {
				t.Fatal("replaced retained signature")
			}
			resumed, err := fresh.ResumeServiceHandoff(ctx, in, p, until, at.Add(time.Second))
			if err != nil || resumed != d {
				t.Fatal("resume", err)
			}
			if _, err := fresh.ResumeServiceHandoff(ctx, in, p, until, until); err == nil {
				t.Fatal("extended decision window")
			}
			if err := fresh.VerifyServiceHandoff(ctx, in, d); err != nil {
				t.Fatal("verify historical signature", err)
			}
			p.CancellationRequested = true
			if _, err := fresh.ResumeServiceHandoff(ctx, in, p, until, at); err == nil {
				t.Fatal("resumed cancelled handoff")
			}
			p.CancellationRequested = false
			scope, child, err := artifactDirs(e.Scope, e.EpochID, run)
			if err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(store.Root, scope, "service-handoff-"+child, artifactName)
			raw, err := os.ReadFile(file)
			var fields map[string]json.RawMessage
			if err != nil || json.Unmarshal(raw, &fields) != nil || fields["owner_uid"] != nil || fields["decision"] == nil {
				t.Fatal("incorrect attribution", err)
			}
			if err := unrelated.publish(ctx, scope, "service-handoff-"+child, raw, len(raw)); err != nil {
				t.Fatal(err)
			}
			if unrelated.VerifyServiceHandoff(ctx, in, d) == nil {
				t.Fatal("verified in a different store")
			}
			if _, err := unrelated.ResumeServiceHandoff(ctx, in, p, until, at); err == nil {
				t.Fatal("resumed from a different store")
			}
			var record serviceHandoffRecord
			if json.Unmarshal(raw, &record) != nil || record.Decision != d {
				t.Fatal("missing service record")
			}
			admission := contracts.Admission{SchemaVersion: contracts.Version, Scope: e.Scope, EpochID: e.EpochID, Run: run, RequestDigest: req}
			owner := contracts.DeliveryDecision{ID: "owner", Action: contracts.DeliveryApprove, Run: run, RequestSHA256: req, Candidate: call.Candidate, EvidenceSHA256: digest, FindingsSHA256: hash("owner")}
			if owner.Validate() != nil || fresh.VerifyReview(ctx, admission, owner) == nil {
				t.Fatal("service evidence counted as owner findings")
			}
			if err := fresh.VerifyFinalHandoff(ctx, in, accepted); err != nil {
				t.Fatal("restore historical handoff", err)
			}
			if completed(&other, nil).Delivery.Validate(in, run) != nil || fresh.VerifyFinalHandoff(ctx, in, completed(&other, nil)) == nil {
				t.Fatal("did not distinguish two valid signatures for the same review")
			}
			if !corrected {
				accepted.Artifact = &contracts.Artifact{SHA256: hash("completed evidence")}
				repair := contracts.DraftRepair{OriginalRun: run, OriginalRequestSHA256: req, OriginalReview: view, HandoffEvidenceSHA256: accepted.Artifact.SHA256}
				if repair.CheckOriginalHistory(accepted) != nil || repair.CheckOriginal(accepted) == nil {
					t.Fatal("reading a service handoff must not enable a new draft repair")
				}
			}
			supervised := completed(nil, &owner)
			if fresh.VerifyFinalHandoff(ctx, in, supervised) == nil {
				t.Fatal("replaced missing owner evidence with a service record")
			}
			if err := fresh.RecordReview(ctx, supervised, 501, contracts.OperatorReview{Decision: owner, Findings: "owner"}); err != nil {
				t.Fatal(err)
			}
			if err := fresh.VerifyFinalHandoff(ctx, in, supervised); err != nil {
				t.Fatal("owner evidence lost", err)
			}
			if fresh.VerifyFinalHandoff(ctx, in, completed(&d, &owner)) == nil {
				t.Fatal("accepted mixed authority")
			}
			record.Pending.Receipt.Review.Bundle.Size++
			raw, err = json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, raw, 0600); err != nil {
				t.Fatal(err)
			}
			if fresh.VerifyServiceHandoff(ctx, in, d) == nil || fresh.VerifyFinalHandoff(ctx, in, accepted) == nil {
				t.Fatal("modified evidence verified")
			}
			if _, err := fresh.ResumeServiceHandoff(ctx, in, p, until, at); err == nil {
				t.Fatal("modified evidence resumed")
			}
		})
	}
}
