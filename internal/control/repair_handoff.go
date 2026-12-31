package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// The caller supplies separate publication authority. A service signature
// covers the correction only. Neither it nor an approved bundle permits a push.
type correctionWriter struct {
	authorize func(context.Context, repairAdvancePlan) error
	signer    appsign.Pin
}

// restoredAdvance binds the already restored delivery to the original journal.
// WithReviewedHandoff independently verifies the Temporal inputs, both bundles,
// the service decision and the approval of the successor.
func (p repairPublication) restoredAdvance(a contracts.Admission) (repairAdvancePlan, error) {
	var empty repairAdvancePlan
	d, progress := a.DraftRepair, a.Delivery
	if d == nil || d.OwnerUID != 0 || d.Service.Signature == "" || d.OriginalRun != p.Draft.Run || d.HandoffEvidenceSHA256 != p.Draft.Handoff ||
		d.OriginalReview.CandidateRevision != p.Pull.Head || a.Scope != p.Pull.Scope || a.State != "SUCCEEDED" || a.Artifact == nil ||
		a.Run.WorkflowID != d.WorkflowID() || a.Run.RunID == "" || a.RequestDigest != d.OriginalRequestSHA256 ||
		progress == nil || progress.State != "SUCCEEDED" || progress.Call.Run != a.Run || progress.Call.Stage != contracts.DeliveryHandoff ||
		progress.Call.Decision == nil || progress.Call.Decision.Action != contracts.DeliveryApprove || progress.Call.Attempt != 2 || progress.Call.DraftRepair == nil || *progress.Call.DraftRepair != *d ||
		progress.Receipt == nil || progress.Receipt.Outcome != contracts.DeliveryAccepted || progress.Receipt.Review == nil {
		return empty, errRepairJournal
	}
	review, f := progress.Receipt.Review, d.Feedback
	pin, err := contracts.Digest(p)
	if err != nil || pin != f.PublicationSHA256 || f.Kind != contracts.DraftRepairCheckFailure ||
		f.RepositoryID != fmt.Sprint(p.Draft.Intent.Repository.ID) || f.PullRequestID != fmt.Sprint(p.Pull.PullID) ||
		f.PullRequestNumber != fmt.Sprint(p.Pull.PullNumber) || f.BaseRevision != p.Pull.Base || f.HeadRevision != p.Pull.Head ||
		review.ParentRevision != p.Pull.Head || review.BaseRevision != p.Pull.Base || review.File != d.OriginalReview.File ||
		review.CandidateRevision != progress.Receipt.Candidate || review.CandidateRevision != progress.Call.Candidate || review.CandidateRevision == p.Pull.Head || review.CandidateRevision == "" {
		return empty, errRepairJournal
	}
	decision, err := contracts.Digest(d)
	if err != nil {
		return empty, err
	}
	return repairAdvancePlan{Publication: pin, Decision: decision, Run: a.Run, Handoff: a.Artifact.SHA256, Successor: review.CandidateRevision}, nil
}

