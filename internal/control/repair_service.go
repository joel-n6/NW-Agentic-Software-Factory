package control

import (
	"bytes"
	"context"
	"errors"
	"io/fs"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type repairDecisionOps struct {
	now    func() time.Time
	guard  func(context.Context) error
	decide func(context.Context, *providerconfig.ServiceDecision) error
	verify func(providerconfig.ServiceDecision) bool
}

// A lost reply can be recovered from the service's immutable decision cache.
// A later publication is never evidence of a missing earlier signature.
func (j trialJournal) ensureRepairDecision(ctx context.Context, s repairCheckSession, live github.RepairReviewState, ops repairDecisionOps) error {
	if ops.now == nil || ops.guard == nil || ops.verify == nil || s.Ready.Intent.TrialWriteScope != j.scope {
		return errRepairJournal
	}
	ctx, cancel := context.WithDeadline(ctx, s.Expires)
	defer cancel()
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	read := func(key string, out any) error { return readPrivatePlanAt(key+".json", out, 16384, root) }
	guard := func() error {
		if ctx.Err() != nil || j.noMergeStarted() != nil {
			return errRepairJournal
		}
		if err := ops.guard(ctx); err != nil {
			return err
		}
		var ready github.ReadyReceipt
		if read("requests_checked", &ready) != nil || ready != s.Ready || !s.matches(live, ops.now()) {
			return errRepairJournal
		}
		return ctx.Err()
	}
	if err := guard(); err != nil {
		return err
	}
	var timing trialReviewTiming
	var signed providerconfig.ServiceDecision
	var pin string
	timingErr := read("review-ready", &timing)
	signedErr := read("signed", &signed)
	pinErr := read("decision", &pin)
	if errors.Is(pinErr, fs.ErrNotExist) {
		if later, err := j.hasPublicationRecord(); err != nil || later || live.Published != ([3]github.Check{}) {
			return errRepairJournal
		}
	} else if pinErr != nil || pin != s.Decision || signedErr != nil {
		return errRepairJournal
	}
	if errors.Is(timingErr, fs.ErrNotExist) && errors.Is(signedErr, fs.ErrNotExist) && ops.decide != nil {
		timing = trialReviewTiming{At: ops.now().UTC(), Evidence: s.Evidence}
		if timing.At.Before(s.Ready.At) || !timing.At.Before(s.Expires) {
			return errRepairJournal
		}
		if err := j.record("review-ready", timing); err != nil {
			return err
		}
	} else if timingErr != nil || timing.At.Before(s.Ready.At) || timing.At.After(ops.now()) || timing.Evidence != s.Evidence {
		return errRepairJournal
	}
	if errors.Is(signedErr, fs.ErrNotExist) && ops.decide != nil {
		if err := guard(); err != nil {
			return err
		}
		if err := ops.decide(ctx, &signed); err != nil {
			return err
		}
	} else if signedErr != nil {
		return errRepairJournal
	}
	if err := guard(); err != nil {
		return err
	}
	digest, err := contracts.Digest(signed.Statement)
	if err != nil || digest != s.Decision || !ops.verify(signed) {
		return errRepairJournal
	}
	if signedErr != nil {
		if err := j.record("signed", signed); err != nil {
			return err
		}
	}
	if pinErr != nil {
		if ops.decide == nil {
			return errRepairJournal
		}
		return j.record("decision", s.Decision)
	}
	return nil
}

// reviewRepair uses the independent reader for observations. The only writer
// is the installed review service. authorize revalidates the publication,
// operator controls and acceptance on every transition.
func (j trialJournal) reviewRepair(ctx context.Context, installed trialController, e contracts.Enrollment, p repairPublication, ci github.DraftCI, ready github.ReadyReceipt, now func() time.Time, authorize func(context.Context) error) error {
	if now == nil || authorize == nil || installed.Scope != e.Scope || !contracts.IsDigest(installed.ServiceHash) || !installed.RunControls {
		return errRepairJournal
	}
	ctx, cancel := context.WithDeadline(ctx, e.ExpiresAt)
	defer cancel()
	root, err := privateInstallRoot(j.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	var a providerconfig.SignedAcceptance
	if readPrivatePlanAt("acceptance.json", &a, 8192, root) != nil || a.Observation.Pull != ci.Pull || a.Observation.Revision != installed.Revision || a.Observation.Issue != j.scope.Issue || a.Observation.Criteria != j.scope.Criteria || a.Observation.Repository != j.scope.Repository {
		return errRepairJournal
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
		if err != nil {
			return err
		}
		if _, err := current.RepairWritePolicy(e, "request_reviews", now()); err != nil {
			return err
		}
		if _, err := current.RepairPublicationTarget(a); err != nil {
			return err
		}
		return ctx.Err()
	}
	if err := guard(ctx); err != nil {
		return err
	}
	snap, err := providerconfig.Load(reviewHome)
	if err != nil {
		return err
	}
	target, err := snap.RepairPublicationTarget(a)
	if err != nil || target.Repair.StatementFor == nil {
		return errRepairJournal
	}
	policy, err := snap.RepairWritePolicy(e, "request_reviews", now())
	if err != nil {
		return err
	}
	g := policy.Delegation.Trial
	if !g.SigningReady(target.Profiles.Code.AppID) || g.Publisher.AppID != installed.Publisher.AppID || g.Signing.PublisherKey != installed.Publisher.PublicSHA256 {
		return errRepairJournal
	}
	read := func(ctx context.Context) (github.RepairReviewState, error) {
		reader, closeReader, err := g.OpenReader(ctx, target.Repository, "", "")
		if err != nil {
			return github.RepairReviewState{}, err
		}
		live, err := github.ObserveRepairReview(reader, target)
		if err := errors.Join(err, closeReader()); err != nil {
			return github.RepairReviewState{}, err
		}
		if err := j.verifyReviewRequests(e, p, ci, ready, live, now()); err != nil {
			return github.RepairReviewState{}, err
		}
		return live, nil
	}
	live, err := read(ctx)
	if err != nil {
		return err
	}
	pin, err := target.Repair.StatementFor(live.Proof)
	if err != nil {
		return err
	}
	session := repairCheckSession{CI: ci, Ready: ready, Reviewer: g.Signing.Reviewer, Evidence: live.Proof, Decision: pin, Expires: e.ExpiresAt}
	helper := func(ctx context.Context, op string, out any) error {
		return trialHelper(ctx, "factory-review-service", installed.ServiceHash, op, j.path("acceptance"), out)
	}
	ops := repairDecisionOps{now: now, guard: guard,
		decide: func(ctx context.Context, out *providerconfig.ServiceDecision) error {
			return helper(ctx, "decide", out)
		},
		verify: func(d providerconfig.ServiceDecision) bool {
			current, err := providerconfig.Load(reviewHome)
			return err == nil && d.ValidFor(current, a, live.Proof)
		}}
	if err := j.ensureRepairDecision(ctx, session, live, ops); err != nil {
		return err
	}
	ops.decide = nil
	return j.ensureRepairChecks(ctx, session, repairCheckOps{now: now, read: read,
		guard: func(ctx context.Context) error { return j.ensureRepairDecision(ctx, session, live, ops) },
		publish: func(ctx context.Context, role string) (github.ReviewCheckPublication, error) {
			var result github.ReviewCheckPublication
			err := helper(ctx, role, &result)
			return result, err
		},
		gate: func(ctx context.Context, pin string) error {
			var result struct {
				State  string                       `json:"state"`
				Pull   contracts.ReviewPullIdentity `json:"pull"`
				Digest string                       `json:"service_statement_sha256"`
			}
			if err := helper(ctx, "gate", &result); err != nil {
				return err
			}
			if result.State != "seven_checks_verified" || result.Pull != ci.Pull || result.Digest != pin {
				return errRepairJournal
			}
			return nil
		}})
}
