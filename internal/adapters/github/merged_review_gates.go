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
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeMergedReviewGates(ctx, &probe{client: client, origin: apiOrigin}, target, time.Now)
}

func observeMergedReviewGates(ctx context.Context, p *probe, t contracts.MergedReviewTarget, now func() time.Time) (out ReviewGateReport, err error) {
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
		return ""
	}
	if why := readPull(&exact); why != "" {
		return hold(why)
	}
	if t.Profiles.Solo {
		out.enableSolo()
	}
	out.readChecks(func(pin ReviewCheck) ReviewGateResult {
		target := Target{Owner: t.Repository.Owner, Repository: t.Repository.Name, HeadSHA: t.HeadSHA}
		return checkReviewGate(ctx, p, root, target, pin, func(run checkRun) (*Check, string, string) {
			return evaluateMergedReviewCheck(t, exact.Head.Ref, run, now())
		})
	})
	var repeated releasePull
	if why := readPull(&repeated); why != "" {
		return hold(why)
	}
	if repeated.Head.Ref != exact.Head.Ref {
		return hold("retained_pull_identity_changed")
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

func evaluateMergedReviewCheck(t contracts.MergedReviewTarget, headRef string, run checkRun, now time.Time) (*Check, string, string) {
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
	if associated != 1 {
		return nil, "unconfirmed", "review_pull_attribution_unconfirmed"
	}
	if run.CompletedAt != nil && run.CompletedAt.After(t.MergedAt) {
		return nil, "unconfirmed", "review_completed_after_merge"
	}
	return evaluateCheckRun(run, t.MergedAt, now)
}
