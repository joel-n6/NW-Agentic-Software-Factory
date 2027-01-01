package contracts

import (
	"fmt"
	"strings"
	"time"
	"unicode"
)

const (
	DraftRepairApprovalWindow   = 5 * time.Minute
	DraftRepairCheckFailure     = "check_failure"
	DraftRepairChangesRequested = "changes_requested"
	DraftRepairExpiredReason    = "draft repair expired before child start"
)

// DraftRepair binds one approved correction to a verified handoff and
// to current, attributed GitHub feedback. The controller verifies the external
// facts before admission. The workflow checks this binding against its own
// original child result and retains it in the new child input.
type DraftRepair struct {
	Service               DraftRepairServiceDecision `json:"service,omitzero"`
	SchemaVersion         int                        `json:"schema_version"`
	OwnerUID              uint32                     `json:"owner_uid"`
	OriginalRun           RunRef                     `json:"original_run"`
	OriginalRequestSHA256 string                     `json:"original_request_sha256"`
	HandoffEvidenceSHA256 string                     `json:"handoff_evidence_sha256"`
	OriginalReview        DeliveryReviewInput        `json:"original_review"`
	Feedback              DraftRepairFeedback        `json:"feedback"`
	Correction            string                     `json:"correction"`
	AuthorizedAt          time.Time                  `json:"authorized_at"`
	Deadline              time.Time                  `json:"deadline"`
}

// DraftRepairFeedback carries identifiers and an observation digest. Logs,
// review descriptions and other externally supplied prose stay outside prompts.
type DraftRepairFeedback struct {
	RepositoryID      string `json:"repository_id"`
	PullRequestID     string `json:"pull_request_id"`
	PullRequestNumber string `json:"pull_request_number"`
	EvidenceID        string `json:"evidence_id"`
	Kind              string `json:"kind"`
	HeadRevision      string `json:"head_revision"`
	BaseRevision      string `json:"base_revision"`
	EvidenceSHA256    string `json:"evidence_sha256"`
	PublicationSHA256 string `json:"publication_sha256"`
	ReviewBodySHA256  string `json:"review_body_sha256,omitempty"`
}

// DraftRepairReadLimitError carries only GitHub's bounded retry timestamp.
type DraftRepairReadLimitError struct {
	RetryAt time.Time
}

func (e *DraftRepairReadLimitError) Error() string {
	if e.RetryAt.IsZero() {
		return "GitHub limited anonymous draft feedback reads. Retry after GitHub's rate limit resets"
	}
	return "GitHub limited anonymous draft feedback reads. Retry at or after " + e.RetryAt.UTC().Format(time.RFC3339)
}

type DraftRepairRequest struct {
	Manifest Manifest    `json:"manifest"`
	Repair   DraftRepair `json:"repair"`
}

// WorkflowID fixes one successor identity per original execution, regardless of
// changes to the feedback input or retries of the request.
func (d DraftRepair) WorkflowID() string {
	return DraftRepairWorkflowID(d.OriginalRun)
}

func DraftRepairWorkflowID(original RunRef) string {
	digest, _ := Digest(original)
	return "factory-draft-repair-" + digest
}

// CheckChildRun binds a redacted child identity to the manifest and optional
// original execution without exposing the correction or external feedback.
func (m Manifest) CheckChildRun(run RunRef, original *RunRef) bool {
	if !temporalRunID.MatchString(run.RunID) {
		return false
	}
	if original == nil {
		return run.WorkflowID == m.WorkflowID()
	}
	return m.DeliverCandidate && original.WorkflowID == m.WorkflowID() &&
		temporalRunID.MatchString(original.RunID) && original.RunID != run.RunID &&
		run.WorkflowID == DraftRepairWorkflowID(*original)
}

func validDeliveryParent(base, candidate, parent string, original *RunRef) bool {
	if original == nil {
		return parent == ""
	}
	return parent != base && parent != candidate && len(parent) == len(base) && gitID.MatchString(parent)
}

// SameDecision compares the exact owner correction and attributed evidence.
// Concurrent requests can acquire different observation windows while asking
// for the same effect. The first reservation keeps its original times.
func (d DraftRepair) SameDecision(other DraftRepair) bool {
	d.AuthorizedAt, d.Deadline = other.AuthorizedAt, other.Deadline
	return d == other
}

func ValidDraftRepairCorrection(correction string) bool {
	return correction != "" && strings.TrimSpace(correction) == correction &&
		validMessage(correction) && !strings.ContainsAny(correction, "\u2028\u2029") && !strings.ContainsFunc(correction, func(r rune) bool {
		return unicode.IsControl(r) && r != '\t' && r != '\n'
	})
}

func decimalID(s string) bool {
	var id uint64
	_, err := fmt.Sscan(s, &id)
	return err == nil && id != 0 && fmt.Sprint(id) == s
}

