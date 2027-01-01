package control

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const (
	pendingHandoffEvidenceBudget = 3 * time.Second
	pendingReviewStatusReserve   = 2 * time.Second
)

// OperatorReviewSource reads the one changed file from the retained review
// bundle. The caller pins the evidence shown in the exact child's status.
func (c *Controller) OperatorReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig) (contracts.OperatorReviewSource, error) {
	return c.operatorReviewSource(ctx, receipt, m, runID, evidenceSHA256, cfg, false, false)
}

// OperatorSummaryReviewSource adds repair-handoff readiness to the pending diff.
func (c *Controller) OperatorSummaryReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig) (contracts.OperatorReviewSource, error) {
	return c.operatorReviewSource(ctx, receipt, m, runID, evidenceSHA256, cfg, false, true)
}

// OperatorRetainedReviewSource reads the exact reviewed source from a completed
// handoff after verifying its retained evidence, approval and candidate bundle.
func (c *Controller) OperatorRetainedReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig) (contracts.OperatorReviewSource, error) {
	return c.operatorReviewSource(ctx, receipt, m, runID, evidenceSHA256, cfg, true, false)
}

func (c *Controller) operatorReviewSource(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest, runID, evidenceSHA256 string, cfg ClampDeliveryConfig, retained, checkHandoffReadiness bool) (contracts.OperatorReviewSource, error) {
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
	var before, after string
	if retained {
		_, err = c.checkRestore(ctx, receipt, m, a, cfg.CandidateRoot, func(_ context.Context, restored candidate.ReviewedCandidate) error {
			before, after = restored.Before, restored.After
			return nil
		})
	} else {
		builder := deliveryLaunch(a.Delivery.Call, "builder")
		before, after, err = candidate.InspectReviewSource(ctx, cfg.CandidateRoot, c.enrollment, builder, view)
	}
	if err != nil {
		return empty, err
	}
	file, preimage := (ClampDelivery{Task: cfg.Task}).file()
	out := contracts.OperatorReviewSource{SchemaVersion: contracts.Version, Scope: a.Scope, Run: a.Run,
		RequestSHA256: a.RequestDigest, EvidenceSHA256: evidenceSHA256, Review: view,
		Before: before, After: after, BeforeSHA256: preimage}
	if a.DraftRepair != nil {
		out.OriginalRun = &a.DraftRepair.OriginalRun
	}
	if view.File != file || !out.CheckFor(m, runID, evidenceSHA256) {
		return empty, contracts.Reject(contracts.CodeConflict, "restored source differs from the enrolled task or accepted review input")
	}
	if retained {
		return out, nil
	}
	if checkHandoffReadiness {
		proofCtx, cancel := pendingHandoffEvidenceContext(ctx)
		defer cancel()
		call := a.Delivery.Call
		verifierReady := c.checkPendingVerifierEvidence(proofCtx, cfg, call, view)
		out.VerifierEvidenceReady = &verifierReady
		if m.RequireClarification && a.State == "WAITING_DECISION" {
			clarificationReady := c.checkPendingClarificationEvidence(proofCtx, a)
			out.ClarificationEvidenceReady = &clarificationReady
		}
		if a.DraftRepair != nil {
			repairReady := c.checkPendingRepairEvidence(proofCtx, receipt, m, call, cfg.CandidateRoot)
			out.RepairEvidenceReady = &repairReady
		}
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
	if checkHandoffReadiness {
		out.CurrentReviewState = current.State
		out.ReviewStateChanged = current.State != a.State
	}
	return out, nil
}

func pendingHandoffEvidenceContext(ctx context.Context) (context.Context, context.CancelFunc) {
	// Keep the final owner-window check independent from reading current
	// handoff prerequisites. An unavailable receipt must not hide a verified diff.
	deadline := time.Now().Add(pendingHandoffEvidenceBudget)
	if outer, ok := ctx.Deadline(); ok && outer.Add(-pendingReviewStatusReserve).Before(deadline) {
		deadline = outer.Add(-pendingReviewStatusReserve)
	}
	return context.WithDeadline(ctx, deadline)
}

func (c *Controller) checkPendingVerifierEvidence(ctx context.Context, cfg ClampDeliveryConfig, call contracts.DeliveryCall, view contracts.DeliveryReviewInput) bool {
	return c.verifyPendingCandidate(ctx, cfg, call, view) == nil
}

// verifyPendingCandidate binds the current applied proposal and the stored
// passing verifier result to the exact pending review. It performs readback
// only. The caller verifies workflow state and the review bundle separately.
func (c *Controller) verifyPendingCandidate(ctx context.Context, cfg ClampDeliveryConfig, call contracts.DeliveryCall, view contracts.DeliveryReviewInput) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if call.Stage != contracts.DeliveryReview || call.Predecessor != view.VerificationSHA256 {
		return contracts.Reject(contracts.CodeConflict, "pending review differs from its scheduled verifier receipt")
	}
	delivery := ClampDelivery{Enrollment: c.enrollment, CandidateRoot: cfg.CandidateRoot, Task: cfg.Task}
	proposal, err := candidate.ReadCurrentProposalEvidence(ctx, cfg.CandidateRoot, c.enrollment, deliveryLaunch(call, "builder"))
	if err != nil {
		return err
	}
	if err := delivery.checkProposal(call, proposal); err != nil {
		return err
	}
	proposalDigest, err := contracts.Digest(proposal)
	if err != nil {
		return err
	}
	if view.ProposalSHA256 != proposalDigest || view.BaseRevision != proposal.Scope.BaseRevision ||
		view.ParentRevision != proposal.Scope.ParentRevision || view.CandidateRevision != proposal.CandidateRevision ||
		view.File != proposal.Scope.File || view.Tree != proposal.Tree || view.BlobSHA256 != proposal.OutputSHA256 {
		return contracts.Reject(contracts.CodeConflict, "pending review differs from the applied proposal")
	}
	service := worker.Service{Root: cfg.Verifier.StateRoot}
	record, err := service.StoredVerifierEvidence(ctx, deliveryLaunch(call, "verifier"), view.VerificationSHA256)
	if err != nil {
		return err
	}
	if record.RunnerID != cfg.VerifierTarget.RunnerID || record.BootID != cfg.VerifierTarget.BootID {
		return contracts.Reject(contracts.CodeConflict, "stored verification differs from the enrolled worker")
	}
	verdict, err := verifiedCheck(record, delivery.candidateCheck(proposal))
	if err != nil {
		return err
	}
	if verdict.Verdict != "passed" || verdict.ObservedSHA256 != view.ObservedSHA256 {
		return contracts.Reject(contracts.CodeConflict, "pending review differs from the observed passing verifier result")
	}
	return ctx.Err()
}

func (c *Controller) checkPendingClarificationEvidence(ctx context.Context, a contracts.Admission) bool {
	store := evidence.Store{Root: c.enrollment.EvidenceRoot}
	if a.Delivery == nil || len(a.Delivery.Clarifications) == 0 {
		return false
	}
	return verifyRetainedClarifications(ctx, store, a, a.Delivery.Clarifications) == nil
}

func (c *Controller) checkPendingRepairEvidence(ctx context.Context, receipt contracts.EnrollmentReceipt, m contracts.Manifest,
	call contracts.DeliveryCall, candidateRoot string) bool {
	delivery := ClampDelivery{Enrollment: c.enrollment}
	if err := delivery.verifyDraftRepair(ctx, call); err != nil {
		return false
	}
	parent := contracts.RunRef{WorkflowID: receipt.WorkflowID, RunID: receipt.RunID}
	return c.restoreOriginalHandoff(ctx, receipt, m, parent, *call.DraftRepair, candidateRoot) == nil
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
