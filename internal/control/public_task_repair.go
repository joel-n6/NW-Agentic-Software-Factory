package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
)

// repairInput derives the prompt's source from the applied proposal and the
// exact decision evidence already kept by the owner.
func (d ClampDelivery) repairInput(ctx context.Context, c contracts.DeliveryCall) (contracts.PublicTaskRepair, error) {
	var out contracts.PublicTaskRepair
	if d.Task == nil || c.Validate() != nil || c.TaskSHA256 == "" || c.Stage != contracts.DeliveryBuild || c.Attempt != 2 ||
		(c.Decision == nil && c.DraftRepair == nil) {
		return out, contracts.Reject(contracts.CodeConflict, "repair requires the scheduled public task decision")
	}
	task, _ := contracts.Digest(*d.Task)
	target := d.Enrollment.Delivery
	if target == nil || c.Scope != d.Enrollment.Scope || c.BaseRevision != d.Enrollment.BaseRevision ||
		c.ConfigSHA256 != target.ConfigSHA256 || c.TaskSHA256 != target.TaskSHA256 || c.TaskSHA256 != task ||
		c.File != target.File || c.File != d.Task.File {
		return out, contracts.Reject(contracts.CodeConflict, "repair differs from the enrolled public task")
	}
	if c.DraftRepair != nil {
		repair := c.DraftRepair
		if err := d.verifyDraftRepair(ctx, c); err != nil {
			return out, err
		}
		_, prior, err := candidate.InspectReviewSource(ctx, d.CandidateRoot, d.Enrollment,
			originalDraftBuilder(c), repair.OriginalReview)
		if err != nil {
			return out, err
		}
		return contracts.PublicTaskRepair{Reason: c.RepairReason, CandidateRevision: repair.OriginalReview.CandidateRevision,
			EvidenceSHA256: c.Predecessor, PriorSHA256: repair.OriginalReview.BlobSHA256, Prior: prior, Correction: repair.Correction}, nil
	}
	admitted := contracts.Admission{SchemaVersion: contracts.Version, Scope: c.Scope, EpochID: d.Enrollment.EpochID,
		Run: c.Run, RequestDigest: c.RequestSHA256}
	if err := (evidence.Store{Root: d.Enrollment.EvidenceRoot}).VerifyReview(ctx, admitted, *c.Decision); err != nil {
		return out, err
	}
	previous := c
	previous.Attempt, previous.Decision, previous.RepairReason = 1, nil, ""
	builder := deliveryLaunch(previous, "builder")
	p, err := d.readProposal(ctx, previous, builder)
	if err != nil {
		return out, err
	}
	r, err := d.verifier().Observe(ctx, deliveryLaunch(previous, "verifier"))
	if err != nil {
		return out, err
	}
	verdict, err := verifiedCheck(r, d.candidateCheck(p))
	if err != nil {
		return out, err
	}
	verified, _ := contracts.Digest(r)
	switch c.RepairReason {
	case contracts.RepairVerificationRejected:
		if verdict.Verdict != "failed" || c.Predecessor != verified {
			return out, contracts.Reject(contracts.CodeConflict, "prior rejection differs from the scheduled verifier evidence")
		}
	case contracts.RepairOwnerRevision:
		previous.Stage, previous.Predecessor = contracts.DeliveryReview, verified
		review, err := d.review(ctx, contracts.DeliveryStep{Call: previous, Action: contracts.DeliveryObserve}, builder)
		if err != nil || verdict.Verdict != "passed" || review.EvidenceSHA256 != c.Predecessor {
			return out, contracts.WithCause(contracts.CodeConflict, "prior review differs from the scheduled owner revision", err)
		}
	}
	text, err := candidate.ReadAppliedProposalText(ctx, d.CandidateRoot, d.Enrollment, p)
	if err != nil {
		return out, err
	}
	return contracts.PublicTaskRepair{Reason: c.RepairReason, CandidateRevision: p.CandidateRevision,
		EvidenceSHA256: c.Predecessor, PriorSHA256: p.OutputSHA256, Prior: text}, nil
}

func (d ClampDelivery) verifyDraftRepair(ctx context.Context, c contracts.DeliveryCall) error {
	admitted := contracts.Admission{Scope: c.Scope, EpochID: d.Enrollment.EpochID,
		Run: c.Run, RequestDigest: c.RequestSHA256, DraftRepair: c.DraftRepair}
	return (evidence.Store{Root: d.Enrollment.EvidenceRoot}).VerifyDraftRepair(ctx, admitted, *c.DraftRepair)
}
