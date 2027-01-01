package contracts

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"time"
)

// LocalHandoffStatement is the ADR-0038 service approval for one bundle.
// Keep it separate from DeliveryDecision and the owner's retained findings.
// PendingSHA256 includes the review call, receipt and any clarification.
type LocalHandoffStatement struct {
	Purpose          string    `json:"purpose"`
	Principal        string    `json:"principal"`
	SettingsRevision string    `json:"settings_revision"`
	InstallationID   string    `json:"installation_id"`
	Scope            Scope     `json:"scope"`
	EnrollmentSHA256 string    `json:"enrollment_sha256"`
	ManifestSHA256   string    `json:"manifest_sha256"`
	Admission        RunRef    `json:"admission"`
	Run              RunRef    `json:"run"`
	Attempt          int       `json:"attempt"`
	BaseRevision     string    `json:"base_revision"`
	ParentRevision   string    `json:"parent_revision"`
	Candidate        string    `json:"candidate_revision"`
	PendingSHA256    string    `json:"pending_sha256"`
	EvidenceSHA256   string    `json:"evidence_sha256"`
	BundleSHA256     string    `json:"bundle_sha256"`
	RepairSHA256     string    `json:"repair_sha256,omitempty"`
	AuthorizedAt     time.Time `json:"authorized_at"`
	Deadline         time.Time `json:"deadline"`
}

type LocalHandoffDecision struct {
	Statement LocalHandoffStatement `json:"statement"`
	Signature string                `json:"signature"`
}

// PrepareLocalHandoff derives the exact message from the admitted child and
// its pending review. Callers must independently establish the live policy,
// reservation, Git and verifier evidence. No caller-provided message is signed.
// deadline is the workflow decision deadline, not the review activity timeout.
func PrepareLocalHandoff(in FixtureInput, pending DeliveryProgress, deadline, at time.Time) (LocalHandoffStatement, error) {
	var empty LocalHandoffStatement
	e, m, c := in.Enrollment, in.Manifest, pending.Call
	if !canonicalTime(at) || !canonicalTime(deadline) || !at.Before(deadline) || deadline.After(e.ExpiresAt) ||
		at.Before(c.IssuedAt) || c.IssuedAt.Before(m.IssuedAt) || deadline.Sub(c.IssuedAt) > DeliveryWindow ||
		m.Validate(e, at) != nil || !m.DeliverCandidate || e.Delivery == nil || !IsDigest(in.InstallationID) ||
		in.Admission == nil || in.Admission.WorkflowID != e.WorkflowID() || !temporalRunID.MatchString(in.Admission.RunID) ||
		in.Admission.RunID == c.Run.RunID {
		return empty, Reject(CodeConflict, "local handoff requires the installed admission and its current decision window")
	}
	g := e.Delivery.RepairGrant
	if g.LocalHandoff == (LocalHandoffOptIn{}) || g.ManifestSHA256 != in.RequestDigest ||
		pending.State != "WAITING_DECISION" || pending.CancellationRequested || pending.Question != nil || pending.QuestionSHA256 != "" ||
		c.Stage != DeliveryReview || pending.Receipt == nil || pending.Receipt.Outcome != DeliveryAccepted ||
		pending.Validate(in, c.Run) != nil || pending.Receipt.Review == nil {
		return empty, Reject(CodeConflict, "local handoff requires an opted-in, accepted review awaiting a decision")
	}
	parent, repairSHA := c.BaseRevision, ""
	var original *RunRef
	if r := in.DraftRepair; r != nil {
		if g.LocalHandoff.Mode != HandoffOriginalAndCorrected || r.Service == (DraftRepairServiceDecision{}) || c.Attempt != 2 {
			return empty, Reject(CodeConflict, "correction requires the paired opt-in and an admitted service repair")
		}
		original = &r.OriginalRun
		parent = r.OriginalReview.CandidateRevision
		pin, err := Digest(r)
		if err != nil {
			return empty, err
		}
		repairSHA = pin
	} else if c.Attempt != 1 {
		return empty, Reject(CodeConflict, "a prepublication retry is outside the original handoff grant")
	}
	if !m.CheckChildRun(c.Run, original) || c.Candidate == parent || c.Candidate == c.BaseRevision ||
		!gitID.MatchString(c.BaseRevision) || !gitID.MatchString(c.Candidate) || !gitID.MatchString(parent) ||
		len(c.Candidate) != len(c.BaseRevision) || len(parent) != len(c.BaseRevision) {
		return empty, Reject(CodeConflict, "local handoff differs from the admitted child or candidate lineage")
	}
	enrollment, err := Digest(e)
	if err != nil {
		return empty, err
	}
	progress, err := Digest(pending)
	if err != nil {
		return empty, err
	}
	return LocalHandoffStatement{
		Purpose: "nwaf-local-handoff-v1", Principal: g.Service.Principal, SettingsRevision: g.SettingsRevision,
		InstallationID: in.InstallationID, Scope: e.Scope, EnrollmentSHA256: enrollment, ManifestSHA256: in.RequestDigest,
		Admission: *in.Admission, Run: c.Run, Attempt: c.Attempt, BaseRevision: c.BaseRevision, ParentRevision: parent,
		Candidate: c.Candidate, PendingSHA256: progress, EvidenceSHA256: pending.Receipt.EvidenceSHA256,
		BundleSHA256: pending.Receipt.Review.Bundle.SHA256, RepairSHA256: repairSHA, AuthorizedAt: at, Deadline: deadline,
	}, nil
}

