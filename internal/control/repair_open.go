package control

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type draftOperations struct {
	now   func() time.Time
	guard func(context.Context) error
	open  func(context.Context, func(github.TrialWriteIntent) error, func(context.Context) error) (github.AppScopeObservation, error)
	find  func(time.Time) (contracts.ReviewPullIdentity, error)
}

// ensureRepairDraft shares the durable intent slot with ready PRs. Only an
// unused slot may reach the publisher. Restart never replays a POST, even
// when the process stopped before it could retain token cleanup.
func (j trialJournal) ensureRepairDraft(ctx context.Context, e contracts.Enrollment, d repairDraftIntent, ops draftOperations) (repairPublication, error) {
	var empty repairPublication
	if ops.now == nil || ops.guard == nil || ops.find == nil {
		return empty, errRepairJournal
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return empty, errRepairJournal
	}
	defer root.Close()
	var original trialAdmission
	if readPrivatePlanAt("admitted.json", &original, 8192, root) != nil {
		return empty, errRepairJournal
	}
	guard := func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		var a trialAdmission
		now := ops.now().UTC()
		if ctx.Err() != nil || !now.Before(e.ExpiresAt) || readPrivatePlanAt("admitted.json", &a, 8192, root) != nil || a != original ||
			!(repairPublication{Admission: a, Draft: d}).matches(j.scope, d, e, now) {
			return errRepairJournal
		}
		return nil
	}
	if err := guard(ctx); err != nil {
		return empty, err
	}
	var saved repairDraftIntent
	err = readPrivatePlanAt("intent-pull.json", &saved, 8192, root)
	if errors.Is(err, fs.ErrNotExist) {
		if ops.open == nil {
			return empty, errRepairJournal
		}
		for _, name := range []string{"draft-dispatch", "opened", "original-ci", "intent-advance", "advance-dispatch", "advanced", "corrected-ci"} {
			if _, err := root.Lstat(name + ".json"); !errors.Is(err, fs.ErrNotExist) {
				return empty, errRepairJournal
			}
		}
		reserved := false
		reserve := func(i github.TrialWriteIntent) error {
			if i != d.Intent || reserved {
				return errRepairJournal
			}
			if err := guard(ctx); err != nil {
				return err
			}
			if err := j.reserveRepairDraft(d); err != nil {
				return err
			}
			reserved = true
			return nil
		}
		verify := func(ctx context.Context) error {
			if err := guard(ctx); err != nil {
				return err
			}
			if reserved {
				var retained repairDraftIntent
				if readPrivatePlanAt("intent-pull.json", &retained, 8192, root) != nil || retained != d {
					return errRepairJournal
				}
			}
			return nil
		}
		app, sendErr := ops.open(ctx, reserve, verify)
		if !reserved {
			return empty, errors.Join(errRepairJournal, sendErr)
		}
		if err := j.recordRepairDispatch(d, e, app, ops.now().UTC()); err != nil {
			return empty, errors.Join(err, sendErr)
		}
		// The response is only a hint. A lost reply can be reconciled immediately
		// once cleanup is confirmed, without another publication attempt.
	} else if err != nil || saved != d {
		return empty, errRepairJournal
	}
	if err := guard(ctx); err != nil {
		return empty, err
	}
	if err := j.reconcileDraft(ctx, d, e, ops.now, func(at time.Time) (contracts.ReviewPullIdentity, error) {
		id, err := ops.find(at)
		if err != nil {
			return contracts.ReviewPullIdentity{}, err
		}
		return id, guard(ctx)
	}); err != nil {
		return empty, err
	}
	if err := guard(ctx); err != nil {
		return empty, err
	}
	return j.repairRecords(d, e, ops.now().UTC())
}

