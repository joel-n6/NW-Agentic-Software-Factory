package control

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/appsign"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// Approval of the handoff alone confers neither publication permission.
type originalWriter struct {
	signer appsign.Pin
	push   func(context.Context, github.TrialWriteIntent, repairDraftIntent) error
	draft  func(context.Context, repairDraftIntent) error
}

func (c *Controller) publishOriginalDraft(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, plan originalWrite, w originalWriter) (repairPublication, error) {
	if w.push == nil || w.draft == nil {
		return repairPublication{}, errRepairJournal
	}
	intent, err := github.FirstBranchIntent(plan.draft.Intent, plan.draft.marker())
	if err != nil {
		return repairPublication{}, err
	}
	branch := c.originalBranchOperations(r, m, cfg, plan, intent, w.push)
	draft := c.originalDraftOperations(ctx, m, cfg, plan, w.draft)
	return plan.journal.publishOriginal(ctx, c.enrollment, plan.draft, branch, draft)
}

// Claim only a new issue directory. A previously admitted documentation run,
// a partial claim or an enrollment for another handoff cannot resume here.
type originalClaim struct {
	Admission trialAdmission    `json:"admission"`
	Draft     repairDraftIntent `json:"draft"`
}

func (j trialJournal) claimOriginal(ctx context.Context, e contracts.Enrollment, d repairDraftIntent, clock func() time.Time, admit func(context.Context) error) error {
	now := clock().UTC()
	if e.Delivery == nil || !now.Before(e.ExpiresAt) {
		return errRepairJournal
	}
	a := trialAdmission{Issue: j.scope.Issue, Base: j.scope.Base, Revision: e.Delivery.RepairGrant.SettingsRevision, At: now}
	if !(repairPublication{Admission: a, Draft: d}).matches(j.scope, d, e, now) {
		return errRepairJournal
	}
	if _, err := github.FirstBranchIntent(d.Intent, d.marker()); err != nil {
		return err
	}
	parent, err := privateInstallRoot(filepath.Dir(j.dir))
	if err != nil {
		return err
	}
	defer parent.Close()
	if _, err := parent.Lstat(filepath.Base(j.dir)); errors.Is(err, fs.ErrNotExist) {
		if err := admit(ctx); err != nil {
			return err
		}
		if ctx.Err() != nil || !clock().Before(e.ExpiresAt) {
			return errRepairJournal
		}
		fresh, err := startTrialJournal(j.dir, j.scope, j.output)
		if err != nil {
			return err
		}
		if err = fresh.record("admitted", a); err != nil {
			return err
		}
		if err = fresh.record("original", originalClaim{Admission: a, Draft: d}); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	return j.checkOriginalClaim(e, d, clock().UTC())
}

func (j trialJournal) checkOriginalClaim(e contracts.Enrollment, d repairDraftIntent, now time.Time) error {
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var p repairPublication
	var claim originalClaim
	if !now.Before(e.ExpiresAt) || readPrivatePlanAt("admitted.json", &p.Admission, 8192, root) != nil ||
		readPrivatePlanAt("original.json", &claim, 8192, root) != nil || claim.Admission != p.Admission {
		return errRepairJournal
	}
	p.Draft = claim.Draft
	if !p.matches(j.scope, d, e, now) {
		return errRepairJournal
	}
	return nil
}

// Restart at the last independently confirmed boundary. Once a branch
// receipt exists, replaying the pre-push inventory would reject our own PR.
func (j trialJournal) publishOriginal(ctx context.Context, e contracts.Enrollment, d repairDraftIntent, b firstBranchOperations, o draftOperations) (repairPublication, error) {
	var empty repairPublication
	if b.guard == nil || o.guard == nil || b.now == nil || o.now == nil || ctx.Err() != nil {
		return empty, errRepairJournal
	}
	push, draft := b.guard, o.guard
	if err := draft(ctx); err != nil {
		return empty, err
	}
	admit := func(ctx context.Context) error {
		if b.preflight == nil {
			return errRepairJournal
		}
		if err := push(ctx); err != nil {
			return err
		}
		if err := b.preflight(ctx); err != nil {
			return err
		}
		// A network check can span a settings change or a pause.
		if err := draft(ctx); err != nil {
			return err
		}
		return push(ctx)
	}
	if err := j.claimOriginal(ctx, e, d, b.now, admit); err != nil {
		return empty, err
	}
	b.guard = func(ctx context.Context) error {
		if err := push(ctx); err != nil {
			return err
		}
		if err := draft(ctx); err != nil {
			return err
		}
		return j.checkOriginalClaim(e, d, b.now().UTC())
	}
	if _, err := os.Lstat(j.path("branch-confirmed")); errors.Is(err, fs.ErrNotExist) {
		if err := j.ensureFirstBranch(ctx, e, d, b); err != nil {
			return empty, err
		}
	} else if err != nil {
		return empty, err
	}
	pin, err := j.originalEvidence(e, d, o.now().UTC())
	if err != nil {
		return empty, err
	}
	o.guard = func(ctx context.Context) error {
		if err := draft(ctx); err != nil {
			return err
		}
		now := o.now().UTC()
		if current, err := j.originalEvidence(e, d, now); err != nil || current != pin {
			return errRepairJournal
		}
		return nil
	}
	return j.ensureRepairDraft(ctx, e, d, o)
}

// Later service decisions and pushes must still match both the original
// admission and the verified push. The PR receipt alone is insufficient.
func (j trialJournal) originalEvidence(e contracts.Enrollment, d repairDraftIntent, now time.Time) (string, error) {
	if err := j.checkOriginalClaim(e, d, now); err != nil {
		return "", err
	}
	return j.branchEvidence(e, d, now, true)
}
