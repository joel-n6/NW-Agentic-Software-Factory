package contracts

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"testing"
	"time"
)

func localHandoffFixture(t *testing.T, at time.Time, opt LocalHandoffOptIn, corrected bool) (FixtureInput, DeliveryProgress, ed25519.PrivateKey) {
	t.Helper()
	hash := func(s string) string { return SHA256([]byte(s)) }
	pub, key, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	scope := Scope{ProjectID: "factory", RepositoryID: "fixture", SourceID: "github"}
	m := Manifest{SchemaVersion: Version, Scope: scope, EpochID: "epoch", BaseRevision: hash("base"), IssuedAt: at.Add(-time.Hour), TaskID: "percentage", SubmissionID: "submit", Message: "Check percent", DeliverCandidate: true}
	task, _, err := RepairTrialInputs()
	if err != nil {
		t.Fatal(err)
	}
	pin, err := Digest(task)
	if err != nil {
		t.Fatal(err)
	}
	request, _ := Digest(m)
	grant := DraftRepairGrant{LocalHandoff: opt, Version: 1, ManifestSHA256: request, Repository: PublicGitHubRepository{Owner: "fixture", Name: "docs", ID: 2},
		Issue: 3, CriteriaSHA256: hash("criteria"), SettingsRevision: hash("settings"), CorrectionSHA256: hash("correction"),
		Check: ReviewCheck{Name: "check", AppID: 15368}, Attempts: 2, Service: LocalReviewAuthority{Principal: "service", PublicKey: base64.StdEncoding.EncodeToString(pub)}}
	target := DeliveryTarget{RepairGrant: grant, ConfigSHA256: hash("config"), File: task.File, TaskSHA256: pin}
	e := Enrollment{SchemaVersion: Version, Scope: scope, EpochID: m.EpochID, IssuedAt: m.IssuedAt, ExpiresAt: at.Add(time.Hour),
		BaseRevision: m.BaseRevision, RepositoryPath: "/fixture", EvidenceRoot: "/evidence", TemporalAddress: "localhost:7233", Namespace: "default", Delivery: &target}
	e.TaskQueue = ExpectedDeliveryTaskQueue(e.EvidenceRoot, scope, target)
	in := FixtureInput{Enrollment: e, Manifest: m, RequestDigest: request, InstallationID: hash("installation"),
		Admission: &RunRef{WorkflowID: e.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789aa"}}
	run := RunRef{WorkflowID: m.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ab"}
	review := DeliveryReviewInput{BaseRevision: m.BaseRevision, CandidateRevision: hash("candidate"), Tree: hash("tree"), File: task.File,
		BlobSHA256: hash("blob"), ProposalSHA256: hash("proposal"), VerificationSHA256: hash("verification"), ObservedSHA256: hash("observed"),
		Bundle: Artifact{RelativePath: "candidate.bundle", Size: 7, SHA256: hash("bundle")}}
	attempt := 1
	if corrected {
		attempt = 2
		repair := DraftRepair{SchemaVersion: Version, OriginalRun: run, OriginalRequestSHA256: request, HandoffEvidenceSHA256: hash("first handoff"),
			OriginalReview: review, Correction: "correction", AuthorizedAt: at.Add(-10 * time.Minute), Deadline: at.Add(-9 * time.Minute),
			Feedback: DraftRepairFeedback{Kind: DraftRepairCheckFailure, RepositoryID: "2", PullRequestID: "12", PullRequestNumber: "5",
				EvidenceID: "100", PublicationSHA256: hash("publication"), EvidenceSHA256: hash("failure"), BaseRevision: m.BaseRevision, HeadRevision: review.CandidateRevision},
			Service: DraftRepairServiceDecision{Principal: grant.Service.Principal, Check: grant.Check, SettingsRevision: grant.SettingsRevision}}
		raw, err := repair.ServiceSigningBytes(e)
		if err != nil {
			t.Fatal(err)
		}
		repair.Service.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))
		if err := repair.ValidateInput(e, m, request); err != nil {
			t.Fatal(err)
		}
		in.DraftRepair = &repair
		run = RunRef{WorkflowID: repair.WorkflowID(), RunID: "01234567-1234-1234-1234-0123456789ac"}
		review.ParentRevision = review.CandidateRevision
		review.CandidateRevision = hash("correction")
		review.Bundle.SHA256 = hash("corrected bundle")
		review.Tree = hash("successor tree")
		review.BlobSHA256 = hash("successor blob")
		review.ProposalSHA256 = hash("successor proposal")
		review.VerificationSHA256 = hash("successor verification")
		review.ObservedSHA256 = hash("successor observed")
	}
	// The review activity has finished. Its timeout is not the decision deadline.
	call := DeliveryCall{Scope: scope, Run: run, RequestSHA256: request, BaseRevision: m.BaseRevision, ConfigSHA256: target.ConfigSHA256,
		File: task.File, TaskSHA256: pin, Stage: DeliveryReview, Attempt: attempt, IssuedAt: at.Add(-5 * time.Minute), Deadline: at.Add(-4 * time.Minute),
		Candidate: review.CandidateRevision, Predecessor: review.VerificationSHA256, DraftRepair: in.DraftRepair}
	c, _ := Digest(call)
	evidence, _ := Digest(review)
	result := DeliveryStageResult{CallSHA256: c, Outcome: DeliveryAccepted, Candidate: call.Candidate, EvidenceSHA256: evidence, Review: &review}
	p := DeliveryProgress{Call: call, State: "WAITING_DECISION", Receipt: &result}
	if err := p.Validate(in, run); err != nil {
		t.Fatal(err)
	}
	return in, p, key
}

func TestLocalHandoffStatement(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	until := at.Add(time.Minute)
	first := LocalHandoffOptIn{1, HandoffOriginalOnly}
	paired := LocalHandoffOptIn{1, HandoffOriginalAndCorrected}
	for _, tc := range []struct {
		name               string
		opt                LocalHandoffOptIn
		corrected, allowed bool
	}{
		{"owner default", LocalHandoffOptIn{}, false, false},
		{"original", first, false, true},
		{"supervised correction", first, true, false},
		{"paired original", paired, false, true},
		{"paired correction", paired, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in, p, key := localHandoffFixture(t, at, tc.opt, tc.corrected)
			s, err := PrepareLocalHandoff(in, p, until, at)
			if !tc.allowed {
				if err == nil || s != (LocalHandoffStatement{}) {
					t.Fatal("unexpected service handoff")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			parent := in.Manifest.BaseRevision
			if tc.corrected {
				parent = in.DraftRepair.OriginalReview.CandidateRevision
			}
			if s.ParentRevision != parent || s.BundleSHA256 != p.Receipt.Review.Bundle.SHA256 || s.Principal != "service" ||
				(s.RepairSHA256 != "") != tc.corrected || s.Deadline != until || s.PendingSHA256 == "" {
				t.Fatal("lost candidate or service binding")
			}
			raw, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			d := LocalHandoffDecision{s, base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw))}
			wire, err := json.Marshal(d)
			var saved LocalHandoffDecision
			if err != nil || json.Unmarshal(wire, &saved) != nil || saved != d || saved.VerifyPending(in, p, until, at) != nil {
				t.Fatal("decision round trip", err)
			}
			if d.VerifyPending(in, p, until, until) == nil || d.VerifyPending(in, p, until, at.Add(-time.Second)) == nil ||
				d.VerifyPending(in, p, p.Call.Deadline, at) == nil || d.VerifyPending(in, p, until.Add(time.Second), at) == nil {
				t.Fatal("accepted a different decision window")
			}
			changed := in
			changed.InstallationID = SHA256([]byte("different installation"))
			if d.VerifyPending(changed, p, until, at) == nil {
				t.Fatal("wrong installation")
			}
			changed = in
			changed.Enrollment.Namespace = "other"
			if d.VerifyPending(changed, p, until, at) == nil {
				t.Fatal("wrong enrollment")
			}
			other := d
			other.Statement.Principal = "owner"
			if other.VerifyPending(in, p, until, at) == nil {
				t.Fatal("changed actor")
			}
			_, otherKey, err := ed25519.GenerateKey(nil)
			if err != nil {
				t.Fatal(err)
			}
			other = d
			other.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(otherKey, raw))
			if other.VerifyPending(in, p, until, at) == nil {
				t.Fatal("wrong signer")
			}
			p.Receipt.Review.Bundle.Size++
			p.Receipt.EvidenceSHA256, _ = Digest(p.Receipt.Review)
			if p.Validate(in, p.Call.Run) != nil || d.VerifyPending(in, p, until, at) == nil {
				t.Fatal("different valid bundle evidence")
			}
		})
	}
}

