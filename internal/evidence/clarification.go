package evidence

import (
	"context"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type clarificationRecord struct {
	SchemaVersion int                             `json:"schema_version"`
	Scope         contracts.Scope                 `json:"scope"`
	EpochID       string                          `json:"epoch_id"`
	Question      contracts.ClarificationQuestion `json:"question"`
	OwnerUID      uint32                          `json:"owner_uid"`
	Submission    contracts.OperatorClarification `json:"submission"`
}

func (s Store) RecordClarification(ctx context.Context, a contracts.Admission, q contracts.ClarificationQuestion, uid uint32, reply contracts.OperatorClarification) (contracts.ClarificationReceipt, error) {
	receipt := contracts.ClarificationReceipt{Question: q, Reply: reply.Reply, OwnerUID: uid}
	scope, name, err := clarificationPath(a, receipt.Reply)
	if err != nil {
		return receipt, err
	}
	record := clarificationRecord{contracts.Version, a.Scope, a.EpochID, q, uid, reply}
	raw, err := json.Marshal(record)
	if err != nil {
		return receipt, err
	}
	raw = append(raw, '\n')
	receipt.RecordSHA256 = contracts.SHA256(raw)
	if receipt.Validate() != nil || reply.Validate() != nil || q.Run != a.Run || q.RequestSHA256 != a.RequestDigest {
		return receipt, contracts.Reject(contracts.CodeConflict, "clarification differs from the admitted question")
	}
	return receipt, s.publish(ctx, scope, name, raw, maxArtifactSize)
}

// VerifyClarification checks the retained owner record without returning notes.
func (s Store) VerifyClarification(ctx context.Context, a contracts.Admission, receipt contracts.ClarificationReceipt) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scope, name, err := clarificationPath(a, receipt.Reply)
	if err != nil {
		return err
	}
	dir, err := s.openRunDir(scope, name, false)
	if err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "open retained clarification evidence", err)
	}
	defer dir.Close()
	raw, err := readFile(dir, maxArtifactSize)
	var record clarificationRecord
	if err != nil || receipt.Validate() != nil || contracts.SHA256(raw) != receipt.RecordSHA256 ||
		jsoninput.Decode(raw, &record) != nil || record.Submission.Validate() != nil ||
		record.SchemaVersion != contracts.Version || record.Scope != a.Scope || record.EpochID != a.EpochID ||
		record.Question != receipt.Question || record.Question.Run != a.Run || record.Question.RequestSHA256 != a.RequestDigest ||
		record.OwnerUID != receipt.OwnerUID || record.Submission.Reply != receipt.Reply {
		return contracts.WithCause(contracts.CodeEvidenceLost, "retained clarification evidence does not match its receipt", err)
	}
	return ctx.Err()
}

func clarificationPath(a contracts.Admission, r contracts.ClarificationReply) (string, string, error) {
	if a.SchemaVersion != contracts.Version || r.Validate() != nil {
		return "", "", contracts.Reject(contracts.CodeInvalid, "clarification requires admitted input and an exact reply")
	}
	scope, run, err := artifactDirs(a.Scope, a.EpochID, a.Run)
	if err != nil {
		return "", "", err
	}
	key, err := contracts.Digest(struct{ Run, ReplyID string }{run, r.ID})
	return scope, "clarification-" + key, err
}
