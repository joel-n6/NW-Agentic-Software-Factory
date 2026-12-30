package control

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/evidence"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/workflows"
)

// driveRepairDraft stops at a CI-confirmed draft. The caller must obtain fresh
// acceptance and reviews for the returned head before considering a merge.
func (c *Controller) driveRepairDraft(ctx context.Context, r contracts.EnrollmentReceipt, m contracts.Manifest, cfg ClampDeliveryConfig, correction string, first originalWriter, next correctionWriter) (contracts.ReviewPullIdentity, error) {
	if os.Geteuid() == 0 || cfg.ProviderSettingsRoot != reviewHome || first.push == nil || first.draft == nil || next.authorize == nil || first.signer.AppID != next.signer.AppID || first.signer.PublicSHA256 != next.signer.PublicSHA256 {
		return contracts.ReviewPullIdentity{}, errRepairJournal
	}
	plan, err := c.originalWritePlan(ctx, r, m, cfg, reviewHome, correction, first.signer)
	if err != nil {
		return contracts.ReviewPullIdentity{}, err
	}
	e := c.enrollment
	return plan.journal.routeDraft(ctx, e, plan.draft, draftRoute{
		now:    c.now,
		status: func() (contracts.Admission, error) { return c.draftRepairStatus(ctx, r, m, plan.original.Run) },
		open:   func() (repairPublication, error) { return c.publishOriginalDraft(ctx, r, m, cfg, plan, first) },
		observe: func(id contracts.ReviewPullIdentity, pin string) (github.DraftCI, error) {
			return providerconfig.ObserveDraftCI(ctx, reviewHome, e, id, pin)
		},
		untouched: func() error { return (evidence.Store{Root: e.EvidenceRoot}).CheckNoDraftRepair(ctx, plan.original) },
		request:   func() (contracts.Admission, error) { return c.requestDelegatedRepair(ctx, r, m, cfg, correction) },
		advance: func(expected repairAdvancePlan) error {
			return c.publishRestoredRepair(ctx, r, m, cfg, reviewHome, expected, next)
		},
	})
}

var errRepairPending = errors.New("awaiting the reserved correction and its verified handoff")

type draftRoute struct {
	now       func() time.Time
	status    func() (contracts.Admission, error)
	open      func() (repairPublication, error)
	observe   func(contracts.ReviewPullIdentity, string) (github.DraftCI, error)
	untouched func() error
	request   func() (contracts.Admission, error)
	advance   func(repairAdvancePlan) error
}

func repairUnreserved(err error) bool {
	var coded *contracts.Error
	return errors.As(err, &coded) && coded.Code == contracts.CodeMissingLineage && coded.Message == workflows.DraftRepairUnreservedReason
}

// Query the original workflow before reconciling the first head. A reserved
// child may already have advanced the branch when the last response was lost.
func (j trialJournal) routeDraft(ctx context.Context, e contracts.Enrollment, d repairDraftIntent, ops draftRoute) (contracts.ReviewPullIdentity, error) {
	var empty contracts.ReviewPullIdentity
	if ctx.Err() != nil || !ops.now().Before(e.ExpiresAt) {
		return empty, errRepairJournal
	}
	child, err := ops.status()
	if err != nil {
		if !repairUnreserved(err) {
			return empty, err
		}
		if ctx.Err() != nil || !ops.now().Before(e.ExpiresAt) {
			return empty, errRepairJournal
		}
		p, err := ops.open()
		if err != nil {
			return empty, err
		}
		pin, err := contracts.Digest(p)
		if err != nil || p.Draft != d || p.Pull.Validate() != nil {
			return empty, errRepairJournal
		}
		ci, err := ops.observe(p.Pull, pin)
		if err != nil {
			return empty, err
		}
		current, err := j.repairRecords(d, e, ops.now().UTC())
		if err != nil || p != current || ctx.Err() != nil || !ops.now().Before(e.ExpiresAt) || ci.Pull != p.Pull || ci.PublicationSHA256 != pin || !contracts.IsDigest(ci.ChecksSHA256) {
			return empty, errRepairJournal
		}
		if err := j.confirmFirstCI(ci, true); err != nil {
			return empty, err
		}
		if ci.Failure == (contracts.DraftRepairFeedback{}) {
			if err := ops.untouched(); err != nil {
				return empty, err
			}
			if _, err := ops.status(); !repairUnreserved(err) || ctx.Err() != nil || !ops.now().Before(e.ExpiresAt) {
				return empty, errRepairJournal
			}
			return p.Pull, nil
		}
		if ci.Failure.Kind != contracts.DraftRepairCheckFailure {
			return empty, errRepairJournal
		}
		child, err = ops.request()
		if err != nil {
			return empty, err
		}
	}
	p, err := j.repairRecords(d, e, ops.now().UTC())
	if err != nil || ctx.Err() != nil || !ops.now().Before(e.ExpiresAt) {
		return empty, errRepairJournal
	}
	if child.DraftRepair == nil || child.DraftRepair.Service.Signature == "" || child.DraftRepair.OriginalRun != d.Run || child.DraftRepair.OwnerUID != 0 {
		return empty, errRepairJournal
	}
	switch child.State {
	case "ADMITTED", "RUNNING", "FINALIZING":
		return empty, errRepairPending
	case "FAILED", "STOPPED":
		return empty, errRepairExhausted
	}
	plan, err := p.restoredAdvance(child)
	if err != nil {
		return empty, err
	}
	ci, err := j.firstCI()
	if err != nil || ci.Pull != p.Pull || ci.PublicationSHA256 != plan.Publication || ci.Failure != child.DraftRepair.Feedback || !contracts.IsDigest(ci.ChecksSHA256) {
		return empty, errRepairJournal
	}
	if err := ops.advance(plan); err != nil {
		return empty, err
	}
	id := p.Pull
	id.Head = plan.Successor
	return id, nil
}

func (j trialJournal) firstCI() (github.DraftCI, error) {
	var ci github.DraftCI
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return ci, errRepairJournal
	}
	defer root.Close()
	err = readPrivatePlanAt("original-ci.json", &ci, 8192, root)
	return ci, err
}

// Never turn a retained failure into a clean first attempt after restart.
func (j trialJournal) confirmFirstCI(ci github.DraftCI, create bool) error {
	// A missing Temporal reservation cannot erase a prior dispatch or attempt.
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return errRepairJournal
	}
	defer root.Close()
	for _, name := range []string{"intent-advance", "advance-dispatch", "advanced", "corrected-ci"} {
		if _, err := root.Lstat(name + ".json"); !errors.Is(err, fs.ErrNotExist) {
			return errRepairJournal
		}
	}

	saved, err := j.firstCI()
	if create && errors.Is(err, fs.ErrNotExist) {
		if err := j.record("original-ci", ci); err != nil {
			return err
		}
		saved, err = j.firstCI()
	}
	if err != nil || saved != ci {
		return errRepairJournal
	}
	return nil
}