func TestLocalHandoffRequiresPendingServiceReview(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	paired := LocalHandoffOptIn{1, HandoffOriginalAndCorrected}
	for _, name := range []string{"no parent", "wrong parent", "no installation", "expired", "cancelled", "waiting", "question", "rejected", "wrong issue", "prepublication retry", "supervised repair", "different failure", "different child", "wrong parent revision"} {
		t.Run(name, func(t *testing.T) {
			corrected := name == "supervised repair" || name == "different failure" || name == "different child" || name == "wrong parent revision"
			in, p, _ := localHandoffFixture(t, at, paired, corrected)
			until := at.Add(time.Minute)
			switch name {
			case "no parent":
				in.Admission = nil
			case "wrong parent":
				in.Admission.WorkflowID = "other"
			case "no installation":
				in.InstallationID = ""
			case "expired":
				until = at
			case "cancelled":
				p.CancellationRequested = true
			case "waiting":
				p.State = "WAITING_CLARIFICATION"
			case "question":
				p.Question = &ClarificationQuestion{}
			case "rejected":
				p.Receipt.Outcome = DeliveryRejected
				p.Receipt.Review = nil
			case "wrong issue":
				in.Manifest.Message = "changed"
			case "prepublication retry":
				p.Call.Attempt = 2
			case "supervised repair":
				in.DraftRepair.Service = DraftRepairServiceDecision{}
				in.DraftRepair.OwnerUID = 42
			case "different failure":
				in.DraftRepair.Feedback.EvidenceID = "101"
			case "different child":
				p.Call.Run.WorkflowID = in.Manifest.WorkflowID()
			case "wrong parent revision":
				p.Receipt.Review.ParentRevision = in.Manifest.BaseRevision
				p.Receipt.EvidenceSHA256, _ = Digest(p.Receipt.Review)
			}
			p.Receipt.CallSHA256, _ = Digest(p.Call)
			if _, err := PrepareLocalHandoff(in, p, until, at); err == nil {
				t.Fatal("accepted invalid handoff")
			}
		})
	}
}

