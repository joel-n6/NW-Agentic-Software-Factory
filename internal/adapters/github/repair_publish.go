package github

import (
	"context"
	"path/filepath"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// AdvanceRepair transports one already reserved correction. The Git response
// cannot confirm publication. That needs an independent read after cleanup.
func (t TrialPublisher) AdvanceRepair(ctx context.Context, e contracts.Enrollment, target Target, dir, format string) (AppScopeObservation, error) {
	var empty AppScopeObservation
	reader, ok := ctx.Value(reviewReadKey{}).(reviewReader)
	if !ok || reader.service == nil || reader.root != t.root() || t.JWT == nil || t.Guard == nil ||
		!filepath.IsAbs(dir) || (format != "sha1" && format != "sha256") || !t.matchesRepairTarget(e, target, time.Now().UTC()) {
		return empty, hostedHold("repair publisher unavailable or target changed")
	}
	if err := gitPushAvailable(); err != nil {
		return empty, err
	}
	if err := t.Guard(ctx); err != nil {
		return empty, err
	}
	jwt, err := t.JWT(t.Installation.AppID)
	if err != nil {
		return empty, err
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	var attempted bool
	observed, err := withAppScope(ctx, e, target, t.Installation, "push", jwt, client, apiOrigin, apiVersion, time.Now, t.Target.PublisherBotID,
		func(op context.Context, _ *appScopeHTTP, token string, expires time.Time) error {
			if err := t.Guard(op); err != nil {
				return err
			}
			if op.Err() != nil || !time.Now().Before(expires) || !time.Now().Before(target.Deadline) {
				return hostedHold("repair dispatch window ended")
			}
			result := pushGitRepair(op, dir, t.WriteScope(), t.Target.Pull, target.HeadSHA, format, token)
			attempted = result.ProcessStarted
			if !attempted {
				return hostedHold("repair Git transport unavailable")
			}
			return nil
		})
	if !attempted {
		// Successful token cleanup before a failed preflight cannot serve as a
		// dispatch receipt for a later head observed on GitHub.
		observed.State = "unconfirmed"
		if err == nil {
			err = hostedHold("repair dispatch not observed")
		}
	}
	return observed, err
}

func (t TrialPublisher) matchesRepairTarget(e contracts.Enrollment, target Target, now time.Time) bool {
	a := t.Target
	if e.Delivery == nil || e.Delivery.FundedPublicTask || e.Validate(now) != nil || target.validate(e) != nil || a.Pull.Validate() != nil {
		return false
	}
	g := e.Delivery.RepairGrant
	return g.Validate() == nil && g.Repository == a.Repository && g.Issue == a.Issue && g.CriteriaSHA256 == a.Criteria &&
		a.PublisherBotID != 0 && t.Installation.AppID != 0 && a.Branch == TrialBase && a.Pull.Scope == e.Scope && a.Pull.Base == e.BaseRevision &&
		target.DraftID == a.Pull.PullID && target.DraftNumber == a.Pull.PullNumber && target.HeadSHA != a.Pull.Head &&
		target.Owner == a.Repository.Owner && target.Repository == a.Repository.Name && target.RepositoryID == a.Repository.ID && target.HeadRepositoryID == a.Repository.ID &&
		target.HeadBranch == t.branch() && target.BaseBranch == TrialBase && target.Deadline.Equal(e.ExpiresAt) &&
		target.CheckName == g.Check.Name && target.CheckAppID == g.Check.AppID
}
