package control

import (
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type firstBranchOperations struct {
	now     func() time.Time
	guard   func(context.Context) error
	push    func(context.Context, func(github.TrialWriteIntent) error, func(context.Context) error) (github.AppScopeObservation, error)
	confirm func(context.Context) error
}

type firstBranchReservation struct {
	Admission trialAdmission          `json:"admission"`
	Draft     repairDraftIntent       `json:"draft"`
	Intent    github.TrialWriteIntent `json:"intent"`
}

// The same exclusive intent-branch slot covers ordinary and delegated trials.
// A restart can repeat readback after verified cleanup, never the Git push.
func (j trialJournal) ensureFirstBranch(ctx context.Context, e contracts.Enrollment, d repairDraftIntent, ops firstBranchOperations) error {
	if ops.now == nil || ops.guard == nil || ops.confirm == nil {
		return errRepairJournal
	}
	intent, err := github.FirstBranchIntent(d.Intent, d.marker())
	if err != nil {
		return err
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return errRepairJournal
	}
	defer root.Close()
	var a trialAdmission
	if readPrivatePlanAt("admitted.json", &a, 8192, root) != nil {
		return errRepairJournal
	}
	want := firstBranchReservation{Admission: a, Draft: d, Intent: intent}
	reserved := false
	guard := func(ctx context.Context) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		var current trialAdmission
		now := ops.now().UTC()
		if ctx.Err() != nil || !now.Before(e.ExpiresAt) || readPrivatePlanAt("admitted.json", &current, 8192, root) != nil || current != a ||
			!(repairPublication{Admission: a, Draft: d}).matches(j.scope, d, e, now) {
			return errRepairJournal
		}
		if reserved {
			var check firstBranchReservation
			if readPrivatePlanAt("intent-branch.json", &check, 8192, root) != nil || check != want {
				return errRepairJournal
			}
		}
		for _, name := range []string{"intent-commit", "intent-pull", "draft-dispatch", "opened", "intent-advance", "advance-dispatch", "advanced"} {
			if _, err := root.Lstat(name + ".json"); !errors.Is(err, fs.ErrNotExist) {
				return errRepairJournal
			}
		}
		return nil
	}
	if err := guard(ctx); err != nil {
		return err
	}
	var saved firstBranchReservation
	err = readPrivatePlanAt("intent-branch.json", &saved, 8192, root)
	if errors.Is(err, fs.ErrNotExist) {
		if ops.push == nil {
			return errRepairJournal
		}
		for _, name := range []string{"branch-dispatch", "branch-confirmed"} {
			if _, err := root.Lstat(name + ".json"); !errors.Is(err, fs.ErrNotExist) {
				return errRepairJournal
			}
		}
		reserve := func(i github.TrialWriteIntent) error {
			if reserved || i != intent {
				return errRepairJournal
			}
			if err := guard(ctx); err != nil {
				return err
			}
			if err := j.record("intent-branch", want); err != nil {
				return err
			}
			reserved = true
			return nil
		}
		app, sendErr := ops.push(ctx, reserve, guard)
		if !reserved {
			return errors.Join(errRepairJournal, sendErr)
		}
		pin, err := contracts.Digest(want)
		dispatch := repairDispatch{IntentSHA256: pin, App: app}
		if err != nil || !dispatch.firstBranch(want, e, ops.now().UTC()) {
			return errors.Join(errRepairJournal, sendErr)
		}
		if err := j.record("branch-dispatch", dispatch); err != nil {
			return errors.Join(err, sendErr)
		}
	} else if err != nil || saved != want {
		return errRepairJournal
	}
	reserved = true
	if err := guard(ctx); err != nil {
		return err
	}
	before, err := j.branchEvidence(e, d, ops.now().UTC(), false)
	if err != nil {
		return err
	}
	if err := ops.confirm(ctx); err != nil {
		return err
	}
	if err := guard(ctx); err != nil {
		return err
	}
	after, err := j.branchEvidence(e, d, ops.now().UTC(), false)
	if err != nil || before != after {
		return errRepairJournal
	}
	if _, err := root.Lstat("branch-confirmed.json"); errors.Is(err, fs.ErrNotExist) {
		if err := j.record("branch-confirmed", after); err != nil {
			return err
		}
	}
	confirmed, err := j.branchEvidence(e, d, ops.now().UTC(), true)
	if err != nil || confirmed != after {
		return errRepairJournal
	}
	return nil
}

