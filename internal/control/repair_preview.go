package control

import (
	"context"
	"slices"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// RepairPreview projects only public instructions and identifiers. In particular,
// the prior file and proof records are never fields of this result.
type RepairPreview struct {
	Run          contracts.RunRef `json:"run"`
	Evidence     string           `json:"evidence_sha256"`
	File         string           `json:"file"`
	Instructions string           `json:"instructions"`
	Revision     string           `json:"candidate_revision"`
	PriorSHA256  string           `json:"prior_sha256"`
	Message      string           `json:"builder_message"`
	PromptSHA256 string           `json:"prompt_sha256"`
	Effect       string           `json:"effect"`
}

// InspectRepair reads an undecided local candidate. Never manufacture a
// DeliveryDecision or observe a live worker to model the second attempt.
func InspectRepair(ctx context.Context, e contracts.Enrollment, cfg ClampDeliveryConfig, m contracts.Manifest, a contracts.Admission, evidence string, list func(context.Context, string) (contracts.OperatorWorkPage, error)) (RepairPreview, error) {
	var empty RepairPreview
	if _, err := InspectDeliveryPreRun(ctx, e, cfg, m, &a, nil, nil); err != nil {
		return empty, err
	}
	if cfg.Task == nil || a.Delivery == nil || list == nil {
		return empty, contracts.Reject(contracts.CodeConflict, "repair preview needs a public-file delivery and owner status")
	}
	if _, err := cfg.taskTarget(); err != nil {
		return empty, err
	}
	if e.Delivery.FundedPublicTask {
		return empty, contracts.Reject(contracts.CodeConflict, "single-dispatch tasks have no paid repair")
	}
	if a.State != "WAITING_DECISION" || a.DraftRepair != nil || !time.Now().Before(e.ExpiresAt) {
		return empty, contracts.Reject(contracts.CodeConflict, "local repair requires an active original decision")
	}
	progress := a.Delivery
	reason, err := pendingRepairReason(*progress, evidence)
	if err != nil {
		return empty, err
	}
	c := progress.Call
	delivery := ClampDelivery{Enrollment: e, Task: cfg.Task, CandidateRoot: cfg.CandidateRoot}
	builder := deliveryLaunch(c, "builder")
	p, err := candidate.ReadCurrentProposalEvidence(ctx, cfg.CandidateRoot, e, builder)
	if err != nil || delivery.checkProposal(c, p) != nil {
		return empty, contracts.Reject(contracts.CodeConflict, "previous proposal is unavailable or stale")
	}
	digest, want := evidence, "failed"
	if reason == contracts.RepairOwnerRevision {
		digest, want = c.Predecessor, "passed"
		view := progress.Receipt.Review
		proposalDigest, _ := contracts.Digest(p)
		if view == nil || view.ProposalSHA256 != proposalDigest {
			return empty, contracts.Reject(contracts.CodeConflict, "review differs from the retained proposal")
		}
		if _, _, err := candidate.InspectReviewSource(ctx, cfg.CandidateRoot, e, builder, *view); err != nil {
			return empty, err
		}
	}
	receipt, err := (worker.Service{Root: cfg.Verifier.StateRoot}).StoredVerifierEvidence(ctx, deliveryLaunch(c, "verifier"), digest)
	if err != nil {
		return empty, err
	}
	verdict, err := verifiedCheck(receipt, delivery.candidateCheck(p))
	if err != nil || verdict.Verdict != want || reason == contracts.RepairOwnerRevision && progress.Receipt.Review.ObservedSHA256 != verdict.ObservedSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "verification does not support this repair")
	}
	base, err := candidate.ReadEnrolledProposalPreimage(ctx, e, *cfg.Task)
	if err != nil {
		return empty, err
	}
	prior, err := candidate.ReadAppliedProposalText(ctx, cfg.CandidateRoot, e, p)
	if err != nil {
		return empty, err
	}
	repair := contracts.PublicTaskRepair{Reason: reason, CandidateRevision: p.CandidateRevision, Prior: prior, PriorSHA256: p.OutputSHA256, EvidenceSHA256: evidence}
	preview, err := projectRepair(c, contracts.PublicTaskInput{Task: *cfg.Task, Model: cfg.Native.PublicTaskModel, Preimage: string(base), Repair: &repair})
	if err != nil {
		return empty, err
	}
	if err := confirmRepairWindow(ctx, e, a, preview, list); err != nil {
		return empty, err
	}
	return preview, nil
}