func (c *Controller) originalDraftOperations(ctx context.Context, m contracts.Manifest, cfg ClampDeliveryConfig, plan originalWrite, authorize func(context.Context, repairDraftIntent) error) draftOperations {
	d, pub, trial := plan.draft, plan.publisher, plan.trial
	e, g := c.enrollment, cfg.RepairGrant
	revision := trialRevisionGuard(cfg.ProviderSettingsRoot, g.SettingsRevision)
	return draftOperations{now: c.now,
		guard: func(ctx context.Context) error {
			if err := authorize(ctx, d); err != nil {
				return err
			}
			if err := revision(ctx); err != nil {
				return err
			}
			return m.Validate(e, c.now().UTC())
		},
		open: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
			read, closeReader, err := trial.OpenReader(ctx, g.Repository, "", "")
			if err != nil {
				return github.AppScopeObservation{}, err
			}
			pub.Reserve, pub.Guard = reserve, guard
			app, sendErr := pub.OpenRepairDraft(read, e, d.Intent, d.marker())
			if closeErr := closeReader(); closeErr != nil {
				app.State = "unconfirmed"
				return app, errors.Join(sendErr, closeErr)
			}
			return app, sendErr
		},
		find: func(at time.Time) (contracts.ReviewPullIdentity, error) {
			return providerconfig.RecoverRepairDraft(ctx, cfg.ProviderSettingsRoot, e, d.Intent, d.marker(), at)
		},
	}
}

type originalWrite struct {
	preflight func(context.Context) error
	journal   trialJournal
	draft     repairDraftIntent
	publisher github.TrialPublisher
	trial     *providerconfig.TrialGrant69
	original  contracts.Admission
}

func (c *Controller) originalWritePlan(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home, correction string, installed trialController) (originalWrite, error) {
	signer := installed.Publisher
	var empty originalWrite
	first, original, err := c.restoreFirstRepairHandoff(ctx, r, m, cfg, correction)
	if err != nil {
		return empty, err
	}
	e, g := c.enrollment, cfg.RepairGrant
	s, err := providerconfig.Load(cfg.ProviderSettingsRoot)
	if err != nil {
		return empty, err
	}
	if _, err := s.RepairWritePolicy(e, "push", c.now()); err != nil {
		return empty, err
	}
	policy, err := s.RepairWritePolicy(e, "draft", c.now())
	if err != nil {
		return empty, err
	}
	delegation := policy.Delegation
	trial := delegation.Trial
	if trial == nil || !trial.SigningReady(policy.Reviews.Code.AppID) || signer.AppID != trial.Publisher.AppID || signer.PublicSHA256 != trial.Signing.PublisherKey {
		return empty, errRepairJournal
	}
	pub := github.TrialPublisher{Target: github.DelegatedTarget{Repository: g.Repository, Issue: g.Issue, Criteria: g.CriteriaSHA256,
		Pull:   contracts.ReviewPullIdentity{Scope: e.Scope, Base: e.BaseRevision, Head: first.OriginalReview.CandidateRevision},
		Branch: policy.Branch, Strategy: policy.Strategy, Directory: delegation.Directory, Submitter: delegation.Submitter, PublisherBotID: delegation.PublisherBotID, Profiles: *policy.Reviews}, Installation: trial.Publisher, JWT: signer.Reader}
	j := trialJournal{dir: filepath.Join(home, fmt.Sprintf("trial-%d-%d", g.Repository.ID, g.Issue)), scope: pub.WriteScope(), output: io.Discard}
	d, err := j.draftIntent(e, first, pub.Installation)
	if err != nil {
		return empty, err
	}

	// Only a new claim runs these probes. A restart uses the stored claim
	// and the independent readback rules for the last attempted effect.
	preflight := func(ctx context.Context) error {
		if !installed.RunControls || installed.Scope != e.Scope || installed.Revision != s.Revision ||
			!contracts.IsDigest(installed.ServiceHash) || ctx.Err() != nil || !c.now().Before(e.ExpiresAt) {
			return errRepairJournal
		}
		ctx, cancel := context.WithDeadline(ctx, e.ExpiresAt)
		defer cancel()
		if err := installed.checkTrialIdentities(ctx, delegation, policy.Reviews.Code.AppID); err != nil {
			return err
		}
		read, closeReader, err := trial.OpenReader(ctx, g.Repository, "", "")
		if err != nil {
			return err
		}
		target := pub.Target
		target.Pull.Head = "" // Verify the approved base before any remote head exists.
		check := github.CheckRepairIntake(read, target, e, m)
		return errors.Join(check, closeReader())
	}
	return originalWrite{journal: j, draft: d, publisher: pub, trial: trial, original: original, preflight: preflight}, nil
}
