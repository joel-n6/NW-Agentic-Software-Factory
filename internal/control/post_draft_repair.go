package control

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
	"go.temporal.io/sdk/client"
)

// SubmitDraftRepair accepts a new correction only after checking the original
// authenticated handoff, installed draft reservation and current public feedback.
func (c *Controller) SubmitDraftRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, runID string,
	uid uint32, request contracts.OperatorDraftRepair, cfg ClampDeliveryConfig) (contracts.Admission, error) {
	var empty contracts.Admission
	if err := request.Validate(); err != nil {
		return empty, err
	}
	configDigest, err := contracts.Digest(cfg)
	if err != nil || !m.DeliverCandidate || c.installation == nil || c.enrollment.Delivery == nil ||
		cfg.Task == nil || c.enrollment.Delivery.FundedPublicTask || configDigest != c.enrollment.Delivery.ConfigSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "draft repair requires the installed task's reviewed configuration")
	}
	original, err := c.Status(ctx, r, m)
	if err != nil {
		return empty, err
	}
	draft := original.Delivery
	if original.Run.RunID != runID || original.State != "SUCCEEDED" || draft == nil || draft.Call.Attempt != 1 ||
		draft.Call.Stage != contracts.DeliveryHandoff || draft.Receipt == nil || draft.Receipt.Review == nil ||
		original.Artifact == nil || original.Artifact.SHA256 != request.Proposal.HandoffEvidenceSHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "draft repair requires the exact completed first-build delivery")
	}
	var publication PublicationApproval
	var intent github.DraftIntent
	if err := jsoninput.Decode(request.PublicationApproval, &publication); err != nil {
		return empty, err
	}
	if contracts.SHA256(request.PublicationIntent) != publication.IntentSHA256 ||
		!publication.Authorizes("draft-create") {
		return empty, contracts.Reject(contracts.CodeConflict, "repair proof differs from the original draft publication approval")
	}
	if err := jsoninput.Decode(request.PublicationIntent, &intent); err != nil {
		return empty, err
	}
	if err := publication.Validate(c.installation.ID, c.enrollment, r, original, intent); err != nil {
		return empty, err
	}
	store := evidence.Store{Root: c.enrollment.EvidenceRoot}
	if prior, found, err := c.existingDraftRepair(ctx, r, m, original.Run, uid, request, store); err != nil || found {
		return prior, err
	}
	if _, err := c.CheckRestore(ctx, r, m, original, cfg.CandidateRoot); err != nil {
		return empty, err
	}
	p := request.Proposal
	// Older requests without a content pin may only recover an exact existing
	// reservation through the readback above.
	if p.FeedbackKind == contracts.DraftRepairChangesRequested && p.ReviewBodySHA256 == "" {
		return empty, contracts.Reject(contracts.CodeInvalid, "review-driven repair requires the reviewed body digest")
	}
	if err := cfg.checkDraftRepairPrompt(ctx, c.enrollment, draft.Call, *draft.Receipt.Review, p.Correction); err != nil {
		return empty, err
	}
	if err := c.enrollment.Validate(c.now().UTC()); err != nil {
		return empty, err
	}
	reserved, err := c.installation.DraftReserved(ctx, c.enrollment, r.NamespaceID, intent.Target.RepositoryID,
		intent.Target.BaseBranch, intent.Target.HeadBranch, request.PublicationSHA256)
	if err != nil {
		return empty, err
	}
	if !reserved {
		return empty, contracts.Reject(contracts.CodeMissingLineage, "the installation has no matching draft publication")
	}
	feedback, err := github.ObserveRepairFeedback(ctx, c.enrollment, intent, github.DraftIDs{ID: p.PullRequestID, Number: p.PullRequestNumber},
		p.FeedbackKind, p.FeedbackID, request.PublicationSHA256, publication.ApprovedAt, publication.ExpiresAt, draft.Receipt.Review.File, publication.RepairCodeCheck)
	if err != nil {
		return empty, err
	}
	if feedback.ReviewBodySHA256 != p.ReviewBodySHA256 {
		return empty, contracts.Reject(contracts.CodeConflict, "change request body differs from the owner's reviewed version")
	}
	now := c.now().UTC()
	deadline := now.Add(contracts.DraftRepairApprovalWindow)
	if c.enrollment.ExpiresAt.Before(deadline) {
		deadline = c.enrollment.ExpiresAt
	}
	repair := contracts.DraftRepair{SchemaVersion: contracts.Version, OriginalRun: original.Run,
		OriginalRequestSHA256: original.RequestDigest, HandoffEvidenceSHA256: original.Artifact.SHA256,
		OriginalReview: *draft.Receipt.Review, Feedback: feedback, Correction: p.Correction, OwnerUID: uid, AuthorizedAt: now, Deadline: deadline}
	if err := repair.ValidateInput(c.enrollment, m, original.RequestDigest); err != nil {
		return empty, err
	}
	repair, err = store.RecordDraftRepair(ctx, original, uid, repair)
	if err != nil {
		return empty, err
	}
	if !c.now().Before(repair.Deadline) {
		return empty, contracts.Reject(contracts.CodeExpired, "retained owner correction expired before admission; reconcile the original attempt")
	}
	// Confirm this exact admission still exists and has no successor after
	// rereading GitHub. The update ID also converges with a concurrent caller
	// that reserves between this query and Temporal accepting the update.
	if prior, found, err := c.existingDraftRepair(ctx, r, m, original.Run, uid, request, store); err != nil || found {
		return prior, err
	}
	admitted, err := c.updateDraftRepair(ctx, r, m, repair)
	if err != nil {
		return empty, err
	}
	if !request.Matches(original.Run, admitted.DraftRepair) {
		return empty, contracts.Reject(contracts.CodeUnknown, "repair update response differs from the exact owner correction")
	}
	return admitted, nil
}

