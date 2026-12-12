package providerconfig

import (
	"context"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// MergeOwner uses the saved reviewer when the operator requests a named
// account check. A public branch-rules read stays anonymous.
func (p ReleasePolicy) MergeOwner(owner github.MergeOwnerReadback) (github.MergeOwnerReadback, error) {
	pin := p.IndependentReviewer
	if pin == nil || owner.Reviewer == "" && owner.Contributor == "" {
		return owner, nil
	}
	if owner.Reviewer != "" && !strings.EqualFold(owner.Reviewer, pin.Login) {
		return github.MergeOwnerReadback{}, contracts.Reject(contracts.CodeConflict, "reviewer differs from the saved repository policy")
	}
	owner.Reviewer, owner.ReviewerID = pin.Login, pin.ID
	return owner, nil
}

func ObserveMergeProtection(ctx context.Context, path string, scope contracts.Scope, revision string, owner github.MergeOwnerReadback) (github.MergeProtectionObservation, error) {
	var out github.MergeProtectionObservation
	saved, err := Load(path)
	if err != nil {
		return out, err
	}
	if saved.Revision != revision {
		return out, ErrConflict
	}
	policy, err := saved.ReleasePolicy(scope)
	if err != nil {
		return out, err
	}
	if policy.GitHub == nil {
		return out, ErrDenied
	}
	var reviews contracts.ReviewProfiles
	if policy.Reviews != nil {
		reviews = *policy.Reviews
	}
	owner, err = policy.MergeOwner(owner)
	if err != nil {
		return out, err
	}
	report, err := github.ObserveMergeProtection(ctx, *policy.GitHub, policy.Branch, policy.Strategy, reviews, owner)
	if err != nil {
		return out, err
	}
	current, err := Load(path)
	if err != nil {
		return out, err
	}
	if current.Revision != revision {
		return out, ErrConflict
	}
	return report, nil
}