func confirmRepairWindow(ctx context.Context, e contracts.Enrollment, a contracts.Admission, preview RepairPreview, list func(context.Context, string) (contracts.OperatorWorkPage, error)) error {
	// List reads the workflow's decision deadline and removes request-changes
	// when a concurrent decision wins, even before stage progress catches up.
	for after := ""; ; {
		page, err := list(ctx, after)
		if err != nil {
			return err
		}
		if !page.CheckCursor(after) || page.Scope != a.Scope || page.EpochID != a.EpochID {
			break
		}
		for _, w := range page.Items {
			if w.SubmissionID == a.SubmissionID {
				if a.Delivery == nil || w.DeliveryStage != a.Delivery.Call.Stage ||
					w.BuildAttempt != 1 || w.BuildAttempt != a.Delivery.Call.Attempt ||
					w.FurtherBuilds == nil || *w.FurtherBuilds != 1 ||
					(w.DeliveryStage == contracts.DeliveryVerify && w.Verification != "failed") ||
					w.Run != a.Run || w.TaskID != a.TaskID || w.RequestSHA256 != a.RequestDigest ||
					w.State != "waiting-for-review" || w.CandidateRevision != preview.Revision || w.EvidenceSHA256 != preview.Evidence ||
					w.Deadline == nil || !time.Now().Before(*w.Deadline) || !time.Now().Before(e.ExpiresAt) ||
					!slices.Contains(w.PermittedNextActions, contracts.DeliveryRepair) {
					return contracts.Reject(contracts.CodeConflict, "repair decision is no longer current")
				}
				return ctx.Err()
			}
		}
		if page.NextAfter == "" || page.NextAfter >= a.SubmissionID {
			break
		}
		after = page.NextAfter
	}
	return contracts.Reject(contracts.CodeConflict, "no matching pending repair")
}

func pendingRepairReason(p contracts.DeliveryProgress, evidence string) (string, error) {
	if p.Call.Attempt != 1 || p.Call.DraftRepair != nil {
		return "", contracts.Reject(contracts.CodeConflict, "the shared two-build allowance is exhausted")
	}
	if p.State == "WAITING_DECISION" && !p.CancellationRequested && p.Receipt != nil && p.Receipt.EvidenceSHA256 == evidence && contracts.IsDigest(evidence) {
		if p.Call.Stage == contracts.DeliveryVerify && p.Receipt.Outcome == contracts.DeliveryRejected {
			return contracts.RepairVerificationRejected, nil
		}
		if p.Call.Stage == contracts.DeliveryReview && p.Receipt.Outcome == contracts.DeliveryAccepted {
			return contracts.RepairOwnerRevision, nil
		}
	}
	return "", contracts.Reject(contracts.CodeConflict, "repair requires the current rejection or accepted review evidence")
}

func projectRepair(c contracts.DeliveryCall, input contracts.PublicTaskInput) (RepairPreview, error) {
	binding, err := input.Binding()
	if err != nil {
		return RepairPreview{}, err
	}
	r := input.Repair
	if r == nil || r.Reason == contracts.RepairDraftFeedback || binding.TaskSHA256 != c.TaskSHA256 || r.CandidateRevision != c.Candidate || input.Task.File != c.File {
		return RepairPreview{}, contracts.Reject(contracts.CodeConflict, "repair input differs from the pending candidate")
	}
	return RepairPreview{Run: c.Run, Evidence: r.EvidenceSHA256, Revision: c.Candidate, File: c.File,
		Instructions: input.Task.Instructions, PriorSHA256: r.PriorSHA256,
		Message: r.BuilderMessage(), PromptSHA256: binding.PromptSHA256, Effect: "Build 2 of 2 uses the last attempt, including draft correction. A new plan and grant are required. Clarification keeps this candidate. Changed scope requires new admission."}, nil
}