// requestDelegatedRepair is confined to the installed controller and its
// pinned helper. Recovery can always use resumeDelegatedRepair without a signer.
func (c *Controller) requestDelegatedRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, correction string) (contracts.Admission, error) {
	if os.Geteuid() == 0 || cfg.ProviderSettingsRoot != reviewHome {
		return contracts.Admission{}, errRepairJournal
	}
	return c.admitDelegatedRepair(ctx, r, m, cfg, reviewHome, correction, func(ctx context.Context, req providerconfig.RepairServiceRequest) (string, error) {
		var installed trialController
		if jsoninput.Load(filepath.Join(reviewHome, "controller.json"), &installed) != nil || installed.Scope != c.enrollment.Scope ||
			installed.Revision != cfg.RepairGrant.SettingsRevision || !contracts.IsDigest(installed.ServiceHash) || req.Validate(c.now()) != nil {
			return "", errRepairJournal
		}
		raw, err := json.Marshal(req)
		if err != nil || len(raw) > jsoninput.MaxDraftRepairBytes {
			return "", errRepairJournal
		}
		var answer struct {
			Signature string `json:"signature"`
		}
		if err := trialHelperInput(ctx, "factory-review-service", installed.ServiceHash, "repair", "", bytes.NewReader(raw), &answer); err != nil {
			return "", err
		}
		return answer.Signature, nil
	})
}

// resumeDelegatedRepair is only for an already retained service decision.
// A lost Temporal reply is reconciled first, even after the start window ends.
// Only the original signed request can be sent if no child was reserved.
func (c *Controller) resumeDelegatedRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home, correction string) (contracts.Admission, error) {
	return c.admitDelegatedRepair(ctx, r, m, cfg, home, correction, nil)
}

// An absent requester is strictly recovery-only. Always reconcile Temporal
// before attempting a new decision, and re-read live evidence after signing.
func (c *Controller) admitDelegatedRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home, correction string, request func(context.Context, providerconfig.RepairServiceRequest) (string, error)) (contracts.Admission, error) {
	var empty contracts.Admission
	e := c.enrollment
	if c.installation == nil || e.Delivery == nil || e.Delivery.RepairGrant.Validate() != nil ||
		contracts.SHA256([]byte(correction)) != e.Delivery.RepairGrant.CorrectionSHA256 {
		return empty, errRepairJournal
	}
	original, err := c.Status(ctx, r, m)
	if err != nil {
		return empty, err
	}
	store := evidence.Store{Root: e.EvidenceRoot}
	for {
		prior, err := c.draftRepairStatus(ctx, r, m, original.Run)
		if err == nil {
			d := prior.DraftRepair
			if prior.Run.RunID == "" || d == nil || d.Service.Signature == "" || d.ValidateInput(e, m, original.RequestDigest) != nil || d.CheckOriginal(original) != nil {
				return empty, errRepairJournal
			}
			if err := store.VerifyDraftRepair(ctx, prior, *d); err != nil {
				return empty, err
			}
			return prior, nil
		}
		var coded *contracts.Error
		if !errors.As(err, &coded) || coded.Code != contracts.CodeMissingLineage || coded.Message != workflows.DraftRepairUnreservedReason {
			return empty, err
		}
		fresh, pull, err := c.prepareDelegatedRepair(ctx, r, m, cfg, home, correction)
		if err != nil {
			return empty, err
		}
		if request != nil {
			ask := func(ctx context.Context, d contracts.DraftRepair) (string, error) {
				return request(ctx, providerconfig.RepairServiceRequest{Enrollment: e, Manifest: m, Original: original, Pull: pull, Decision: d})
			}
			if _, err := store.RequestServiceDraftRepair(ctx, e, m, original, pull, fresh, c.now, ask); err != nil {
				return empty, err
			}
			// Reconcile again with no authority to ask for another signature.
			request = nil
			continue
		}
		retained, err := store.ResumeServiceDraftRepair(ctx, e, m, original, fresh, c.now().UTC())
		if err != nil {
			return empty, err
		}
		return c.updateDraftRepair(ctx, r, m, retained)
	}
}

