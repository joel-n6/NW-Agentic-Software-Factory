package main

import (
	"context"
	"flag"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/jsoninput"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func releaseCandidateSelection(ctx context.Context, operation string, args []string, help io.Writer) (any, error) {
	flags := flag.NewFlagSet("release "+operation, flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only settings directory")
	revision := flags.String("revision", "", "Expected settings revision")
	scope := releaseScopeFlags(flags)
	var signatureFile string
	if operation == "select-candidate" {
		flags.StringVar(&signatureFile, "signature", "", "JSON string containing the Base64 Ed25519 signature over the plan message")
	}
	if err := flags.Parse(args); err != nil {
		return nil, err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil || !contracts.IsDigest(*revision) ||
		(operation == "select-candidate" && signatureFile == "") {
		return nil, contracts.Reject(contracts.CodeInvalid, "supply the settings directory, exact repository scope, revision and applicable signature")
	}
	var signature string
	if signatureFile != "" {
		if err := jsoninput.Load(signatureFile, &signature); err != nil {
			return nil, err
		}
		if signature == "" {
			return nil, contracts.Reject(contracts.CodeInvalid, "supply the candidate selector signature")
		}
	}
	return selectCandidate(ctx, *settings, *revision, *scope, signature, time.Now, liveCandidateSelectionReaders())
}

type candidateSelectionReaders struct {
	reviews func(context.Context, contracts.MergedReviewTarget) (github.ReviewGateReport, error)
	source  func(context.Context, contracts.PublicGitHubRepository, string, string) (github.ReleaseSource, error)
	human   func(context.Context, github.HumanMergeTarget, bool) (github.HumanMergeObservation, error)
}

func liveCandidateSelectionReaders() candidateSelectionReaders {
	return candidateSelectionReaders{reviews: github.ObserveMergedReviewGates, source: github.ObserveReleaseSource,
		human: github.ObserveHumanMerge}
}

func selectCandidate(ctx context.Context, settings, revision string, scope contracts.Scope, signature string,
	now func() time.Time, readers candidateSelectionReaders) (any, error) {
	plan, err := assessCandidateSelection(ctx, settings, revision, scope, now, readers)
	if err != nil {
		return nil, err
	}
	if signature == "" {
		return plan, nil
	}
	record := providerconfig.SignedCandidateSelection{Selection: plan.Selection, Signature: signature}
	if err := providerconfig.RecordCandidateSelection(ctx, settings, record, now); err != nil {
		return nil, err
	}
	return record, nil
}

func assessCandidateSelection(ctx context.Context, settings, revision string, scope contracts.Scope, now func() time.Time,
	readers candidateSelectionReaders,
) (out providerconfig.CandidateSelectionPlan, err error) {
	proposal, target, policy, err := providerconfig.CandidateSelectionTarget(settings, scope, revision, now())
	if err != nil {
		return out, err
	}
	report, err := readers.reviews(ctx, target)
	if err != nil {
		return out, err
	}
	if !selectedReviewsMatch(report, target) {
		return out, contracts.Reject(contracts.CodeConflict, "two successful pre-merge reviews are required for the retained pull request")
	}
	if reviewer := policy.IndependentReviewer; reviewer != nil {
		pin := github.HumanMergeTarget{Scope: scope, Settings: revision, Repository: target.Repository,
			Branch: target.Branch, PullID: target.PullID, PullNumber: target.PullNumber,
			Head: target.HeadSHA, Merge: target.Revision, ReviewerID: reviewer.ID}
		human, err := readers.human(ctx, pin, false)
		if err == nil && human.Reason == "exact_merge_identity_unavailable" {
			human, err = readers.human(ctx, pin, true)
		}
		if err != nil {
			return out, err
		}
		if !observedIndependentApproval(human, pin) || !human.MergedAt.Equal(target.MergedAt) {
			return out, contracts.Reject(contracts.CodeConflict, "the saved independent reviewer must approve the exact pull request head before merge")
		}
	}
	tip, err := readers.source(ctx, target.Repository, target.Branch, policy.Strategy)
	if err != nil {
		return out, err
	}
	if tip.State != "source_observed" || tip.Repository != target.Repository || tip.Branch != target.Branch ||
		tip.Revision != target.Revision || tip.PullID != target.PullID || tip.PullNumber != target.PullNumber ||
		tip.PullHead != target.HeadSHA || tip.MergedAt == nil || !tip.MergedAt.Equal(target.MergedAt) {
		return out, contracts.Reject(contracts.CodeConflict, "the retained candidate is no longer the current protected source")
	}
	current, _, _, err := providerconfig.CandidateSelectionTarget(settings, scope, revision, now())
	if err != nil || current != proposal {
		return out, providerconfig.ErrConflict
	}
	return providerconfig.PlanCandidateSelection(proposal, policy.CandidateSelector.Principal, report.Code.Check.ID, report.Security.Check.ID)
}

func selectedReviewsMatch(report github.ReviewGateReport, target contracts.MergedReviewTarget) bool {
	if target.Profiles.Solo {
		pin := contracts.ReviewCheck{AppID: target.Profiles.Code.AppID, Name: contracts.SoloCheckName}
		if report.SoloPolicy == nil || !selectedCheck(*report.SoloPolicy, pin, target) {
			return false
		}
	}
	return report.State == "reviews_passed" && report.Scope == target.Scope && report.RepositoryID == target.Repository.ID &&
		report.PullID == target.PullID && report.PullNumber == target.PullNumber && report.HeadSHA == target.HeadSHA &&
		report.IntegrationSHA == target.Revision && selectedCheck(report.Code, target.Profiles.Code, target) &&
		selectedCheck(report.Security, target.Profiles.Security, target)
}

func selectedCheck(result github.ReviewGateResult, expected contracts.ReviewCheck, target contracts.MergedReviewTarget) bool {
	check := result.Check
	return result.State == "check_succeeded" && result.Expected == expected && check != nil && check.ID != 0 &&
		check.AppID == expected.AppID && check.Name == expected.Name && check.HeadSHA == target.HeadSHA &&
		check.Status == "completed" && check.Conclusion == "success" && check.CompletedAt != nil &&
		!check.CompletedAt.IsZero() && !check.CompletedAt.After(target.MergedAt)
}
