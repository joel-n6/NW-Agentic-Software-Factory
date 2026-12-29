package github

import (
	"context"
	"io/fs"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ConfirmOpenReviewPull checks public readback immediately before or after
// evaluating local reviews. It grants no merge authority.
func ConfirmOpenReviewPull(ctx context.Context, repo contracts.PublicGitHubRepository, branch, strategy string, expected contracts.ReviewPullIdentity) error {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return confirmOpenReviewPull(ctx, &probe{client: client, origin: apiOrigin}, repo, branch, strategy, expected)
}

func confirmOpenReviewPull(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch, strategy string, expected contracts.ReviewPullIdentity) error {
	if repo.Validate() != nil || expected.Validate() != nil || !validRef(branch) ||
		(strategy != "squash" && strategy != "merge" && strategy != "rebase") {
		return contracts.Reject(contracts.CodeInvalid, "review gate requires an exact public repository, integration policy and PR identity")
	}
	if err := confirmReviewBase(ctx, p, repo, branch, strategy, expected); err != nil {
		return err
	}
	root := "/repos/" + repo.Owner + "/" + repo.Name
	var pr pull
	if _, why := p.get(ctx, root+"/pulls/"+strconv.FormatUint(expected.PullNumber, 10), &pr); why != "" {
		return contracts.Reject(contracts.CodeUnknown, "pull request could not be verified: "+why)
	}
	if !matchesOpenReviewPull(pr, repo, branch, expected) {
		return contracts.Reject(contracts.CodeConflict, "pull request is no longer open, ready and on the exact reviewed revisions")
	}
	var head struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	if _, why := p.get(ctx, root+"/git/ref/heads/"+pr.Head.Ref, &head); why != "" {
		return contracts.Reject(contracts.CodeUnknown, "reviewed head ref could not be verified: "+why)
	}
	if head.Ref != "refs/heads/"+pr.Head.Ref || head.Object.Type != "commit" || head.Object.SHA != expected.Head {
		return contracts.Reject(contracts.CodeConflict, "the reviewed head no longer matches the pull request branch")
	}
	return nil
}

func matchesOpenReviewPull(pr pull, repo contracts.PublicGitHubRepository, branch string, expected contracts.ReviewPullIdentity) bool {
	return pr.ID == expected.PullID && pr.Number == expected.PullNumber && pr.State == "open" &&
		pr.Merged != nil && !*pr.Merged && pr.Draft != nil && !*pr.Draft &&
		pr.Base.Repo.ID == repo.ID && pr.Base.Ref == branch && pr.Base.SHA == expected.Base &&
		pr.Head.Repo.ID == repo.ID && pr.Head.SHA == expected.Head && validRef(pr.Head.Ref) && pr.Head.Ref != branch
}

// ConfirmOpenReviewApproval checks a pinned human review on the exact open PR.
// The caller verifies protected-branch policy and the live refs independently.
func ConfirmOpenReviewApproval(ctx context.Context, repo contracts.PublicGitHubRepository, branch string,
	expected contracts.ReviewPullIdentity, reviewer contracts.GitHubReviewer,
) (Review, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return confirmOpenReviewApproval(ctx, &probe{client: client, origin: apiOrigin}, repo, branch, expected, reviewer, time.Now)
}

func confirmOpenReviewApproval(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch string,
	expected contracts.ReviewPullIdentity, reviewer contracts.GitHubReviewer, now func() time.Time,
) (Review, error) {
	if repo.Validate() != nil || !validRef(branch) || expected.Validate() != nil || reviewer.Validate() != nil {
		return Review{}, contracts.Reject(contracts.CodeInvalid, "independent review requires the exact PR and reviewer identity")
	}
	path := "/repos/" + repo.Owner + "/" + repo.Name + "/pulls/" + strconv.FormatUint(expected.PullNumber, 10)
	read := func() (appAccount, error) {
		var info humanMergePull
		if _, why := p.get(ctx, path, &info); why != "" {
			return appAccount{}, contracts.Reject(contracts.CodeUnknown, "pull request author could not be verified: "+why)
		}
		if !matchesOpenReviewPull(info.pull, repo, branch, expected) || info.Author.ID == 0 ||
			(info.Author.Type != "User" && info.Author.Type != "Bot") {
			return appAccount{}, contracts.Reject(contracts.CodeConflict, "open pull request or author differs from its reviewed identity")
		}
		if info.Author.ID == reviewer.ID {
			return appAccount{}, contracts.Reject(contracts.CodeConflict, "the saved independent reviewer is the pull request author")
		}
		return info.Author, nil
	}
	first, err := read()
	if err != nil {
		return Review{}, err
	}
	inventory, _, why := stableReviewInventory(ctx, p, path, now)
	if why != "" {
		return Review{}, contracts.Reject(contracts.CodeUnknown, "independent review inventory could not be verified: "+why)
	}
	latest, err := read()
	if err != nil {
		return Review{}, err
	}
	if latest != first {
		return Review{}, contracts.Reject(contracts.CodeConflict, "pull request author changed during independent review readback")
	}
	approval, why := exactApproval(inventory, reviewer.ID, expected.Head, nil)
	if why != "" {
		return Review{}, contracts.Reject(contracts.CodeConflict, "the saved independent reviewer must approve the exact open pull request head: "+why)
	}
	return *approval, nil
}

// SoloMaintainerPull resolves the route from the exact GitHub PR. No
// client-provided classification can opt a bot into the maintainer path.
func SoloMaintainerPull(ctx context.Context, repo contracts.PublicGitHubRepository, branch string, expected contracts.ReviewPullIdentity, owner contracts.GitHubReviewer, holdPaths []string) (bool, error) {
	if repo.Validate() != nil || expected.Validate() != nil || owner.Validate() != nil || !validRef(branch) {
		return false, contracts.Reject(contracts.CodeInvalid, "invalid Solo review target")
	}
	client := anonymousClient()
	defer client.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	p := &probe{client: client, origin: apiOrigin}
	return soloRoute(ctx, p, repo, branch, expected, owner, holdPaths)
}

func soloRoute(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch string, expected contracts.ReviewPullIdentity, owner contracts.GitHubReviewer, holdPaths []string) (bool, error) {
	type target struct {
		humanMergePull
		Count int `json:"changed_files"`
	}
	var info target
	path := "/repos/" + repo.Owner + "/" + repo.Name + "/pulls/" + strconv.FormatUint(expected.PullNumber, 10)
	if _, why := p.get(ctx, path, &info); why != "" || !matchesOpenReviewPull(info.pull, repo, branch, expected) {
		return false, contracts.Reject(contracts.CodeConflict, "Solo requires an exact ready pull request")
	}
	self, err := soloAuthor(info.Author, owner)
	if err != nil || !self || len(holdPaths) == 0 {
		return self, err
	}
	// The files endpoint follows a mutable PR. Bracket the single-page read
	// with the reviewed base, head, account and GitHub's own changed-file count.
	var files []delegatedFile
	h, why := p.get(ctx, path+"/files?per_page=100", &files)
	if why != "" || len(h.Values("Link")) != 0 || info.Count < 1 || info.Count > 100 || len(files) != info.Count {
		return false, contracts.Reject(contracts.CodeConflict, "Solo could not verify the complete changed file list")
	}
	seen := map[string]bool{}
	for _, f := range files {
		switch f.Status {
		case "added", "modified", "removed":
			if f.Previous != "" {
				return false, contracts.Reject(contracts.CodeConflict, "unexpected previous path")
			}
		case "renamed":
			if f.Previous == "" {
				return false, contracts.Reject(contracts.CodeConflict, "missing previous path")
			}
		default:
			return false, contracts.Reject(contracts.CodeConflict, "unsupported file change for Solo")
		}
		if !fs.ValidPath(f.Name) || f.Name == "." || seen[f.Name] || f.Previous != "" && (!fs.ValidPath(f.Previous) || f.Previous == ".") {
			return false, contracts.Reject(contracts.CodeConflict, "unconfirmed Solo change path")
		}
		seen[f.Name] = true
		for _, risk := range holdPaths {
			for _, name := range []string{f.Name, f.Previous} {
				if name == risk || strings.HasPrefix(name, risk+"/") {
					return false, contracts.Reject(contracts.CodeConflict, "repository policy requires an independent human for this maintainer-authored change")
				}
			}
		}
	}
	var current target
	if _, why := p.get(ctx, path, &current); why != "" || !matchesOpenReviewPull(current.pull, repo, branch, expected) || current.Count != info.Count || current.Author != info.Author {
		return false, contracts.Reject(contracts.CodeConflict, "Solo pull changed during path review")
	}
	return true, nil
}

func soloAuthor(author appAccount, owner contracts.GitHubReviewer) (bool, error) {
	sameID := author.ID == owner.ID
	if author.ID == 0 || author.Login == "" || sameID != strings.EqualFold(author.Login, owner.Login) || (author.Type != "User" && author.Type != "Bot") || sameID && author.Type != "User" {
		return false, contracts.Reject(contracts.CodeConflict, "unconfirmed Solo author identity")
	}
	return sameID, nil
}

func confirmReviewBase(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch, strategy string, expected contracts.ReviewPullIdentity) error {
	fullName := repo.Owner + "/" + repo.Name
	root := "/repos/" + fullName
	var identity appRepository
	if _, why := p.get(ctx, root, &identity); why != "" {
		return contracts.Reject(contracts.CodeUnknown, "repository identity could not be verified: "+why)
	}
	if identity.ID != repo.ID || !strings.EqualFold(identity.FullName, fullName) || identity.Visibility != "public" ||
		!appFalse(identity.Private) || !appFalse(identity.Archived) || !appFalse(identity.Disabled) {
		return contracts.Reject(contracts.CodeConflict, "review gate requires the exact active public repository")
	}
	var base struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, why := p.get(ctx, root+"/branches/"+url.PathEscape(branch), &base); why != "" {
		return contracts.Reject(contracts.CodeUnknown, "integration branch could not be verified: "+why)
	}
	if base.Name != branch || base.Protected == nil || !*base.Protected || base.Commit.SHA != expected.Base {
		return contracts.Reject(contracts.CodeConflict, "the exact reviewed base is no longer the protected integration branch tip")
	}
	if why := releasePullRule(ctx, p, root, branch, strategy); why != "" {
		return contracts.Reject(contracts.CodeConflict, "integration rule could not be verified: "+why)
	}
	return nil
}
