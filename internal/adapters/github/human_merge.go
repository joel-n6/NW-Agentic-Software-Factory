package github

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type HumanMergeTarget struct {
	Scope      contracts.Scope                  `json:"scope"`
	Settings   string                           `json:"settings_revision"`
	Repository contracts.PublicGitHubRepository `json:"repository"`
	Branch     string                           `json:"branch"`
	PullID     uint64                           `json:"pull_id,string"`
	PullNumber uint64                           `json:"pull_number,string"`
	Head       string                           `json:"candidate_revision"`
	Merge      string                           `json:"merge_revision"`
	ReviewerID uint64                           `json:"reviewer_id,string"`
}

type HumanMergeObservation struct {
	SchemaVersion int              `json:"schema_version"`
	Target        HumanMergeTarget `json:"target"`
	State         string           `json:"state"`
	Reason        string           `json:"reason,omitempty"`
	AuthorID      uint64           `json:"author_id,string,omitempty"`
	MergedByID    uint64           `json:"merged_by_id,string,omitempty"`
	MergeIdentity string           `json:"merge_identity_source,omitempty"`
	MergedAt      *time.Time       `json:"merged_at,omitempty"`
	Approval      *Review          `json:"approval,omitempty"`
	ObservedAt    time.Time        `json:"observed_at"`
}

type humanMergePull struct {
	releasePull
	Author   appAccount `json:"user"`
	MergedBy appAccount `json:"merged_by"`
}

// ObserveHumanMerge records GitHub's attribution for an independently pinned
// reviewer. Branch enforcement, eligibility and the candidate bundle are
// verified separately from this historical review evidence.
func ObserveHumanMerge(ctx context.Context, target HumanMergeTarget, verifyIdentity bool) (HumanMergeObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	var legacy readMergeOwnerAPI
	if verifyIdentity {
		var err error
		legacy, err = mergeOwnerCLI(ctx, "2022-11-28", "")
		if err != nil {
			return HumanMergeObservation{}, err
		}
	}
	return observeHumanMerge(ctx, &probe{client: client, origin: apiOrigin}, target, legacy, time.Now)
}

func observeHumanMerge(ctx context.Context, p *probe, t HumanMergeTarget, legacy readMergeOwnerAPI, now func() time.Time) (out HumanMergeObservation, err error) {
	if t.Scope.Validate() != nil || !contracts.IsDigest(t.Settings) || t.Repository.Validate() != nil || !validRef(t.Branch) || !revision.MatchString(t.Head) || !revision.MatchString(t.Merge) ||
		t.PullID == 0 || t.PullNumber == 0 || t.ReviewerID == 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "merge approval readback needs the exact settings scope, repository, PR, revisions and reviewer ID")
	}
	out = HumanMergeObservation{SchemaVersion: contracts.Version, Target: t, State: "hold"}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) (HumanMergeObservation, error) {
		out.Reason = reason
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullName := t.Repository.Owner + "/" + t.Repository.Name
	root := "/repos/" + fullName
	path := root + "/pulls/" + strconv.FormatUint(t.PullNumber, 10)
	var repo appRepository
	if _, why := p.get(ctx, root, &repo); why != "" {
		return hold(why)
	}
	if repo.ID != t.Repository.ID || !strings.EqualFold(repo.FullName, fullName) || repo.Visibility != "public" ||
		!appFalse(repo.Private) || !appFalse(repo.Archived) || !appFalse(repo.Disabled) {
		return hold("repository_identity_unconfirmed")
	}
	match := func(pr humanMergePull) bool {
		return pr.ID == t.PullID && pr.Number == t.PullNumber && pr.Base.Repo.ID == t.Repository.ID &&
			strings.EqualFold(pr.Base.Repo.FullName, fullName) && pr.Base.Ref == t.Branch &&
			pr.Head.Repo.ID == t.Repository.ID && pr.Head.SHA == t.Head &&
			pr.State == "closed" && pr.Merged != nil && *pr.Merged && pr.MergedAt != nil &&
			!pr.MergedAt.IsZero() && !pr.MergedAt.After(now())
	}
	read := func() (humanMergePull, string, string) {
		var pr humanMergePull
		if _, why := p.get(ctx, path, &pr); why != "" {
			return pr, "", why
		}
		if !match(pr) {
			return pr, "", "exact_merge_unconfirmed"
		}
		if pr.Author.ID == 0 || (pr.Author.Type != "User" && pr.Author.Type != "Bot") ||
			pr.MergedBy.ID == 0 || pr.MergedBy.Type != "User" {
			return pr, "", "merge_attribution_unconfirmed"
		}
		if pr.Author.ID == t.ReviewerID {
			return pr, "", "reviewer_is_pull_author"
		}
		if pr.MergeCommit == "" {
			var older humanMergePull
			if legacy == nil || !legacy(ctx, path, &older) || !match(older) ||
				!older.MergedAt.Equal(*pr.MergedAt) || older.Author != pr.Author || older.MergedBy != pr.MergedBy ||
				older.MergeCommit != t.Merge {
				return pr, "", "exact_merge_identity_unavailable"
			}
			return pr, "authenticated_legacy_pull", ""
		}
		if pr.MergeCommit != t.Merge {
			return pr, "", "exact_merge_unconfirmed"
		}
		return pr, "public_pull", ""
	}
	first, from, why := read()
	if why != "" {
		return hold(why)
	}
	inventory, _, why := stableReviewInventory(ctx, p, path, now)
	if why != "" {
		return hold(why)
	}
	latest, latestFrom, why := read()
	if why != "" || from != latestFrom || first.Author.ID != latest.Author.ID || first.MergedBy.ID != latest.MergedBy.ID ||
		!first.MergedAt.Equal(*latest.MergedAt) {
		return hold("merge_changed_during_readback")
	}
	out.MergeIdentity = from
	out.AuthorID, out.MergedByID, out.MergedAt = latest.Author.ID, latest.MergedBy.ID, latest.MergedAt
	approval, why := exactApproval(inventory, t.ReviewerID, t.Head, latest.MergedAt)
	if why != "" {
		return hold(why)
	}
	out.State, out.Approval = "approval_observed", approval
	return out, nil
}

func exactApproval(inventory []Review, reviewer uint64, head string, mergedAt *time.Time) (*Review, string) {
	var latest *Review
	var tied bool
	for _, review := range inventory {
		if review.ReviewerID != reviewer || review.State == "COMMENTED" || mergedAt != nil && review.SubmittedAt.After(*mergedAt) {
			continue
		}
		if mergedAt != nil && review.SubmittedAt.Equal(*mergedAt) {
			return nil, "premerge_review_order_unconfirmed"
		}
		tied = latest != nil && latest.SubmittedAt.Equal(review.SubmittedAt)
		latest = &review
	}
	if tied {
		return nil, "premerge_review_order_unconfirmed"
	}
	if latest == nil || latest.State != "APPROVED" || latest.CommitSHA != head {
		return nil, "independent_exact_approval_missing"
	}
	return latest, ""
}
