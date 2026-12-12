package main

import (
	"context"
	"flag"
	"io"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseHumanMerge(ctx context.Context, args []string, help io.Writer) (github.HumanMergeObservation, error) {
	var out github.HumanMergeObservation
	var target github.HumanMergeTarget
	flags := flag.NewFlagSet("release human-merge-status", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	scope := releaseScopeFlags(flags)
	verifyIdentity := flags.Bool("verify-merge-identity", false, "Use the signed-in GitHub CLI for the exact merge SHA when the public response omits it")
	flags.Uint64Var(&target.PullNumber, "pull", 0, "Exact pull request number")
	flags.Uint64Var(&target.PullID, "pull-id", 0, "Exact numeric pull request ID")
	flags.Uint64Var(&target.ReviewerID, "reviewer-id", 0, "Numeric ID from the independently verified reviewer account")
	flags.StringVar(&target.Head, "candidate", "", "Exact candidate commit at the PR head")
	flags.StringVar(&target.Merge, "merge", "", "Exact merge commit")
	if err := flags.Parse(args); err != nil {
		return out, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply the saved settings revision and exact repository scope")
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
	if policy.GitHub == nil {
		return out, providerconfig.ErrDenied
	}
	if reviewer := policy.IndependentReviewer; reviewer != nil {
		if target.ReviewerID != 0 && target.ReviewerID != reviewer.ID {
			return out, contracts.Reject(contracts.CodeConflict, "reviewer ID differs from the saved repository policy")
		}
		target.ReviewerID = reviewer.ID
	}
	target.Scope, target.Settings = *scope, *revision
	target.Repository, target.Branch = *policy.GitHub, policy.Branch
	report, err := github.ObserveHumanMerge(ctx, target, *verifyIdentity)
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

func observedIndependentApproval(human github.HumanMergeObservation, target github.HumanMergeTarget) bool {
	return human.State == "approval_observed" && human.Target == target && human.AuthorID != 0 &&
		human.AuthorID != target.ReviewerID && human.MergedByID != 0 && human.Approval != nil &&
		human.Approval.ID != 0 && human.Approval.ReviewerID == target.ReviewerID &&
		human.Approval.CommitSHA == target.Head && human.Approval.State == "APPROVED" &&
		human.MergedAt != nil && !human.MergedAt.IsZero() && !human.Approval.SubmittedAt.IsZero() &&
		human.Approval.SubmittedAt.Before(*human.MergedAt)
}
