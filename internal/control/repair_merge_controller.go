package control

import (
	"bytes"
	"context"
	"errors"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// The operator controller reserves a fresh merge independently of reviews.
// Reconciliation never reserves an operator action or opens a publisher.
type repairMergeControl func(context.Context, string, func() error, func() (string, error)) error

func (j trialJournal) chooseRepairMerge(ctx context.Context, w github.RepairReviewWindow, prepare func(context.Context) (github.RepairMergePlan, error)) (github.RepairMergePlan, bool, error) {
	var empty github.RepairMergePlan
	if err := ctx.Err(); err != nil {
		return empty, false, err
	}
	if j.noMergeStarted() != nil {
		saved, err := j.reservedRepairMerge()
		if err != nil || saved.Window != w {
			return empty, false, errRepairJournal
		}
		return saved, true, nil
	}
	if prepare == nil {
		return empty, false, errRepairJournal
	}
	plan, err := prepare(ctx)
	if err != nil {
		return empty, false, err
	}
	if plan.Window != w || j.noMergeStarted() != nil {
		return empty, false, errRepairJournal
	}
	return plan, false, nil
}

// Recheck all three publication receipts without filling gaps in the journal.
func (j trialJournal) verifyMergeRecords(ctx context.Context, e contracts.Enrollment, p repairPublication, plan github.RepairMergePlan, reviewer github.AppInstallationTarget, now time.Time, valid func(providerconfig.ServiceDecision) bool) error {
	w, live := plan.Window, plan.Observed
	if valid == nil || w.Marker != p.Draft.marker() || w.First != p.Pull.Head || !contracts.IsDigest(plan.Decision) {
		return errRepairJournal
	}
	if err := j.verifyReviewRequests(e, p, w.CI, w.Ready, live, now); err != nil {
		return err
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var signed providerconfig.ServiceDecision
	var gate string
	if readPrivatePlanAt("signed.json", &signed, 16384, root) != nil || !valid(signed) || readPrivatePlanAt("verified.json", &gate, 8192, root) != nil || gate != plan.Decision {
		return errRepairJournal
	}
	digest, err := contracts.Digest(signed.Statement)
	if err != nil || digest != plan.Decision {
		return errRepairJournal
	}
	s := repairCheckSession{CI: w.CI, Ready: w.Ready, Reviewer: reviewer, Evidence: live.Proof, Decision: digest, Expires: e.ExpiresAt}
	n, err := j.reconcileRepairChecks(ctx, s, live, now, false)
	if err != nil || n != len(repairCheckRoles) {
		return errRepairJournal
	}
	return ctx.Err()
}

func (j trialJournal) finishRepair(ctx context.Context, installed trialController, e contracts.Enrollment, p repairPublication, ci github.DraftCI, ready github.ReadyReceipt, now func() time.Time, authorize func(context.Context) error, perform repairMergeControl) (string, error) {
	if now == nil || authorize == nil || perform == nil || !installed.RunControls || installed.Scope != e.Scope {
		return "", errRepairJournal
	}
	if err := authorize(ctx); err != nil {
		return "", err
	}
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return "", err
	}
	defer root.Close()
	var r readyReservation
	var a providerconfig.SignedAcceptance
	if readPrivatePlanAt("intent-ready.json", &r, 8192, root) != nil || r.CI != ci || r.Intent != ready.Intent || readPrivatePlanAt("acceptance.json", &a, 8192, root) != nil || a.Observation.Pull != ci.Pull || a.Observation.Revision != installed.Revision {
		return "", errRepairJournal
	}
	w := github.RepairReviewWindow{CI: ci, Marker: p.Draft.marker(), First: p.Pull.Head, Ready: ready, Reserved: r.At}
	settings, err := providerconfig.Load(reviewHome)
	if err != nil {
		return "", err
	}
	target, err := settings.RepairPublicationTarget(a)
	if err != nil || target.Repair.StatementFor == nil {
		return "", errRepairJournal
	}
	policy, err := settings.RepairWritePolicy(e, "request_reviews", now())
	if err != nil {
		return "", err
	}
	g := policy.Delegation.Trial
	if !g.SigningReady(target.Profiles.Code.AppID) || g.Publisher != p.Draft.Publisher || g.Publisher.AppID != installed.Publisher.AppID || g.Signing.PublisherKey != installed.Publisher.PublicSHA256 {
		return "", errRepairJournal
	}
	plan, recovering, err := j.chooseRepairMerge(ctx, w, func(ctx context.Context) (github.RepairMergePlan, error) {
		if err := j.reviewRepair(ctx, installed, e, p, ci, ready, now, authorize); err != nil {
			return github.RepairMergePlan{}, err
		}
		reader, cleanup, err := g.OpenReader(ctx, target.Repository, "", "")
		if err != nil {
			return github.RepairMergePlan{}, err
		}
		live, err := github.ObserveRepairReview(reader, target)
		if err := errors.Join(err, cleanup()); err != nil {
			return github.RepairMergePlan{}, err
		}
		digest, err := target.Repair.StatementFor(live.Proof)
		return github.RepairMergePlan{Window: w, Observed: live, Decision: digest}, err
	})
	if err != nil {
		return "", err
	}
	guard := func(ctx context.Context) error {
		if err := authorize(ctx); err != nil {
			return err
		}
		var saved providerconfig.SignedAcceptance
		if readPrivatePlanAt("acceptance.json", &saved, 8192, root) != nil || saved.Observation != a.Observation || !bytes.Equal(saved.Signature, a.Signature) {
			return errRepairJournal
		}
		current, err := providerconfig.Load(reviewHome)
		if err != nil || current.Revision != settings.Revision {
			return errRepairJournal
		}
		if _, err := current.RepairWritePolicy(e, "request_reviews", now()); err != nil {
			return err
		}
		if _, err := current.RepairPublicationTarget(a); err != nil {
			return err
		}
		return j.verifyMergeRecords(ctx, e, p, plan, g.Signing.Reviewer, now(), func(d providerconfig.ServiceDecision) bool { return d.ValidFor(current, a, plan.Observed.Proof) })
	}
	pub := github.TrialPublisher{Target: target, Installation: g.Publisher}
	ops := repairMergeOps{guard: guard, now: now, read: func(ctx context.Context, ack github.MergeAcknowledgment, from, until time.Time) (github.TrialMergeResult, error) {
		reader, cleanup, err := g.OpenReader(ctx, target.Repository, "", "")
		if err != nil {
			return github.TrialMergeResult{}, err
		}
		result, err := pub.ReadRepairMerge(reader, ack, from, until)
		return result, errors.Join(err, cleanup())
	}}
	ops.submit = func(ctx context.Context, reserve func(github.TrialWriteIntent) error) (github.MergeAcknowledgment, github.AppScopeObservation, error) {
		reader, cleanup, err := g.OpenReader(ctx, target.Repository, "", "")
		if err != nil {
			return github.MergeAcknowledgment{}, github.AppScopeObservation{}, err
		}
		writer := pub
		writer.Guard, writer.JWT, writer.Reserve = guard, installed.Publisher.Reader, reserve
		ack, app, err := writer.SubmitRepairMerge(reader, e, plan)
		return ack, app, errors.Join(err, cleanup())
	}
	return j.completeRepairMerge(ctx, e, p, plan, recovering, ops, perform)
}

func (j trialJournal) completeRepairMerge(ctx context.Context, e contracts.Enrollment, p repairPublication, plan github.RepairMergePlan, recovering bool, ops repairMergeOps, perform repairMergeControl) (string, error) {
	if recovering {
		ops.submit = nil
		return j.ensureRepairMerge(ctx, e, p, plan, ops)
	}
	if perform == nil || ops.guard == nil || ops.submit == nil || j.noMergeStarted() != nil {
		return "", errRepairJournal
	}
	var revision string
	err := perform(ctx, plan.Decision, func() error { return ops.guard(ctx) }, func() (string, error) {
		rev, err := j.ensureRepairMerge(ctx, e, p, plan, ops)
		if err != nil {
			return "", err
		}
		revision = rev
		return contracts.SHA256([]byte(rev)), nil
	})
	if err != nil {
		return "", err
	}
	if revision == "" {
		return "", errRepairJournal
	}
	return revision, nil
}