func TestLocalHandoffCompletedHistory(t *testing.T) {
	at := time.Date(2026, 12, 31, 10, 0, 0, 0, time.UTC)
	until := at.Add(time.Minute)
	for _, correction := range []bool{false, true} {
		mode := HandoffOriginalOnly
		if correction {
			mode = HandoffOriginalAndCorrected
		}
		t.Run(mode, func(t *testing.T) {
			in, p, key := localHandoffFixture(t, at, LocalHandoffOptIn{1, mode}, correction)
			s, err := PrepareLocalHandoff(in, p, until, at)
			if err != nil {
				t.Fatal(err)
			}
			payload, err := json.Marshal(s)
			if err != nil {
				t.Fatal(err)
			}
			signed := LocalHandoffDecision{s, base64.StdEncoding.EncodeToString(ed25519.Sign(key, payload))}
			// Recompute the receipt's call hash even after mutation. A
			// self-consistent result must still match the signed review.
			check := func(in FixtureInput, c DeliveryCall, view DeliveryReviewInput) error {
				pin, _ := Digest(c)
				evidence, _ := Digest(view)
				final := DeliveryProgress{State: "SUCCEEDED", Call: c, Receipt: &DeliveryStageResult{
					Outcome: DeliveryAccepted, Candidate: c.Candidate, CallSHA256: pin, EvidenceSHA256: evidence, Review: &view, Artifact: &view.Bundle}}
				return final.Validate(in, c.Run)
			}
			for _, name := range []string{"verified", "no approval", "both", "build", "before decision", "past deadline", "wrong parent", "same signer other decision", "different signature", "wrong admission", "missing installation", "changed grant", "different bundle", "changed review", "moved candidate"} {
				t.Run(name, func(t *testing.T) {
					actual, c, view, decision := in, p.Call, *p.Receipt.Review, signed
					c.Stage, c.IssuedAt, c.Deadline, c.Predecessor, c.ServiceHandoff = DeliveryHandoff, at, until, p.Receipt.EvidenceSHA256, &decision
					switch name {
					case "no approval":
						c.ServiceHandoff = nil
					case "both":
						c.Decision = &DeliveryDecision{ID: "owner", Action: DeliveryApprove, Run: c.Run, RequestSHA256: c.RequestSHA256,
							Candidate: c.Candidate, EvidenceSHA256: c.Predecessor, FindingsSHA256: SHA256([]byte("notes"))}
					case "build":
						c.Stage = DeliveryBuild
					case "before decision":
						c.IssuedAt = at.Add(-time.Second)
					case "past deadline":
						c.Deadline = until.Add(time.Second)
					case "wrong parent":
						decision.Statement.ParentRevision = SHA256([]byte("other parent"))
					case "same signer other decision":
						decision.Statement.AuthorizedAt = at.Add(-time.Second)
					case "different signature":
						decision.Signature = base64.StdEncoding.EncodeToString(ed25519.Sign(key, []byte("other")))
					case "wrong admission":
						actual.Admission = &RunRef{WorkflowID: in.Admission.WorkflowID, RunID: c.Run.RunID}
					case "missing installation":
						actual.InstallationID = ""
					case "changed grant":
						target := *in.Enrollment.Delivery
						target.RepairGrant.SettingsRevision = SHA256([]byte("new revision"))
						actual.Enrollment.Delivery = &target
						actual.Enrollment.TaskQueue = ExpectedDeliveryTaskQueue(actual.Enrollment.EvidenceRoot, c.Scope, target)
					case "different bundle":
						view.Bundle.SHA256 = SHA256([]byte("changed"))
					case "changed review":
						view.ObservedSHA256 = SHA256([]byte("other"))
						c.Predecessor, _ = Digest(view)
					case "moved candidate":
						c.Candidate = SHA256([]byte("new"))
						view.CandidateRevision = c.Candidate
						c.Predecessor, _ = Digest(view)
					}
					if err := check(actual, c, view); (err == nil) != (name == "verified") {
						t.Fatalf("unexpected validation result: %v", err)
					}
				})
			}
		})
	}
}
