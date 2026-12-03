package control

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// OperatorReviewSource reads the one changed file from the retained review
// bundle. The caller pins the evidence shown in the exact child's status.
func (c *Controller) OperatorReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig) (contracts.OperatorReviewSource, error) {
	return c.operatorReviewSource(ctx, receipt, m, runID, evidenceSHA256, cfg, false)
}

// OperatorRetainedReviewSource reads the exact reviewed source from a completed
// handoff after verifying its retained evidence, approval and candidate bundle.
func (c *Controller) OperatorRetainedReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig) (contracts.OperatorReviewSource, error) {
	return c.operatorReviewSource(ctx, receipt, m, runID, evidenceSHA256, cfg, true)
}

func (c *Controller) operatorReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig, retained bool) (contracts.OperatorReviewSource, error) {
	var empty contracts.OperatorReviewSource
	digest, err := contracts.Digest(cfg)
	if err != nil || !m.DeliverCandidate || c.enrollment.Delivery == nil || digest != c.enrollment.Delivery.ConfigSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "review source requires the enrolled delivery configuration")
	}
	a, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	var view contracts.DeliveryReviewInput
	if retained {
		view, err = retainedReviewSource(a, evidenceSHA256)
	} else {
		view, err = c.pendingReviewSource(ctx, a, evidenceSHA256)
	}
	if err != nil {
		return empty, err
	}
	if retained {
		if _, err := c.CheckRestore(ctx, receipt, m, a, cfg.CandidateRoot); err != nil {
			return empty, err
		}
	}
	builder := deliveryLaunch(a.Delivery.Call, "builder")
	before, after, err := candidate.InspectReviewSource(ctx, cfg.CandidateRoot, c.enrollment, builder, view)
	if err != nil {
		return empty, err
	}
	file, preimage := (ClampDelivery{Task: cfg.Task}).file()
	out := contracts.OperatorReviewSource{SchemaVersion: contracts.Version, Scope: a.Scope, Run: a.Run,
		RequestSHA256: a.RequestDigest, EvidenceSHA256: evidenceSHA256, Review: view,
		Before: before, After: after, BeforeSHA256: preimage}
	if view.File != file || !out.CheckFor(m, runID, evidenceSHA256) {
		return empty, contracts.Reject(contracts.CodeConflict, "restored source differs from the enrolled task or accepted review input")
	}
	if retained {
		return out, nil
	}
	// A decision, repair or cancellation can arrive while Git restores the
	// bundle. Only return source if the same evidence is still pending.
	current, err := c.OperatorStatus(ctx, receipt, m, runID)
	if err != nil {
		return empty, err
	}
	if _, err := c.pendingReviewSource(ctx, current, evidenceSHA256); err != nil {
		return empty, err
	}
	return out, nil
}

func retainedReviewSource(a contracts.Admission, evidenceSHA256 string) (contracts.DeliveryReviewInput, error) {
	d := a.Delivery
	if a.State != "SUCCEEDED" || a.Artifact == nil || d == nil || d.State != a.State || d.CancellationRequested ||
		d.Call.Stage != contracts.DeliveryHandoff || d.Receipt == nil || d.Receipt.Outcome != contracts.DeliveryAccepted ||
		d.Receipt.Review == nil || d.Receipt.EvidenceSHA256 != evidenceSHA256 || d.Call.CheckResult(*d.Receipt) != nil {
		return contracts.DeliveryReviewInput{}, contracts.Reject(contracts.CodeConflict, "the requested evidence is not a completed reviewed handoff")
	}
	return *d.Receipt.Review, nil
}

// pendingReviewSource evaluates status that has already been lineage-validated
// by OperatorStatus and confirms the owner window is still open.
func (c *Controller) pendingReviewSource(ctx context.Context, a contracts.Admission, evidenceSHA256 string) (contracts.DeliveryReviewInput, error) {
	d := a.Delivery
	if d == nil || a.State != d.State || (d.State != "WAITING_DECISION" && d.State != "WAITING_CLARIFICATION") ||
		d.CancellationRequested || d.Call.Stage != contracts.DeliveryReview || d.Receipt == nil ||
		d.Receipt.Outcome != contracts.DeliveryAccepted || d.Receipt.Review == nil || d.Receipt.EvidenceSHA256 != evidenceSHA256 ||
		d.Call.CheckResult(*d.Receipt) != nil {
		return contracts.DeliveryReviewInput{}, contracts.Reject(contracts.CodeConflict, "the requested evidence is not a current passing review input")
	}
	var deadline time.Time
	if d.State == "WAITING_DECISION" {
		deadline = c.decisionDeadline(ctx, a.Run, *d.Receipt)
	} else if d.Question != nil {
		deadline = d.Question.ExpiresAt
	}
	if err := ctx.Err(); err != nil {
		return contracts.DeliveryReviewInput{}, err
	}
	if deadline.IsZero() || !c.now().Before(deadline) {
		return contracts.DeliveryReviewInput{}, contracts.Reject(contracts.CodeConflict, "the requested evidence has no open owner review window")
	}
	return *d.Receipt.Review, nil
}
