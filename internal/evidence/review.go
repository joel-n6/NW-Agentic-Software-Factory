package evidence

import (
	"context"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
)

type reviewRecord struct {
	SchemaVersion int                      `json:"schema_version"`
	Scope         contracts.Scope          `json:"scope"`
	EpochID       string                   `json:"epoch_id"`
	OwnerUID      uint32                   `json:"owner_uid"`
	Review        contracts.OperatorReview `json:"review"`
}

// RecordReview preserves the exact owner submission separately from worker
// artifacts. Temporal records whether that submission was accepted.
func (s Store) RecordReview(ctx context.Context, a contracts.Admission, uid uint32, review contracts.OperatorReview) error {
	if err := review.Validate(); err != nil {
		return err
	}
	scope, name, err := reviewPath(a, review.Decision)
	if err != nil {
		return err
	}
	record := reviewRecord{contracts.Version, a.Scope, a.EpochID, uid, review}
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return s.publish(ctx, scope, name, append(body, '\n'), maxArtifactSize)
}

// VerifyReview checks that the historical decision has its exact retained
// findings and scope, without exporting the notes or writing to the store.
func (s Store) VerifyReview(ctx context.Context, a contracts.Admission, decision contracts.DeliveryDecision) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	scope, name, err := reviewPath(a, decision)
	if err != nil {
		return err
	}
	dir, err := s.openRunDir(scope, name, false)
	if err != nil {
		return contracts.WithCause(contracts.CodeEvidenceLost, "open retained review findings", err)
	}
	defer dir.Close()
	raw, err := readFile(dir, maxArtifactSize)
	var record reviewRecord
	if err != nil || jsoninput.Decode(raw, &record) != nil || record.Review.Validate() != nil ||
		record.SchemaVersion != contracts.Version || record.Scope != a.Scope || record.EpochID != a.EpochID ||
		record.Review.Decision != decision {
		return contracts.WithCause(contracts.CodeEvidenceLost, "retained findings differ from the accepted review decision", err)
	}
	return ctx.Err()
}

func reviewPath(a contracts.Admission, decision contracts.DeliveryDecision) (string, string, error) {
	if a.SchemaVersion != contracts.Version || a.Run != decision.Run || a.RequestDigest != decision.RequestSHA256 {
		return "", "", contracts.Reject(contracts.CodeConflict, "review submission differs from the task")
	}
	if err := decision.Validate(); err != nil {
		return "", "", err
	}
	scope, _, err := artifactDirs(a.Scope, a.EpochID, a.Run)
	if err != nil {
		return "", "", err
	}
	key, err := contracts.Digest(decision)
	return scope, "review-" + key, err
}
