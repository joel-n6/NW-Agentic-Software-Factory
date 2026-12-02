package evidence

import (
	"context"
	"encoding/json"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RecordReview preserves the exact owner submission separately from worker
// artifacts. Temporal records whether that submission was accepted.
func (s Store) RecordReview(ctx context.Context, a contracts.Admission, uid uint32, review contracts.OperatorReview) error {
	if err := review.Validate(); err != nil {
		return err
	}
	if a.SchemaVersion != contracts.Version || a.Run != review.Decision.Run || a.RequestDigest != review.Decision.RequestSHA256 {
		return contracts.Reject(contracts.CodeConflict, "review submission differs from the task")
	}
	scope, _, err := artifactDirs(a.Scope, a.EpochID, a.Run)
	if err != nil {
		return err
	}
	key, err := contracts.Digest(review.Decision)
	if err != nil {
		return err
	}
	record := struct {
		SchemaVersion int                      `json:"schema_version"`
		Scope         contracts.Scope          `json:"scope"`
		EpochID       string                   `json:"epoch_id"`
		OwnerUID      uint32                   `json:"owner_uid"`
		Review        contracts.OperatorReview `json:"review"`
	}{contracts.Version, a.Scope, a.EpochID, uid, review}
	body, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return s.publish(ctx, scope, "review-"+key, append(body, '\n'))
}
