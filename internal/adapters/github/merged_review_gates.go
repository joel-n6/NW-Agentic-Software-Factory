package github

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ObserveMergedReviewGates reads evidence for the original PR head of a
// retained proposal, using the merge time as the review completion deadline.
func ObserveMergedReviewGates(ctx context.Context, target contracts.MergedReviewTarget) (ReviewGateReport, error) {
	return ObserveSignedMergeReviews(ctx, target, "", "")
}

// ObserveSignedMergeReviews also accepts an independently verified owner
// statement digest for the exact Solo pull, base, head and settings revision.
func ObserveSignedMergeReviews(ctx context.Context, target contracts.MergedReviewTarget, base, digest string) (ReviewGateReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	var legacy readMergeOwnerAPI
	if digest != "" {
		var err error
		legacy, err = mergeOwnerCLI(ctx, "2022-11-28", "")
		if err != nil {
			return ReviewGateReport{}, err
		}
	}
	return observeMergedReviewGates(ctx, &probe{client: client, origin: apiOrigin}, target, time.Now, base, digest, legacy)
}

func observeMergedReviewGates(ctx context.Context, p *probe, t contracts.MergedReviewTarget, now func() time.Time, base, digest string, legacy readMergeOwnerAPI) (out ReviewGateReport, err error) {
	if t.Scope.Validate() != nil || t.Repository.Validate() != nil || !validRef(t.Branch) ||
		!revision.MatchString(t.Revision) || !revision.MatchString(t.HeadSHA) ||
		t.PullID == 0 || t.PullNumber == 0 || t.MergedAt.IsZero() || t.MergedAt.After(now()) || t.Profiles.Validate() != nil {
		return out, contracts.Reject(contracts.CodeInvalid, "release review readback requires exact merge provenance and both review profiles")
	}
	out = ReviewGateReport{SchemaVersion: contracts.Version, Scope: t.Scope, RepositoryID: t.Repository.ID,
		PullID: t.PullID, PullNumber: t.PullNumber, HeadSHA: t.HeadSHA, IntegrationSHA: t.Revision, State: "hold",
		Code: ReviewGateResult{Expected: t.Profiles.Code}, Security: ReviewGateResult{Expected: t.Profiles.Security}}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) (ReviewGateReport, error) {
		out.Reason = reason
		if out.SoloPolicy != nil {
			*out.SoloPolicy = ReviewGateResult{Expected: out.SoloPolicy.Expected, State: "unconfirmed", Reason: reason}
		}
		out.Code = ReviewGateResult{Expected: t.Profiles.Code, State: "unconfirmed", Reason: reason}
		out.Security = ReviewGateResult{Expected: t.Profiles.Security, State: "unconfirmed", Reason: reason}
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullName := t.Repository.Owner + "/" + t.Repository.Name
	root := "/repos/" + fullName
	prPath := root + "/pulls/" + strconv.FormatUint(t.PullNumber, 10)
	var repo repository
	if _, why := p.get(ctx, root, &repo); why != "" {
		return hold(why)
	}
	if repo.ID != t.Repository.ID || !strings.EqualFold(repo.FullName, fullName) {
		return hold("repository_identity_unconfirmed")
	}
	var exact releasePull
	readPull := func(observed *releasePull) string {
		if _, why := p.get(ctx, prPath, observed); why != "" {
			return why
		}
		if observed.ID != t.PullID || observed.Number != t.PullNumber || observed.Base.Ref != t.Branch ||
			observed.Base.Repo.ID != t.Repository.ID || !strings.EqualFold(observed.Base.Repo.FullName, fullName) ||
			observed.Head.SHA != t.HeadSHA || !validRef(observed.Head.Ref) || observed.State != "closed" ||
			observed.Merged == nil || !*observed.Merged || observed.MergedAt == nil || !observed.MergedAt.Equal(t.MergedAt) ||
			(observed.MergeCommit != "" && observed.MergeCommit != t.Revision) {
			return "retained_pull_identity_changed"
		}
		if observed.Head.Repo.ID != t.Repository.ID {
			return "fork_head"
		}
		// The current API can omit merge_commit_sha. Confirm the same
		// merged pull through the authenticated compatibility reader.
		if observed.MergeCommit == "" && legacy != nil {
			var older releasePull
			if !legacy(ctx, prPath, &older) || older.ID != observed.ID || older.Number != observed.Number ||
				older.Base != observed.Base || older.Head != observed.Head || older.State != "closed" ||
				older.Merged == nil || !*older.Merged || older.MergedAt == nil || !older.MergedAt.Equal(t.MergedAt) ||
				older.MergeCommit != t.Revision {
				return "exact_merge_identity_unavailable"
			}
			observed.MergeCommit = older.MergeCommit
		}
		return ""
	}
	if why := readPull(&exact); why != "" {
		return hold(why)
	}
	if t.Profiles.Solo {
		out.enableSolo()
	}
	// GitHub can clear pull_requests after a squash. Require both live
	// reads to confirm the exact merge and base in the signed path.
	signed := t.Profiles.Solo && contracts.IsDigest(digest) && revision.MatchString(base) &&
		exact.Base.SHA == base && exact.MergeCommit == t.Revision
	usedStatement, allBeforeMerge := false, true
	out.readChecks(func(pin ReviewCheck) ReviewGateResult {
		target := Target{Owner: t.Repository.Owner, Repository: t.Repository.Name, HeadSHA: t.HeadSHA}
		return checkReviewGate(ctx, p, root, target, pin, func(run checkRun) (*Check, string, string) {
			bound := signed && run.PullRequests != nil && len(run.PullRequests) == 0
			usedStatement = usedStatement || bound
			allBeforeMerge = allBeforeMerge && run.CompletedAt != nil && run.CompletedAt.Before(t.MergedAt)
			return evaluateMergedReviewCheck(t, exact.Head.Ref, run, now(), bound)
		})
	})
	var repeated releasePull
	if why := readPull(&repeated); why != "" {
		return hold(why)
	}
	if repeated.Head.Ref != exact.Head.Ref {
		return hold("retained_pull_identity_changed")
	}
	if usedStatement && !allBeforeMerge {
		return hold("review_completion_not_before_merge")
	}
	if usedStatement && (repeated.Base.SHA != base || repeated.MergeCommit != t.Revision ||
		out.Code.externalID != "nwaf-review-code-"+digest || !out.soloPassed()) {
		return hold("signed_merge_attribution_unconfirmed")
	}
	if !out.soloPassed() {
		out.Reason = "solo_policy_unconfirmed"
		return out, nil
	}
	if out.Code.State == "check_succeeded" && out.Security.State == "check_succeeded" {
		out.State = "reviews_passed"
	} else {
		out.Reason = "both_reviews_required"
	}
	return out, nil
}

func evaluateMergedReviewCheck(t contracts.MergedReviewTarget, headRef string, run checkRun, now time.Time, bound bool) (*Check, string, string) {
	if run.HeadSHA != t.HeadSHA {
		return nil, "unconfirmed", "check_head_not_exact"
	}
	associated := 0
	for _, pr := range run.PullRequests {
		if pr.ID != t.PullID && pr.Number != t.PullNumber {
			continue
		}
		if pr.ID != t.PullID || pr.Number != t.PullNumber || pr.Base.Repo.ID != t.Repository.ID ||
			pr.Base.Ref != t.Branch || pr.Head.Repo.ID != t.Repository.ID || pr.Head.Ref != headRef || pr.Head.SHA != t.HeadSHA {
			return nil, "unconfirmed", "review_pull_attribution_changed"
		}
		associated++
	}
	if associated != 1 && !(bound && run.PullRequests != nil && len(run.PullRequests) == 0) {
		return nil, "unconfirmed", "review_pull_attribution_unconfirmed"
	}
	if run.CompletedAt != nil && run.CompletedAt.After(t.MergedAt) {
		return nil, "unconfirmed", "review_completed_after_merge"
	}
	return evaluateCheckRun(run, t.MergedAt, now)
}