func (r repairDispatch) firstBranch(w firstBranchReservation, e contracts.Enrollment, now time.Time) bool {
	pin, err := contracts.Digest(w)
	return err == nil && pin == r.IntentSHA256 && r.App.Effect == "push" && r.App.Permission == "contents:write" && r.App.Target.Deadline.Equal(e.ExpiresAt) &&
		r.matchesOriginalTarget(w.Draft, e, w.Admission.At, now)
}

func (j trialJournal) branchEvidence(e contracts.Enrollment, d repairDraftIntent, now time.Time, confirmed bool) (string, error) {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return "", errRepairJournal
	}
	defer root.Close()
	intent, err := github.FirstBranchIntent(d.Intent, d.marker())
	var a trialAdmission
	var w firstBranchReservation
	var receipt repairDispatch
	if err != nil || !now.Before(e.ExpiresAt) || readPrivatePlanAt("admitted.json", &a, 8192, root) != nil ||
		readPrivatePlanAt("intent-branch.json", &w, 8192, root) != nil || w.Admission != a || w.Intent != intent || w.Draft != d ||
		!(repairPublication{Admission: a, Draft: d}).matches(j.scope, d, e, now) ||
		readPrivatePlanAt("branch-dispatch.json", &receipt, 8192, root) != nil || !receipt.firstBranch(w, e, now) {
		return "", errRepairJournal
	}
	digest, err := contracts.Digest(receipt)
	if err != nil {
		return "", err
	}
	var saved string
	if err := readPrivatePlanAt("branch-confirmed.json", &saved, 8192, root); err != nil {
		if confirmed || !errors.Is(err, fs.ErrNotExist) {
			return "", errRepairJournal
		}
	} else if saved != digest {
		return "", errRepairJournal
	}
	return digest, nil
}

// pushRestoredBranch uses a distinct push decision and the first verified
// handoff. It cannot open a PR or authorize the correction.
func (c *Controller) pushRestoredBranch(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, home, correction string, signer appsign.Pin, authorize func(context.Context, github.TrialWriteIntent, repairDraftIntent) error) error {
	if authorize == nil {
		return errRepairJournal
	}
	plan, err := c.originalWritePlan(ctx, r, m, cfg, home, correction, signer, "push")
	if err != nil {
		return err
	}
	e, d, pub := c.enrollment, plan.draft, plan.publisher
	intent, err := github.FirstBranchIntent(d.Intent, d.marker())
	if err != nil {
		return err
	}
	revision := trialRevisionGuard(cfg.ProviderSettingsRoot, cfg.RepairGrant.SettingsRevision)
	return plan.journal.ensureFirstBranch(ctx, e, d, firstBranchOperations{
		now: c.now,
		guard: func(ctx context.Context) error {
			if err := authorize(ctx, intent, d); err != nil {
				return err
			}
			if err := revision(ctx); err != nil {
				return err
			}
			return m.Validate(e, c.now().UTC())
		},
		push: func(ctx context.Context, reserve func(github.TrialWriteIntent) error, guard func(context.Context) error) (github.AppScopeObservation, error) {
			var app github.AppScopeObservation
			err := c.WithReviewedHandoff(ctx, r, m, plan.original, cfg.CandidateRoot, func(ctx context.Context, dir, format string) error {
				read, closeReader, err := plan.trial.OpenReader(ctx, d.Intent.Repository, "", "")
				if err != nil {
					return err
				}
				pub.Reserve, pub.Guard = reserve, guard
				app, err = pub.CreateRepairBranch(read, e, d.Intent, d.marker(), dir, format)
				if cleanup := closeReader(); cleanup != nil {
					app.State = "unconfirmed"
					return errors.Join(err, cleanup)
				}
				return err
			})
			if err != nil {
				app.State = "unconfirmed"
			}
			return app, err
		},
		confirm: func(ctx context.Context) error {
			read, closeReader, err := plan.trial.OpenReader(ctx, d.Intent.Repository, "", "")
			if err != nil {
				return err
			}
			reader := plan.publisher
			reader.Guard = func(ctx context.Context) error {
				if err := revision(ctx); err != nil {
					return err
				}
				return m.Validate(e, c.now().UTC())
			}
			return errors.Join(reader.ConfirmRepairBranch(read, e, d.Intent, d.marker()), closeReader())
		},
	})
}