// publishRestoredRepair never creates a branch or PR. Only a new reservation
// can reach send. On restart the independent reader may see the new head, so
// the old failure is rechecked only on the original write path.
func (c *Controller) publishRestoredRepair(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home string, expected repairAdvancePlan, writer correctionWriter) error {
	e := c.enrollment
	pin, err := contracts.Digest(cfg)
	if err != nil || writer.authorize == nil || c.installation == nil || cfg.Task == nil || cfg.ProviderSettingsRoot == "" ||
		e.Delivery == nil || e.Delivery.ConfigSHA256 != pin || cfg.RepairGrant != e.Delivery.RepairGrant || cfg.RepairGrant.Validate() != nil ||
		!m.DeliverCandidate || m.Validate(e, c.now().UTC()) != nil || e.Delivery.FundedPublicTask {
		return errRepairJournal
	}
	g := cfg.RepairGrant
	original, err := c.Status(ctx, r, m)
	if err != nil {
		return err
	}
	a, err := c.draftRepairStatus(ctx, r, m, original.Run)
	if err != nil {
		return err
	}
	d := a.DraftRepair
	if d == nil || d.Service.Signature == "" || d.CheckOriginal(original) != nil || d.ValidateInput(e, m, original.RequestDigest) != nil {
		return errRepairJournal
	}
	settings, err := providerconfig.Load(cfg.ProviderSettingsRoot)
	if err != nil || settings.Revision != g.SettingsRevision {
		return errRepairJournal
	}
	policy, err := settings.RepairWritePolicy(e, "push", c.now())
	if err != nil || policy.Delegation == nil || policy.Delegation.Trial == nil || policy.Reviews == nil {
		return errRepairJournal
	}
	trial := policy.Delegation.Trial
	if !trial.SigningReady(policy.Reviews.Code.AppID) || writer.signer.AppID != trial.Publisher.AppID || writer.signer.PublicSHA256 != trial.Signing.PublisherKey {
		return errRepairJournal
	}
	pub := github.TrialPublisher{Target: github.DelegatedTarget{Repository: g.Repository, Issue: g.Issue, Criteria: g.CriteriaSHA256, Pull: contracts.ReviewPullIdentity{Base: e.BaseRevision}}, Installation: policy.Delegation.Trial.Publisher}
	j := trialJournal{dir: filepath.Join(home, fmt.Sprintf("trial-%d-%d", g.Repository.ID, g.Issue)), scope: pub.WriteScope(), output: io.Discard}
	want, err := j.draftIntent(e, *d, pub.Installation)
	if err != nil {
		return err
	}
	branch, err := j.originalEvidence(e, want, c.now().UTC())
	if err != nil {
		return err
	}
	p, err := j.repairRecords(want, e, c.now().UTC())
	if err != nil {
		return err
	}
	revision := trialRevisionGuard(cfg.ProviderSettingsRoot, g.SettingsRevision)
	guard := func(ctx context.Context) error {
		if err := revision(ctx); err != nil {
			return err
		}
		if err := m.Validate(e, c.now().UTC()); err != nil {
			return err
		}
		if current, err := j.originalEvidence(e, want, c.now().UTC()); err != nil || current != branch {
			return errRepairJournal
		}
		return (evidence.Store{Root: e.EvidenceRoot}).VerifyDraftRepair(ctx, a, *d)
	}
	if err := guard(ctx); err != nil {
		return err
	}
	return c.WithReviewedHandoff(ctx, r, m, a, cfg.CandidateRoot, func(ctx context.Context, dir, format string) error {
		plan, err := p.restoredAdvance(a)
		if err != nil {
			return err
		}
		if plan != expected {
			return errRepairJournal
		}
		allowed := func(ctx context.Context) error {
			if err := writer.authorize(ctx, plan); err != nil {
				return err
			}
			return guard(ctx)
		}
		err = j.advanceRepair(ctx, e, p, plan, advanceOperations{now: c.now, guard: allowed,
			push: func(ctx context.Context, target github.Target) (github.AppScopeObservation, error) {
				preflight := func(ctx context.Context) error {
					if err := guard(ctx); err != nil {
						return err
					}
					id, err := providerconfig.RecoverRepairDraft(ctx, cfg.ProviderSettingsRoot, e, want.Intent, want.marker(), p.Admission.At)
					if err != nil {
						return err
					}
					if id != p.Pull {
						return errRepairJournal
					}
					before, feedback, err := j.observeRepair(ctx, want, e, c.now, func(pull contracts.ReviewPullIdentity, digest string) (contracts.DraftRepairFeedback, error) {
						return providerconfig.ObserveRepairFailure(ctx, cfg.ProviderSettingsRoot, e, pull, digest)
					})
					if err != nil {
						return err
					}
					if before != p || feedback != d.Feedback {
						return errRepairJournal
					}
					return allowed(ctx)
				}
				read, closeReader, err := trial.OpenReader(ctx, g.Repository, "", "")
				if err != nil {
					return github.AppScopeObservation{}, err
				}
				pub.Target.Pull = p.Pull
				pub.Target.Branch = github.TrialBase
				pub.Target.PublisherBotID = policy.Delegation.PublisherBotID
				pub.JWT = writer.signer.Reader
				pub.Guard = preflight
				observed, sendErr := pub.AdvanceRepair(read, e, target, dir, format)
				if closeErr := closeReader(); closeErr != nil {
					observed.State = "unconfirmed"
					return observed, errors.Join(sendErr, closeErr)
				}
				return observed, sendErr
			},
			confirm: func(ctx context.Context, next github.RepairAdvance) (contracts.ReviewPullIdentity, error) {
				return providerconfig.ConfirmRepairAdvance(ctx, cfg.ProviderSettingsRoot, e, want.Intent, want.marker(), p.Admission.At, next)
			},
		})
		if err != nil {
			return err
		}
		return j.correctedCI(ctx, p, plan, allowed, func(ctx context.Context, pull contracts.ReviewPullIdentity, pin string) (github.DraftCI, error) {
			return providerconfig.ObserveDraftCI(ctx, cfg.ProviderSettingsRoot, e, pull, pin)
		})
	})
}
