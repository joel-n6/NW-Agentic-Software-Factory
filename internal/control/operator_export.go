package control

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
)

// OperatorExport verifies the same retained evidence as the local raw command,
// then projects an explicit allowlist for an exact approved child.
func (c *Controller) OperatorExport(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID string) (contracts.EvidenceExport, error) {
	a, err := c.OperatorStatus(ctx, r, m, runID)
	if err != nil {
		return contracts.EvidenceExport{}, err
	}
	if a.State != "SUCCEEDED" {
		return contracts.EvidenceExport{}, contracts.Reject(contracts.CodeEvidenceLost, "task has no successful evidence outcome yet")
	}
	doc, err := c.readEvidence(ctx, m, a)
	if err != nil {
		return contracts.EvidenceExport{}, err
	}
	if doc.Delivery != nil {
		decision := doc.Delivery.Call.Decision
		if decision == nil || decision.Action != contracts.DeliveryApprove {
			return contracts.EvidenceExport{}, contracts.Reject(contracts.CodeEvidenceLost, "successful delivery has no final approval")
		}
		if err := (evidence.Store{Root: c.enrollment.EvidenceRoot}).VerifyReview(ctx, a, *decision); err != nil {
			return contracts.EvidenceExport{}, err
		}
	}
	out := projectEvidence(doc, a)
	if !out.CheckFor(m, runID) {
		return contracts.EvidenceExport{}, contracts.Reject(contracts.CodeEvidenceLost, "retained evidence lacks safe export identities")
	}
	return out, nil
}

func projectEvidence(doc contracts.EvidenceDocument, a contracts.Admission) contracts.EvidenceExport {
	out := contracts.EvidenceExport{SchemaVersion: contracts.Version, Scope: doc.Scope, Run: doc.Run,
		Kind: "fixture", State: a.State, BaseRevision: doc.BaseRevision, EvidenceSHA256: a.Artifact.SHA256}
	if a.DraftRepair != nil {
		out.OriginalRun = &a.DraftRepair.OriginalRun
	}
	if doc.Process != nil {
		out.Kind = "worker"
	}
	if doc.Delivery != nil {
		out.Kind = "delivery"
		if receipt := doc.Delivery.Receipt; receipt != nil && receipt.Review != nil {
			out.Delivery = &contracts.DeliveryExport{CandidateRevision: receipt.Review.CandidateRevision,
				ParentRevision:             receipt.Review.ParentRevision,
				RecordedVerificationSHA256: receipt.Review.VerificationSHA256,
				RecordedBundleSHA256:       receipt.Review.Bundle.SHA256}
		}
	}
	return out
}
