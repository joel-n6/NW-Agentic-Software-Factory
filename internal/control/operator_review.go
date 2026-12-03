package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
)

// SubmitOperatorReview records the owner-attested submission before the
// Temporal update. Only a successful update establishes acceptance.
func (c *Controller) SubmitOperatorReview(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID string, uid uint32, review contracts.OperatorReview) (contracts.Admission, error) {
	if err := review.Validate(); err != nil {
		return contracts.Admission{}, err
	}
	if err := c.checkDeliveryDecisionMode(review.Decision); err != nil {
		return contracts.Admission{}, err
	}
	a, err := c.OperatorStatus(ctx, r, m, runID)
	if err != nil {
		return a, err
	}
	if !m.DeliverCandidate || review.Decision.Run != a.Run || review.Decision.RequestSHA256 != a.RequestDigest {
		return a, contracts.Reject(contracts.CodeConflict, "review submission differs from the admitted delivery")
	}
	if err := (evidence.Store{Root: c.enrollment.EvidenceRoot}).RecordReview(ctx, a, uid, review); err != nil {
		return a, err
	}
	if _, err := c.DecideDelivery(ctx, r, m, review.Decision); err != nil {
		return a, err
	}
	return c.OperatorStatus(ctx, r, m, runID)
}
