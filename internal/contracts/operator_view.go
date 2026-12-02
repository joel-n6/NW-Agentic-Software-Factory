package contracts

import "time"

// OperatorPageSize keeps scoped history readbacks and socket payloads bounded.
const OperatorPageSize = 8

// OperatorWorkPage is a read-only snapshot of one enrollment's admissions.
type OperatorWorkPage struct {
	SchemaVersion int            `json:"schema_version"`
	Scope         Scope          `json:"scope"`
	EpochID       string         `json:"epoch_id"`
	Items         []OperatorWork `json:"items"`
	NextAfter     string         `json:"next_after,omitempty"`
}

// OperatorWork exposes evidence identities without exporting the manifest,
// local files, worker output, or private review notes.
type OperatorWork struct {
	TaskID               string     `json:"task_id"`
	SubmissionID         string     `json:"submission_id"`
	Run                  RunRef     `json:"run"`
	State                string     `json:"state"`
	Reason               string     `json:"reason"`
	IssuedAt             time.Time  `json:"issued_at"`
	Deadline             *time.Time `json:"deadline,omitempty"`
	QuestionSHA256       string     `json:"question_sha256,omitempty"`
	CandidateRevision    string     `json:"candidate_revision,omitempty"`
	RequestSHA256        string     `json:"request_sha256"`
	EvidenceSHA256       string     `json:"evidence_sha256,omitempty"`
	ArtifactSHA256       string     `json:"artifact_sha256,omitempty"`
	PermittedNextActions []string   `json:"permitted_next_actions"`
}

func ValidOperatorCursor(after string) bool {
	return after == "" || slug.MatchString(after)
}

func (p OperatorWorkPage) CheckCursor(after string) bool {
	if p.SchemaVersion != Version || p.Scope.Validate() != nil || !slug.MatchString(p.EpochID) || p.Items == nil ||
		len(p.Items) > OperatorPageSize || !ValidOperatorCursor(after) {
		return false
	}
	for _, item := range p.Items {
		if item.SubmissionID <= after || !slug.MatchString(item.SubmissionID) || !slug.MatchString(item.TaskID) ||
			!IsDigest(item.RequestSHA256) || !canonicalTime(item.IssuedAt) || item.State == "" || item.Reason == "" ||
			item.PermittedNextActions == nil {
			return false
		}
		after = item.SubmissionID
	}
	return p.NextAfter == "" || len(p.Items) == OperatorPageSize && p.NextAfter == after
}
