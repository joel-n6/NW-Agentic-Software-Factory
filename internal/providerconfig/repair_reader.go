package providerconfig

import (
	"context"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ObserveRepairFailure reads evidence only. The caller must supply the original
// publication digest and pull identity from its journal. This cannot reserve an
// attempt, spend money, sign a decision or authorize a branch update.
func ObserveRepairFailure(ctx context.Context, settings string, e contracts.Enrollment, pull contracts.ReviewPullIdentity, publication string) (contracts.DraftRepairFeedback, error) {
	ci, err := ObserveDraftCI(ctx, settings, e, pull, publication)
	if err != nil {
		return contracts.DraftRepairFeedback{}, err
	}
	if ci.Failure.Kind != contracts.DraftRepairCheckFailure {
		return contracts.DraftRepairFeedback{}, ErrDenied
	}
	return ci.Failure, nil
}

// ObserveDraftCI rechecks the enrollment, settings and reader after cleanup.
func ObserveDraftCI(ctx context.Context, settings string, e contracts.Enrollment, pull contracts.ReviewPullIdentity, publication string) (github.DraftCI, error) {
	return observeRepairCI(ctx, e, pull, publication, func() (Snapshot, error) { return Load(settings) }, time.Now, func(ctx context.Context, t github.DelegatedTarget, reader github.ServiceReader) (github.DraftCI, error) {
		read, closeReader, err := github.WithServiceReader(ctx, t.Repository, t.Issue, reader)
		if err != nil {
			return github.DraftCI{}, err
		}
		feedback, err := github.ObserveDraftCI(read, t, e, publication)
		if closeErr := closeReader(); closeErr != nil {
			return github.DraftCI{}, closeErr
		}
		return feedback, err
	})
}

func observeRepairCI(ctx context.Context, e contracts.Enrollment, pull contracts.ReviewPullIdentity, publication string,
	load func() (Snapshot, error), now func() time.Time, read func(context.Context, github.DelegatedTarget, github.ServiceReader) (github.DraftCI, error)) (github.DraftCI, error) {
	var empty github.DraftCI
	current := func() (github.DelegatedTarget, github.ServiceReader, error) {
		if ctx.Err() != nil || !contracts.IsDigest(publication) || e.Delivery == nil || e.Validate(now().UTC()) != nil || e.Scope != pull.Scope || pull.Base != e.BaseRevision {
			return github.DelegatedTarget{}, github.ServiceReader{}, ErrDenied
		}
		snapshot, err := load()
		if err != nil {
			return github.DelegatedTarget{}, github.ServiceReader{}, err
		}
		target, pin, err := snapshot.repairReader(e, pull)
		if err != nil || ctx.Err() != nil || e.Validate(now().UTC()) != nil {
			return github.DelegatedTarget{}, github.ServiceReader{}, ErrDenied
		}
		return target, pin, nil
	}
	t, reader, err := current()
	if err != nil {
		return empty, err
	}
	result, err := read(ctx, t, reader)
	if err != nil {
		return empty, err
	}
	again, pin, err := current()
	if err != nil || again != t || pin != reader {
		return empty, ErrDenied
	}
	return result, nil
}

func (s Snapshot) repairReader(e contracts.Enrollment, pull contracts.ReviewPullIdentity) (github.DelegatedTarget, github.ServiceReader, error) {
	policy, err := s.repairPolicy(e)
	if err != nil {
		return github.DelegatedTarget{}, github.ServiceReader{}, err
	}
	g := e.Delivery.RepairGrant
	live, err := s.AcceptanceTarget(AcceptanceRequest{Revision: g.SettingsRevision, Pull: pull, Issue: g.Issue, Criteria: g.CriteriaSHA256})
	if err != nil {
		return github.DelegatedTarget{}, github.ServiceReader{}, err
	}
	return live, *policy.Delegation.Trial.Signing.Reader, nil
}

func (s Snapshot) repairPolicy(e contracts.Enrollment) (ReleasePolicy, error) {
	p, err := s.matchRepairTrial(e)
	if err != nil || p.Delegation.Review != "automatic" || !s.permitsRepair(e.Scope) {
		return ReleasePolicy{}, ErrDenied
	}
	return p, nil
}

// matchRepairTrial binds the editor's policy to this exact delivery. Each
// caller checks the separate permissions needed for its own effect.
func (s Snapshot) matchRepairTrial(e contracts.Enrollment) (ReleasePolicy, error) {
	delivery, scope := e.Delivery, e.Scope
	if delivery == nil {
		return ReleasePolicy{}, ErrDenied
	}
	var empty ReleasePolicy
	g := e.Delivery.RepairGrant
	if s.Config.Validate() != nil || g.Validate() != nil || delivery.FundedPublicTask || !contracts.PythonCheckPath(delivery.File) {
		return empty, ErrDenied
	}
	connection, err := s.Selected(scope)
	if err != nil || connection.RouteID != SyntheticRoute {
		return empty, ErrDenied
	}
	policy, err := s.ReleasePolicy(scope)
	if err != nil || !policy.valid() || policy.GitHub == nil || *policy.GitHub != g.Repository || policy.Delegation == nil ||
		policy.Delegation.Service != g.Service || policy.Delegation.Trial == nil || !policy.Delegation.Trial.readerReady() ||
		!strings.HasPrefix(delivery.File, policy.Delegation.Directory+"/") || s.Revision != g.SettingsRevision ||
		!policy.Delegation.Trial.Repair.matches(e) || policy.Delegation.Trial.Issue != g.Issue || policy.Delegation.Trial.Criteria != g.CriteriaSHA256 {
		return empty, ErrDenied
	}
	for _, path := range policy.SoloHoldPaths {
		if path == delivery.File || strings.HasPrefix(delivery.File, path+"/") {
			return empty, ErrDenied
		}
	}
	return policy, nil
}

// RecoverRepairDraft uses only the independent service reader. A missing
// response never authorizes the publisher to send a second creation request.
func RecoverRepairDraft(ctx context.Context, settings string, e contracts.Enrollment, intent github.TrialWriteIntent, marker string, admitted time.Time) (contracts.ReviewPullIdentity, error) {
	return readRepairDraft(ctx, settings, e, intent, marker, admitted, nil)
}

// ConfirmRepairAdvance reconciles a conditional update on the recorded draft.
// An absent or stale head is a hold, never permission for a second push.
func ConfirmRepairAdvance(ctx context.Context, settings string, e contracts.Enrollment, intent github.TrialWriteIntent, marker string, admitted time.Time, advance github.RepairAdvance) (contracts.ReviewPullIdentity, error) {
	return readRepairDraft(ctx, settings, e, intent, marker, admitted, &advance)
}

func readRepairDraft(ctx context.Context, settings string, e contracts.Enrollment, intent github.TrialWriteIntent, marker string, admitted time.Time, advance *github.RepairAdvance) (contracts.ReviewPullIdentity, error) {
	var empty contracts.ReviewPullIdentity
	current := func() (ReleasePolicy, error) {
		if ctx.Err() != nil || e.Delivery == nil || e.Validate(time.Now().UTC()) != nil {
			return ReleasePolicy{}, ErrDenied
		}
		s, err := Load(settings)
		if err != nil {
			return ReleasePolicy{}, err
		}
		policy, err := s.repairPolicy(e)
		if err != nil || policy.Delegation.Trial.Publisher.AppID != intent.Publisher || policy.Delegation.Trial.Base != e.BaseRevision {
			return ReleasePolicy{}, ErrDenied
		}
		return policy, nil
	}
	policy, err := current()
	if err != nil {
		return empty, err
	}
	d := policy.Delegation
	reader := *d.Trial.Signing.Reader
	read, closeReader, err := github.WithServiceReader(ctx, *policy.GitHub, d.Trial.Issue, reader)
	if err != nil {
		return empty, err
	}
	id, err := github.RecoverRepairDraft(read, intent, marker, d.PublisherBotID, *policy.Reviews, e, admitted, advance)
	if closeErr := closeReader(); closeErr != nil {
		return empty, closeErr
	}
	if err != nil {
		return empty, err
	}
	again, err := current()
	if err != nil || *again.Delegation.Trial.Signing.Reader != reader || again.Delegation.PublisherBotID != d.PublisherBotID || *again.Reviews != *policy.Reviews {
		return empty, ErrDenied
	}
	return id, nil
}

// RepairWritePolicy checks the separate GUI preference for each effect.
// A matching preference never grants authority to perform the operation.
func (s Snapshot) RepairWritePolicy(e contracts.Enrollment, stage string, now time.Time) (ReleasePolicy, error) {
	reviews := stage == "ready" || stage == "request_reviews"
	if (!reviews && stage != "push" && stage != "draft") || e.Delivery == nil || e.Validate(now.UTC()) != nil {
		return ReleasePolicy{}, ErrDenied
	}
	p, err := s.repairPolicy(e)
	if err != nil || p.Delegation.Trial.Base != e.BaseRevision || reviews && !p.Delegation.Trial.RequestReviews {
		return ReleasePolicy{}, ErrDenied
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope == e.Scope {
			choice, _ := preference(s.Config.Involvement, repo.Involvement, stage)
			if choice == "automatic" {
				return p, nil
			}
			break
		}
	}
	return ReleasePolicy{}, ErrDenied
}

func (s Snapshot) permitsRepair(scope contracts.Scope) bool {
	connection, err := s.Selected(scope)
	if err != nil || connection.RouteID != SyntheticRoute {
		return false
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope == scope {
			if choice, _ := preference(s.Config.Involvement, repo.Involvement, "repair"); choice != "automatic" {
				return false
			}
		}
	}
	if budget := s.Config.Budget; budget != nil {
		for _, limit := range budget.Limits("", scope) {
			if limit.Repairs == 0 {
				return false
			}
		}
	}
	return true
}
