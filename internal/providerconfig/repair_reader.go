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
	return observeRepairFailure(ctx, e, pull, publication, func() (Snapshot, error) { return Load(settings) }, time.Now, func(ctx context.Context, t github.DelegatedTarget, reader github.ServiceReader) (contracts.DraftRepairFeedback, error) {
		read, closeReader, err := github.WithServiceReader(ctx, t.Repository, t.Issue, reader)
		if err != nil {
			return contracts.DraftRepairFeedback{}, err
		}
		feedback, err := github.ObserveDelegatedRepair(read, t, e, publication)
		if closeErr := closeReader(); closeErr != nil {
			return contracts.DraftRepairFeedback{}, closeErr
		}
		return feedback, err
	})
}

func observeRepairFailure(ctx context.Context, e contracts.Enrollment, pull contracts.ReviewPullIdentity, publication string,
	load func() (Snapshot, error), now func() time.Time, read func(context.Context, github.DelegatedTarget, github.ServiceReader) (contracts.DraftRepairFeedback, error)) (contracts.DraftRepairFeedback, error) {
	var empty contracts.DraftRepairFeedback
	current := func() (github.DelegatedTarget, github.ServiceReader, error) {
		if ctx.Err() != nil || !contracts.IsDigest(publication) || e.Delivery == nil || e.Validate(now().UTC()) != nil || e.Scope != pull.Scope || pull.Base != e.BaseRevision {
			return github.DelegatedTarget{}, github.ServiceReader{}, ErrDenied
		}
		snapshot, err := load()
		if err != nil {
			return github.DelegatedTarget{}, github.ServiceReader{}, err
		}
		target, pin, err := snapshot.repairReader(e.Delivery, pull)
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

func (s Snapshot) repairReader(delivery *contracts.DeliveryTarget, pull contracts.ReviewPullIdentity) (github.DelegatedTarget, github.ServiceReader, error) {
	var target github.DelegatedTarget
	var reader github.ServiceReader
	g := delivery.RepairGrant
	if s.Config.Validate() != nil || g.Validate() != nil || delivery.FundedPublicTask || !contracts.PythonCheckPath(delivery.File) {
		return target, reader, ErrDenied
	}
	connection, err := s.Selected(pull.Scope)
	if err != nil || connection.RouteID != SyntheticRoute {
		return target, reader, ErrDenied
	}
	for _, repo := range s.Config.Repositories {
		if repo.Scope == pull.Scope {
			if choice, _ := preference(s.Config.Involvement, repo.Involvement, "repair"); choice != "automatic" {
				return target, reader, ErrDenied
			}
		}
	}
	if budget := s.Config.Budget; budget != nil {
		for _, limit := range budget.Limits("", pull.Scope) {
			if limit.Repairs == 0 {
				return target, reader, ErrDenied
			}
		}
	}
	live, err := s.AcceptanceTarget(AcceptanceRequest{Revision: g.SettingsRevision, Pull: pull, Issue: g.Issue, Criteria: g.CriteriaSHA256})
	if err != nil || live.Repository != g.Repository || !strings.HasPrefix(delivery.File, live.Directory+"/") {
		return target, reader, ErrDenied
	}
	policy, err := s.ReleasePolicy(pull.Scope)
	if err != nil || policy.Delegation == nil || policy.Delegation.Service != g.Service || policy.Delegation.Trial == nil || !policy.Delegation.Trial.readerReady() {
		return target, reader, ErrDenied
	}
	for _, path := range policy.SoloHoldPaths {
		if path == delivery.File || strings.HasPrefix(delivery.File, path+"/") {
			return target, reader, ErrDenied
		}
	}
	return live, *policy.Delegation.Trial.Signing.Reader, nil
}
