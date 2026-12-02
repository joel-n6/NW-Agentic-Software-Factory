package contracts

import (
	"time"
)

const ContinueCandidate = "continue-current-candidate"

// ClarificationQuestion fixes the candidate and policy inputs a local owner
// may clarify. Its canonical digest is the question identity.
type ClarificationQuestion struct {
	Run           RunRef    `json:"run"`
	RequestSHA256 string    `json:"request_sha256"`
	ConfigSHA256  string    `json:"config_sha256"`
	Candidate     string    `json:"candidate_revision"`
	ReviewSHA256  string    `json:"review_sha256"`
	Attempt       int       `json:"attempt"`
	ExpiresAt     time.Time `json:"expires_at"`
}

func (q ClarificationQuestion) Validate() error {
	if !opaque(q.Run.WorkflowID, 256) || !opaque(q.Run.RunID, 256) || !IsDigest(q.RequestSHA256) ||
		!IsDigest(q.ConfigSHA256) || !opaque(q.Candidate, 256) || !IsDigest(q.ReviewSHA256) ||
		q.Attempt < 1 || q.Attempt > 2 || !canonicalTime(q.ExpiresAt) {
		return Reject(CodeInvalid, "invalid scoped clarification question")
	}
	return nil
}

type ClarificationReply struct {
	ID             string `json:"reply_id"`
	Action         string `json:"action"`
	QuestionSHA256 string `json:"question_sha256"`
	NotesSHA256    string `json:"notes_sha256"`
}

func (r ClarificationReply) Validate() error {
	if !slug.MatchString(r.ID) || r.Action != ContinueCandidate || !IsDigest(r.QuestionSHA256) || !IsDigest(r.NotesSHA256) {
		return Reject(CodeInvalid, "clarification requires an exact question and explicit continuation")
	}
	return nil
}

// OperatorClarification crosses only the local owner socket.
type OperatorClarification struct {
	Reply ClarificationReply `json:"reply"`
	Notes string             `json:"notes"`
}

func (r OperatorClarification) Validate() error {
	if err := r.Reply.Validate(); err != nil {
		return err
	}
	if !validOperatorNotes(r.Notes) || r.Reply.NotesSHA256 != SHA256([]byte(r.Notes)) {
		return Reject(CodeInvalid, "clarification notes differ from their digest or exceed their limit")
	}
	return nil
}

// ClarificationReceipt is history-safe evidence of an authenticated reply.
// The full notes are recorded in the private local evidence store.
type ClarificationReceipt struct {
	Question     ClarificationQuestion `json:"question"`
	Reply        ClarificationReply    `json:"reply"`
	OwnerUID     uint32                `json:"owner_uid"`
	RecordSHA256 string                `json:"record_sha256"`
}

func (r ClarificationReceipt) Validate() error {
	q, _ := Digest(r.Question)
	if r.Question.Validate() != nil || r.Reply.Validate() != nil || r.Reply.QuestionSHA256 != q ||
		!IsDigest(r.RecordSHA256) {
		return Reject(CodeConflict, "clarification receipt does not match its exact question")
	}
	return nil
}
