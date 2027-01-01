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
		digest, err := contracts.Digest(m)
		if err != nil {
			return contracts.EvidenceExport{}, err
		}
		parent := contracts.RunRef{WorkflowID: r.WorkflowID, RunID: r.RunID}
		in := contracts.FixtureInput{Enrollment: c.enrollment, Manifest: m, RequestDigest: digest,
			Admission: &parent, InstallationID: c.installationID(), DraftRepair: a.DraftRepair}
		if err := (evidence.Store{Root: c.enrollment.EvidenceRoot}).VerifyFinalHandoff(ctx, in, a); err != nil {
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
			if decision := doc.Delivery.Call.ServiceHandoff; decision != nil && decision.Signature != "" {
				out.Delivery.ServicePrincipal = decision.Statement.Principal
				out.Delivery.SettingsRevision = decision.Statement.SettingsRevision
			}
		}
	}
	return out
}