func (c *Controller) updateDraftRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, repair contracts.DraftRepair) (contracts.Admission, error) {
	var empty contracts.Admission
	if !c.now().Before(repair.Deadline) {
		return empty, contracts.Reject(contracts.CodeExpired, "retained correction expired before admission")
	}
	update := contracts.DraftRepairRequest{Manifest: m, Repair: repair}
	digest, err := contracts.Digest(update)
	if err != nil {
		return empty, err
	}
	handle, err := c.client.UpdateWorkflow(ctx, client.UpdateWorkflowOptions{UpdateID: digest, WorkflowID: r.WorkflowID,
		RunID: r.RunID, UpdateName: workflows.DraftRepairUpdate, WaitForStage: client.WorkflowUpdateStageCompleted, Args: []any{update}})
	if err != nil {
		return empty, deliveryDecisionError(err)
	}
	var admitted contracts.Admission
	if err := handle.Get(ctx, &admitted); err != nil {
		return empty, deliveryDecisionError(err)
	}
	if admitted.DraftRepair == nil || *admitted.DraftRepair != repair || admitted.Run.RunID == "" {
		return empty, contracts.Reject(contracts.CodeUnknown, "repair update response differs from the exact retained correction")
	}
	return admitted, nil
}

func (cfg ClampDeliveryConfig) checkDraftRepairPrompt(ctx context.Context, e contracts.Enrollment, original contracts.DeliveryCall,
	view contracts.DeliveryReviewInput, correction string) error {
	before, prior, err := candidate.InspectReviewSource(ctx, cfg.CandidateRoot, e, deliveryLaunch(original, "builder"), view)
	if err != nil {
		return err
	}
	reviewSHA256, err := contracts.Digest(view)
	if err != nil {
		return err
	}
	input := contracts.PublicTaskInput{Task: *cfg.Task, Preimage: before, Model: cfg.Native.PublicTaskModel,
		Repair: &contracts.PublicTaskRepair{Reason: contracts.RepairDraftFeedback, CandidateRevision: view.CandidateRevision,
			EvidenceSHA256: reviewSHA256, PriorSHA256: view.BlobSHA256, Prior: prior, Correction: correction}}
	if err := input.Validate(); err != nil {
		return err
	}
	return checkDraftRepairGatewayBudget(input.Prompt(), correction)
}

func checkDraftRepairGatewayBudget(prompt, correction string) error {
	const (
		// The supervised public-task delivery fixture checks these budgets
		// against the pinned Codex profile's generated text, tool declarations
		// and JSON metadata. Enrollment cannot supply arbitrary profile inputs.
		contextTextBytes   = 5 << 10
		wireEnvelopeBytes  = 36 << 10
		maxTextBytes       = contracts.MaxReviewedGatewayInputTextBytes - contextTextBytes
		maxPromptWireBytes = contracts.MaxReviewedGatewayRequestBytes - wireEnvelopeBytes
	)
	// Go's JSON encoder also escapes HTML-sensitive ASCII. This conservatively
	// bounds the pinned harness's JSON string encoding of supported prompt text.
	encodedPrompt, _ := json.Marshal(prompt)
	if len(prompt) <= maxTextBytes && len(encodedPrompt) <= maxPromptWireBytes {
		return nil
	}
	encodedCorrection, _ := json.Marshal(correction)
	textRemaining := maxTextBytes - (len(prompt) - len(correction))
	wireRemaining := maxPromptWireBytes - (len(encodedPrompt) - (len(encodedCorrection) - 2))
	// When the wire size is the problem, report the escape-aware limit.
	wireExceeded := len(encodedPrompt) > maxPromptWireBytes
	bound := &contracts.DraftRepairPromptLimitError{Gateway: true, JSONEncoded: wireExceeded,
		CorrectionBytesAllowed: max(0, min(textRemaining, wireRemaining))}
	return contracts.WithCause(contracts.CodeInvalid, bound.Error(), bound)
}

func (c *Controller) existingDraftRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest,
	original contracts.RunRef, uid uint32, request contracts.OperatorDraftRepair, store evidence.Store) (contracts.Admission, bool, error) {
	var empty contracts.Admission
	prior, err := c.draftRepairStatus(ctx, r, m, original)
	if err != nil {
		var coded *contracts.Error
		if errors.As(err, &coded) && coded.Code == contracts.CodeMissingLineage && coded.Message == workflows.DraftRepairUnreservedReason {
			return empty, false, nil
		}
		return empty, false, err
	}
	if !request.Matches(original, prior.DraftRepair) || prior.DraftRepair.OwnerUID != uid {
		return empty, false, contracts.Reject(contracts.CodeConflict, "another owner correction is already reserved for this delivery")
	}
	if prior.Run.RunID == "" {
		return empty, false, contracts.Reject(contracts.CodeUnknown, "repair reservation exists and child start is unconfirmed")
	}
	if err := store.VerifyDraftRepair(ctx, prior, *prior.DraftRepair); err != nil {
		return empty, false, err
	}
	return prior, true, nil
}
