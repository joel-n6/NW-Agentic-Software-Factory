package contracts

import "fmt"

// MaxJSONDocumentBytes is the limit for original JSON contract files.
const MaxJSONDocumentBytes = 64 << 10

// OperatorDraftRepair carries exactly the owner-reviewed repair and original
// publication files. The server validates the original bytes against the
// installation journal before consulting GitHub.
type OperatorDraftRepair struct {
	Proposal            DraftRepairProposal `json:"proposal"`
	PublicationIntent   []byte              `json:"publication_intent"`
	PublicationApproval []byte              `json:"publication_approval"`
	PublicationSHA256   string              `json:"publication_sha256"`
}

// DraftRepairProposal identifies the one feedback item the owner accepts as
// grounds for a correction. External feedback text is never included.
type DraftRepairProposal struct {
	SchemaVersion         int    `json:"schema_version"`
	HandoffEvidenceSHA256 string `json:"handoff_evidence_sha256"`
	PullRequestID         uint64 `json:"pull_request_id,string"`
	PullRequestNumber     uint64 `json:"pull_request_number,string"`
	FeedbackKind          string `json:"feedback_kind"`
	FeedbackID            uint64 `json:"feedback_id,string"`
	ReviewBodySHA256      string `json:"review_body_sha256,omitempty"`
	Correction            string `json:"correction"`
}

func (r OperatorDraftRepair) Validate() error {
	p := r.Proposal
	if p.SchemaVersion != Version || !IsDigest(p.HandoffEvidenceSHA256) ||
		p.PullRequestID == 0 || p.PullRequestNumber == 0 || p.FeedbackID == 0 ||
		(p.FeedbackKind != DraftRepairCheckFailure && p.FeedbackKind != DraftRepairChangesRequested) ||
		(p.ReviewBodySHA256 != "" && (p.FeedbackKind != DraftRepairChangesRequested || !IsDigest(p.ReviewBodySHA256))) ||
		!ValidDraftRepairCorrection(p.Correction) ||
		len(r.PublicationIntent) == 0 || len(r.PublicationIntent) > MaxJSONDocumentBytes ||
		len(r.PublicationApproval) == 0 || len(r.PublicationApproval) > MaxJSONDocumentBytes ||
		SHA256(r.PublicationApproval) != r.PublicationSHA256 {
		return Reject(CodeInvalid, "draft repair requires exact publication files, feedback and an owner correction")
	}
	return nil
}

// Matches compares stable owner intent without relying on a new observation's
// timestamp. A lost-response retry can find the already-reserved child.
func (r OperatorDraftRepair) Matches(original RunRef, repair *DraftRepair) bool {
	p := r.Proposal
	if repair == nil || repair.Service != (DraftRepairServiceDecision{}) || repair.OriginalRun != original || repair.HandoffEvidenceSHA256 != p.HandoffEvidenceSHA256 ||
		repair.Correction != p.Correction {
		return false
	}
	f := repair.Feedback
	return f.PullRequestID == fmt.Sprint(p.PullRequestID) && f.PullRequestNumber == fmt.Sprint(p.PullRequestNumber) &&
		f.Kind == p.FeedbackKind && f.EvidenceID == fmt.Sprint(p.FeedbackID) && f.PublicationSHA256 == r.PublicationSHA256 &&
		f.ReviewBodySHA256 == p.ReviewBodySHA256
}
