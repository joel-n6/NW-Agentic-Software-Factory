package contracts

import (
	"strings"
	"unicode/utf8"
)

// OperatorReviewSource is the private, owner-only view of an accepted
// candidate review input. The controller reads both source blobs from the
// pinned Git objects and independently verifies the original preimage.
type OperatorReviewSource struct {
	SchemaVersion              int                 `json:"schema_version"`
	Scope                      Scope               `json:"scope"`
	Run                        RunRef              `json:"run"`
	OriginalRun                *RunRef             `json:"original_run,omitempty"`
	RepairEvidenceReady        *bool               `json:"repair_evidence_ready,omitempty"`
	VerifierEvidenceReady      *bool               `json:"verifier_evidence_ready,omitempty"`
	ClarificationEvidenceReady *bool               `json:"clarification_evidence_ready,omitempty"`
	ReviewStateChanged         bool                `json:"review_state_changed,omitempty"`
	CurrentReviewState         string              `json:"current_review_state,omitempty"`
	RequestSHA256              string              `json:"request_sha256"`
	EvidenceSHA256             string              `json:"evidence_sha256"`
	Review                     DeliveryReviewInput `json:"review_input"`
	Before                     string              `json:"before"`
	After                      string              `json:"after"`
	BeforeSHA256               string              `json:"before_sha256"`
}

// CheckFor binds the response to the manifest, child and exact review receipt.
// The original preimage hash is read from the reviewed configuration by the daemon.
func (s OperatorReviewSource) CheckFor(m Manifest, runID, evidenceSHA256 string) bool {
	review := s.Review
	if s.SchemaVersion != Version || m.SchemaVersion != Version || !m.DeliverCandidate ||
		s.Scope != m.Scope || s.Scope.Validate() != nil ||
		!m.CheckChildRun(s.Run, s.OriginalRun) || s.Run.RunID != runID ||
		(s.RepairEvidenceReady != nil && s.OriginalRun == nil) ||
		(s.ClarificationEvidenceReady != nil && !m.RequireClarification) ||
		(s.CurrentReviewState != "" && s.CurrentReviewState != "WAITING_DECISION" && s.CurrentReviewState != "WAITING_CLARIFICATION") ||
		s.EvidenceSHA256 != evidenceSHA256 || !IsDigest(evidenceSHA256) ||
		review.BaseRevision != m.BaseRevision || !gitID.MatchString(review.BaseRevision) ||
		len(review.CandidateRevision) != len(review.BaseRevision) ||
		review.CandidateRevision == review.BaseRevision || !gitID.MatchString(review.CandidateRevision) ||
		!validDeliveryParent(review.BaseRevision, review.CandidateRevision, review.ParentRevision, s.OriginalRun) ||
		len(review.Tree) != len(review.BaseRevision) || !gitID.MatchString(review.Tree) ||
		!ValidProposalPath(review.File) || !IsDigest(review.ProposalSHA256) ||
		!IsDigest(review.VerificationSHA256) || !IsDigest(review.ObservedSHA256) || !validDeliveryArtifact(review.Bundle) {
		return false
	}
	request, err := Digest(m)
	if err != nil || s.RequestSHA256 != request {
		return false
	}
	evidence, err := Digest(review)
	return err == nil && s.EvidenceSHA256 == evidence &&
		ValidProposalText(s.Before) && ValidProposalText(s.After) &&
		s.BeforeSHA256 == SHA256([]byte(s.Before)) && review.BlobSHA256 == SHA256([]byte(s.After)) &&
		s.BeforeSHA256 != review.BlobSHA256
}

// ValidProposalText permits bounded UTF-8 source in reviewed single-file proposals.
func ValidProposalText(text string) bool {
	return len(text) > 0 && len(text) <= MaxCandidateCheckSource && utf8.ValidString(text) &&
		!strings.ContainsFunc(text, func(c rune) bool { return c != '\n' && c != '\t' && (c < 32 || c == 127) })
}