// VerifyPending uses the workflow's own deadline and clock. An expired
// statement cannot become a fresh approval by repeating the request.
func (d LocalHandoffDecision) VerifyPending(in FixtureInput, pending DeliveryProgress, deadline, now time.Time) error {
	s := d.Statement
	want, err := PrepareLocalHandoff(in, pending, deadline, s.AuthorizedAt)
	if err != nil || s != want || now.Before(s.AuthorizedAt) || !now.Before(deadline) {
		return Reject(CodeConflict, "service decision differs from the pending local handoff")
	}
	return d.verifySignature(in.Enrollment.Delivery.RepairGrant.Service.PublicKey)
}

func (d LocalHandoffDecision) verifySignature(publicKey string) error {
	key, err := base64.StdEncoding.Strict().DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return Reject(CodeConflict, "invalid handoff service key")
	}
	payload, err := json.Marshal(d.Statement)
	if err != nil {
		return err
	}
	sig, err := base64.StdEncoding.Strict().DecodeString(d.Signature)
	if err != nil || base64.StdEncoding.EncodeToString(sig) != d.Signature || !ed25519.Verify(key, payload, sig) {
		return Reject(CodeConflict, "local handoff signature differs from the enrolled review service")
	}
	return nil
}

// matchesServiceHandoff checks the shape of a historical call. A well-formed
// call alone does not authenticate a decision or permit a new effect.
func (c DeliveryCall) matchesServiceHandoff() bool {
	d := c.ServiceHandoff
	s := d.Statement
	if c.Stage != DeliveryHandoff || c.Decision != nil || c.File != RepairTrialFile ||
		s.Purpose != "nwaf-local-handoff-v1" || !IsSlug(s.Principal) || !IsDigest(s.SettingsRevision) ||
		!IsDigest(s.PendingSHA256) || !IsDigest(s.BundleSHA256) || !IsDigest(s.EvidenceSHA256) || d.Signature == "" ||
		c.Scope != s.Scope || c.Run != s.Run || c.RequestSHA256 != s.ManifestSHA256 || c.Attempt != s.Attempt ||
		c.Candidate != s.Candidate || c.BaseRevision != s.BaseRevision || c.Predecessor != s.EvidenceSHA256 ||
		!canonicalTime(s.AuthorizedAt) || !canonicalTime(s.Deadline) || c.IssuedAt.Before(s.AuthorizedAt) ||
		c.Deadline.After(s.Deadline) {
		return false
	}
	if c.DraftRepair == nil {
		return c.Attempt == 1 && s.ParentRevision == c.BaseRevision && s.RepairSHA256 == ""
	}
	pin, err := Digest(c.DraftRepair)
	return err == nil && c.Attempt == 2 && c.DraftRepair.Service.Signature != "" &&
		s.ParentRevision == c.DraftRepair.OriginalReview.CandidateRevision && s.RepairSHA256 == pin
}

// verifyHistory checks a completed or in-flight call against trusted child
// inputs at the signed time. Restore also checks the retained pending review.
func (d LocalHandoffDecision) verifyHistory(in FixtureInput) error {
	s, e := d.Statement, in.Enrollment
	var original *RunRef
	if in.DraftRepair != nil {
		original = &in.DraftRepair.OriginalRun
	}
	pin, err := Digest(e)
	if err != nil || e.Delivery == nil || in.Manifest.Validate(e, s.AuthorizedAt) != nil ||
		pin != s.EnrollmentSHA256 || !IsDigest(in.InstallationID) || s.InstallationID != in.InstallationID ||
		in.Admission == nil || s.Admission != *in.Admission || s.Admission.WorkflowID != e.WorkflowID() ||
		!temporalRunID.MatchString(s.Admission.RunID) || s.Admission.RunID == s.Run.RunID ||
		!in.Manifest.CheckChildRun(s.Run, original) || s.Deadline.After(e.ExpiresAt) || s.Deadline.Sub(s.AuthorizedAt) > DeliveryWindow {
		return Reject(CodeConflict, "service handoff differs from the admitted installation or workflow")
	}
	g := e.Delivery.RepairGrant
	if g.LocalHandoff == (LocalHandoffOptIn{}) || in.DraftRepair != nil && g.LocalHandoff.Mode != HandoffOriginalAndCorrected ||
		g.Service.Principal != s.Principal || g.SettingsRevision != s.SettingsRevision || g.ManifestSHA256 != s.ManifestSHA256 {
		return Reject(CodeConflict, "service handoff differs from its grant")
	}
	return d.verifySignature(g.Service.PublicKey)
}
