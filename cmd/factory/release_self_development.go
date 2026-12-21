package main

import (
	"context"
	"flag"
	"io"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/candidate"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type selfDevelopmentEvidence struct {
	SchemaVersion int                                `json:"schema_version"`
	State         string                             `json:"state"`
	Reason        string                             `json:"reason,omitempty"`
	Protection    *github.MergeProtectionObservation `json:"protection,omitempty"`
	HumanMerge    *github.HumanMergeObservation      `json:"human_merge,omitempty"`
	Reviews       *github.ReviewGateReport           `json:"ai_reviews,omitempty"`
	Bundle        *candidate.ReviewedMergeProof      `json:"reviewed_bundle,omitempty"`
}

type selfDevelopmentReaders struct {
	protection func(context.Context, contracts.PublicGitHubRepository, string, string, contracts.ReviewProfiles,
		github.MergeOwnerReadback) (github.MergeProtectionObservation, error)
	human  func(context.Context, github.HumanMergeTarget, bool) (github.HumanMergeObservation, error)
	ai     func(context.Context, contracts.MergedReviewTarget) (github.ReviewGateReport, error)
	bundle func(context.Context, candidate.ReviewedMerge) (candidate.ReviewedMergeProof, error)
}

func releaseSelfDevelopment(ctx context.Context, args []string, help io.Writer) (selfDevelopmentEvidence, error) {
	var out selfDevelopmentEvidence
	var target github.HumanMergeTarget
	var owner github.MergeOwnerReadback
	var bundle candidate.ReviewedMerge
	flags := flag.NewFlagSet("release self-development-evidence", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Exact expected settings revision")
	scope := releaseScopeFlags(flags)
	reads := reviewReadFlags(flags)
	flags.Uint64Var(&target.PullNumber, "pull", 0, "Exact pull request number")
	flags.Uint64Var(&target.PullID, "pull-id", 0, "Exact numeric pull request ID")
	flags.StringVar(&owner.Reviewer, "reviewer", "", "Independently selected human reviewer GitHub login")
	flags.StringVar(&owner.Contributor, "contributor", "", "GitHub login of the actual PR author")
	flags.StringVar(&bundle.Repository, "checkout", "", "Absolute path to the trusted checkout containing the merge object")
	flags.StringVar(&bundle.Bundle, "bundle", "", "Absolute path to the reviewed candidate bundle")
	flags.StringVar(&bundle.BundleSHA256, "bundle-sha256", "", "Independently reviewed bundle SHA-256")
	flags.StringVar(&bundle.Base, "base", "", "Exact base commit for the reviewed candidate")
	flags.StringVar(&bundle.Candidate, "candidate", "", "Exact reviewed PR head and bundle commit")
	flags.StringVar(&bundle.Merge, "merge", "", "Exact observed merge commit")
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		target.PullNumber == 0 || target.PullID == 0 || owner.Contributor == "" ||
		!filepath.IsAbs(bundle.Repository) || !filepath.IsAbs(bundle.Bundle) || !contracts.IsDigest(bundle.BundleSHA256) ||
		bundle.Base == "" || bundle.Candidate == "" || bundle.Merge == "" {
		return out, contracts.Reject(contracts.CodeInvalid, "supply exact settings, PR, reviewer, contributor, merge and reviewed bundle identities")
	}
	saved, err := providerconfig.Load(*settings)
	if err != nil {
		return out, err
	}
	if saved.Revision != *revision {
		return out, providerconfig.ErrConflict
	}
	policy, err := saved.ReleasePolicy(*scope)
	if err != nil {
		return out, err
	}
	if policy.GitHub == nil || policy.Reviews == nil {
		return out, providerconfig.ErrDenied
	}
	if policy.Strategy != "squash" && policy.Strategy != "merge" {
		return out, contracts.Reject(contracts.CodeInvalid, "the installed self-development evidence check requires a merge commit or a squash")
	}
	owner, err = policy.MergeOwner(owner)
	if err != nil {
		return out, err
	}
	if owner.Reviewer == "" {
		return out, contracts.Reject(contracts.CodeInvalid, "supply --reviewer or save an independent reviewer for this repository")
	}
	ctx, cleanup, err := reads.open(ctx, *policy.GitHub)
	if err != nil {
		return out, err
	}
	defer cleanup()
	owner.VerifyBypass = true
	bundle.Strategy = policy.Strategy
	target.Scope, target.Settings, target.Repository, target.Branch = *scope, *revision, *policy.GitHub, policy.Branch
	target.Head, target.Merge = bundle.Candidate, bundle.Merge
	report, err := observeSelfDevelopment(ctx, target, owner, bundle, *policy.Reviews, selfDevelopmentReaders{
		protection: github.ObserveMergeProtection, human: github.ObserveHumanMerge,
		ai: func(ctx context.Context, t contracts.MergedReviewTarget) (github.ReviewGateReport, error) {
			digest, err := providerconfig.RetainedReviewDigest(*settings, saved, t, bundle.Base, time.Now())
			if err != nil {
				return github.ReviewGateReport{}, err
			}
			if digest == "" {
				return github.ObserveMergedReviewGates(ctx, t)
			}
			return github.ObserveSignedMergeReviews(ctx, t, bundle.Base, digest)
		}, bundle: candidate.VerifyReviewedMerge,
	})
	if err != nil {
		return out, err
	}
	current, err := providerconfig.Load(*settings)
	if err != nil {
		return out, err
	}
	if current.Revision != *revision {
		return out, providerconfig.ErrConflict
	}
	return report, nil
}

func observeSelfDevelopment(ctx context.Context, target github.HumanMergeTarget, owner github.MergeOwnerReadback,
	bundle candidate.ReviewedMerge, pins contracts.ReviewProfiles, readers selfDevelopmentReaders,
) (out selfDevelopmentEvidence, err error) {
	out = selfDevelopmentEvidence{SchemaVersion: contracts.Version, State: "hold"}
	readProtection := func() (github.MergeProtectionObservation, error) {
		return readers.protection(ctx, target.Repository, target.Branch, bundle.Strategy, pins, owner)
	}
	protection, err := readProtection()
	if err != nil {
		return out, err
	}
	out.Protection = &protection
	if !matchesSelfDevelopmentProtection(protection, target, owner, pins.Solo) {
		out.Reason = "protected_merge_tip_or_review_policy_unconfirmed"
		return out, nil
	}
	target.ReviewerID = protection.Reviewer.ReviewerID
	human, err := readers.human(ctx, target, true)
	if err != nil {
		return out, err
	}
	out.HumanMerge = &human
	if !observedIndependentApproval(human, target) || human.AuthorID != protection.Reviewer.ContributorID {
		out.Reason = "independent_human_approval_unconfirmed"
		return out, nil
	}
	reviewTarget := contracts.MergedReviewTarget{Scope: target.Scope, Repository: target.Repository, Branch: target.Branch,
		PullID: target.PullID, PullNumber: target.PullNumber, HeadSHA: target.Head, Revision: target.Merge,
		MergedAt: *human.MergedAt, Profiles: pins}
	reviews, err := readers.ai(ctx, reviewTarget)
	if err != nil {
		return out, err
	}
	out.Reviews = &reviews
	if !selectedReviewsMatch(reviews, reviewTarget) {
		out.Reason = "exact_premerge_ai_reviews_unconfirmed"
		return out, nil
	}
	proof, err := readers.bundle(ctx, bundle)
	if err != nil {
		return out, err
	}
	if proof.SchemaVersion != contracts.Version || proof.Base != bundle.Base || proof.Candidate != target.Head ||
		proof.Merge != target.Merge || proof.Strategy != bundle.Strategy || proof.BundleSHA256 != bundle.BundleSHA256 || proof.Tree == "" {
		out.Reason = "reviewed_bundle_identity_changed"
		return out, nil
	}
	out.Bundle = &proof
	current, err := readProtection()
	if err != nil {
		return out, err
	}
	if !matchesSelfDevelopmentProtection(current, target, owner, pins.Solo) || *current.Reviewer != *protection.Reviewer ||
		!slices.Equal(current.RulesetIDs, protection.RulesetIDs) || current.RequiredApprovals != protection.RequiredApprovals {
		out.Reason = "merge_policy_changed_during_readback"
		return out, nil
	}
	out.Protection, out.State = &current, "merge_evidence_observed"
	return out, nil
}

func matchesSelfDevelopmentProtection(state github.MergeProtectionObservation, target github.HumanMergeTarget, owner github.MergeOwnerReadback, solo bool) bool {
	return state.State == "rules_observed" && state.Repository == target.Repository && state.Branch == target.Branch &&
		state.Revision == target.Merge && state.BypassVerification == "no_bypass_actors_observed" && len(state.RulesetIDs) > 0 &&
		((!solo && state.RequiredApprovals >= 1) || (solo && state.PinnedPolicy && state.RequiredApprovals == 0)) && state.PinnedCodeReview && state.PinnedSecurity && state.Reviewer != nil &&
		state.Reviewer.State == "eligible_account_observed" && state.Reviewer.ReviewerID != 0 &&
		state.Reviewer.ContributorID != 0 && state.Reviewer.ReviewerID != state.Reviewer.ContributorID &&
		(owner.ReviewerID == 0 || state.Reviewer.ReviewerID == owner.ReviewerID) &&
		strings.EqualFold(state.Reviewer.Reviewer, owner.Reviewer) && strings.EqualFold(state.Reviewer.Contributor, owner.Contributor)
}