func (d DraftRepair) Validate() error {
	f := d.Feedback
	if d.Service != (DraftRepairServiceDecision{}) && (d.OwnerUID != 0 || !IsSlug(d.Service.Principal) || !IsDigest(d.Service.SettingsRevision) || d.Service.Check.AppID == 0 || d.Service.Check.Name == "" || d.Service.Signature == "" || f.Kind != DraftRepairCheckFailure) {
		return Reject(CodeConflict, "incomplete or mixed service repair authority")
	}
	return d.validateEvidence()
}

func (d DraftRepair) validateEvidence() error {
	r, f := d.OriginalReview, d.Feedback
	if d.SchemaVersion != Version || !opaque(d.OriginalRun.WorkflowID, 256) || !opaque(d.OriginalRun.RunID, 256) ||
		!IsDigest(d.OriginalRequestSHA256) || !IsDigest(d.HandoffEvidenceSHA256) ||
		!ValidDraftRepairCorrection(d.Correction) || !canonicalTime(d.AuthorizedAt) || !canonicalTime(d.Deadline) ||
		!d.AuthorizedAt.Before(d.Deadline) || d.Deadline.Sub(d.AuthorizedAt) > DraftRepairApprovalWindow {
		return Reject(CodeInvalid, "draft repair needs an exact original run and current owner authority")
	}
	if !opaque(r.BaseRevision, 256) || !opaque(r.CandidateRevision, 256) || r.BaseRevision == r.CandidateRevision ||
		r.ParentRevision != "" || !opaque(r.Tree, 256) || !ValidProposalPath(r.File) || !IsDigest(r.BlobSHA256) ||
		!IsDigest(r.ProposalSHA256) || !IsDigest(r.VerificationSHA256) || !IsDigest(r.ObservedSHA256) ||
		!validDeliveryArtifact(r.Bundle) ||
		(f.Kind != DraftRepairCheckFailure && f.Kind != DraftRepairChangesRequested) ||
		!decimalID(f.RepositoryID) || !decimalID(f.PullRequestID) || !decimalID(f.PullRequestNumber) ||
		!decimalID(f.EvidenceID) || !IsDigest(f.EvidenceSHA256) || !IsDigest(f.PublicationSHA256) ||
		(f.ReviewBodySHA256 != "" && (f.Kind != DraftRepairChangesRequested || !IsDigest(f.ReviewBodySHA256))) ||
		f.HeadRevision != r.CandidateRevision || f.BaseRevision != r.BaseRevision {
		return Reject(CodeConflict, "draft repair feedback differs from the reviewed candidate or publication")
	}
	return nil
}

// ValidateInput applies the immutable constraints shared by admission, the
// delivery child and controller history readback. The authorization deadline
// gates admission. Once reserved, the child uses the normal delivery window.
func (d DraftRepair) ValidateInput(e Enrollment, m Manifest, digest string) error {
	if err := d.Validate(); err != nil {
		return err
	}
	r := d.OriginalReview
	if e.Delivery == nil || e.Delivery.TaskSHA256 == "" || e.Delivery.FundedPublicTask ||
		!m.DeliverCandidate || d.OriginalRun.WorkflowID != m.WorkflowID() ||
		d.OriginalRequestSHA256 != digest || r.BaseRevision != m.BaseRevision ||
		r.File != e.Delivery.File || d.AuthorizedAt.Before(m.IssuedAt) || d.Deadline.After(e.ExpiresAt) {
		return Reject(CodeConflict, "draft repair differs from the enrolled manifest or supported delivery profile")
	}
	if d.Service != (DraftRepairServiceDecision{}) {
		return d.verifyService(e, m)
	}
	return nil
}

// CheckOriginal requires the first accepted build to have completed. A child
// that already repaired locally or an earlier draft repair consumes the budget.
func (d DraftRepair) CheckOriginal(original Admission) error {
	// Reading service history does not enable new repair or publication effects.
	if original.Delivery == nil || original.Delivery.Call.Decision == nil {
		return Reject(CodeConflict, "new draft repairs still require an owner handoff")
	}
	return d.CheckOriginalHistory(original)
}

// CheckOriginalHistory binds the shape of the recorded first handoff. Restore
// also verifies both the authenticated child inputs and the retained decision.
func (d DraftRepair) CheckOriginalHistory(original Admission) error {
	p := original.Delivery
	if original.State != "SUCCEEDED" || original.DraftRepair != nil || original.Run != d.OriginalRun ||
		original.RequestDigest != d.OriginalRequestSHA256 || original.Artifact == nil ||
		original.Artifact.SHA256 != d.HandoffEvidenceSHA256 || p == nil || p.State != "SUCCEEDED" ||
		p.Call.Stage != DeliveryHandoff || p.Call.Attempt != 1 || p.Call.DraftRepair != nil ||
		p.Call.Scope != original.Scope || p.Call.Run != original.Run || p.Call.RequestSHA256 != original.RequestDigest ||
		p.Call.Validate() != nil ||
		p.Receipt == nil || p.Receipt.Review == nil || *p.Receipt.Review != d.OriginalReview ||
		p.Receipt.Outcome != DeliveryAccepted || p.Call.CheckResult(*p.Receipt) != nil {
		return Reject(CodeConflict, "draft repair requires an exact first-build handoff with one build remaining")
	}
	return nil
}
