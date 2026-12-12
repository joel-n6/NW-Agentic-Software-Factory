package github

import (
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type MergeOwnerReadback struct {
	VerifyBypass bool
	Reviewer     string
	ReviewerID   uint64
	Contributor  string
}

type MergeReviewerObservation struct {
	State         string `json:"state"`
	Reviewer      string `json:"reviewer"`
	Contributor   string `json:"contributor"`
	ReviewerID    uint64 `json:"reviewer_id,string,omitempty"`
	ContributorID uint64 `json:"contributor_id,string,omitempty"`
	Permission    string `json:"permission,omitempty"`
}

func validMergeReviewerPair(owner MergeOwnerReadback) bool {
	if owner.Reviewer == "" && owner.Contributor == "" {
		return owner.ReviewerID == 0
	}
	return contracts.ValidGitHubUserLogin(owner.Reviewer) &&
		contracts.ValidGitHubUserLogin(strings.TrimSuffix(owner.Contributor, "[bot]")) &&
		!strings.EqualFold(owner.Reviewer, owner.Contributor)
}

type collaboratorPermission struct {
	Level string     `json:"permission"`
	User  appAccount `json:"user"`
}

// Account type and permissions establish eligibility on GitHub. The operator
// still verifies that a person controls the account and reviews the exact PR.
func observeMergeReviewer(ctx context.Context, read readMergeOwnerAPI, root string, owner MergeOwnerReadback) *MergeReviewerObservation {
	out := &MergeReviewerObservation{State: "reviewer_account_unconfirmed", Reviewer: owner.Reviewer, Contributor: owner.Contributor}
	path := root + "/collaborators/" + url.PathEscape(owner.Reviewer) + "/permission"
	contributorPath := "/users/" + url.PathEscape(owner.Contributor)
	var first, latest collaboratorPermission
	var contributor, finalContributor appAccount
	if !read(ctx, path, &first) || !read(ctx, contributorPath, &contributor) ||
		!read(ctx, path, &latest) || !read(ctx, contributorPath, &finalContributor) {
		return out
	}
	if first != latest || contributor != finalContributor {
		out.State = "reviewer_account_changed_during_readback"
		return out
	}
	if first.User.ID == 0 || contributor.ID == 0 || !strings.EqualFold(first.User.Login, owner.Reviewer) ||
		!strings.EqualFold(contributor.Login, owner.Contributor) || (contributor.Type != "User" && contributor.Type != "Bot") {
		return out
	}
	out.ReviewerID, out.ContributorID = first.User.ID, contributor.ID
	if owner.ReviewerID != 0 && out.ReviewerID != owner.ReviewerID {
		out.State = "reviewer_account_differs_from_settings"
		return out
	}
	if out.ReviewerID == out.ContributorID {
		out.State = "reviewer_is_contributor"
		return out
	}
	if first.User.Type != "User" || !slices.Contains([]string{"write", "maintain", "admin"}, first.Level) {
		out.State = "reviewer_permission_ineligible"
		return out
	}
	out.State, out.Permission = "eligible_account_observed", first.Level
	return out
}
