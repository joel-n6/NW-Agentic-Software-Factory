package github

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReleaseSource identifies a merged PR at the observed protected default tip.
// Review and build evidence must be checked independently.
type ReleaseSource struct {
	Repository contracts.PublicGitHubRepository `json:"repository"`
	Branch     string                           `json:"branch"`
	State      string                           `json:"state"`
	Reason     string                           `json:"reason,omitempty"`
	Revision   string                           `json:"revision,omitempty"`
	PullID     uint64                           `json:"pull_id,string,omitempty"`
	PullNumber uint64                           `json:"pull_number,string,omitempty"`
	PullHead   string                           `json:"pull_head,omitempty"`
	MergedAt   *time.Time                       `json:"merged_at,omitempty"`
	ObservedAt time.Time                        `json:"observed_at"`
}

func ObserveReleaseSource(ctx context.Context, repo contracts.PublicGitHubRepository, branch, strategy string) (ReleaseSource, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeReleaseSource(ctx, &probe{client: client, origin: apiOrigin}, repo, branch, strategy, time.Now)
}

type releasePull struct {
	pull
	MergeCommit string     `json:"merge_commit_sha"`
	MergedAt    *time.Time `json:"merged_at"`
}

func observeReleaseSource(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch, strategy string, now func() time.Time) (out ReleaseSource, err error) {
	if repo.Validate() != nil || !validRef(branch) ||
		(strategy != "squash" && strategy != "merge" && strategy != "rebase") {
		return out, contracts.Reject(contracts.CodeInvalid, "release source requires a pinned repository, branch and integration strategy")
	}
	out = ReleaseSource{Repository: repo, Branch: branch, State: "hold"}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) (ReleaseSource, error) {
		out.Reason = reason
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	fullName := repo.Owner + "/" + repo.Name
	root := "/repos/" + fullName
	var remote struct {
		appRepository
		DefaultBranch string `json:"default_branch"`
	}
	if _, why := p.get(ctx, root, &remote); why != "" {
		return hold(why)
	}
	if remote.ID != repo.ID || !strings.EqualFold(remote.FullName, fullName) || remote.Visibility != "public" ||
		!appFalse(remote.Private) || !appFalse(remote.Archived) || !appFalse(remote.Disabled) || remote.DefaultBranch != branch {
		return hold("repository_or_default_branch_unconfirmed")
	}
	tip, why := readProtectedMergeTip(ctx, p, root, branch)
	if why != "" {
		return hold(why)
	}
	if why := releasePullRule(ctx, p, root, branch, strategy); why != "" {
		return hold(why)
	}
	var associated []releasePull
	header, why := p.get(ctx, root+"/commits/"+tip+"/pulls?per_page=100", &associated)
	if why != "" {
		return hold(why)
	}
	if associated == nil || len(associated) >= 100 || len(header.Values("Link")) != 0 {
		return hold("merge_associations_unconfirmed")
	}
	match := func(candidate releasePull) bool {
		return candidate.ID != 0 && candidate.Number != 0 && candidate.Base.Repo.ID == repo.ID &&
			candidate.Base.Ref == branch && (candidate.MergeCommit == "" || candidate.MergeCommit == tip)
	}
	// For a commit on the default branch, this endpoint identifies the
	// merged PR that introduced it. The current REST schema can omit the
	// old merge SHA field even when the association is present.
	var selected *releasePull
	for _, candidate := range associated {
		if match(candidate) {
			if selected != nil {
				return hold("multiple_associated_pulls")
			}
			selected = &candidate
		}
	}
	if selected == nil {
		return hold("exact_protected_merge_missing")
	}
	var current releasePull
	if _, why := p.get(ctx, root+"/pulls/"+strconv.FormatUint(selected.Number, 10), &current); why != "" {
		return hold(why)
	}
	if !match(current) || current.ID != selected.ID || current.Number != selected.Number ||
		!strings.EqualFold(current.Base.Repo.FullName, fullName) || current.State != "closed" ||
		current.Merged == nil || !*current.Merged || current.MergedAt == nil || current.MergedAt.IsZero() ||
		current.MergedAt.After(now()) || !revision.MatchString(current.Head.SHA) {
		return hold("exact_protected_merge_unconfirmed")
	}
	if selected.MergedAt != nil && !current.MergedAt.Equal(*selected.MergedAt) {
		return hold("merged_pull_changed")
	}
	if why := releasePullRule(ctx, p, root, branch, strategy); why != "" {
		return hold(why)
	}
	after, why := readProtectedMergeTip(ctx, p, root, branch)
	if why != "" {
		return hold(why)
	}
	if after != tip {
		return hold("protected_tip_changed")
	}
	out.State, out.Revision = "source_observed", tip
	out.PullID, out.PullNumber, out.PullHead, out.MergedAt = current.ID, current.Number, current.Head.SHA, current.MergedAt
	return out, nil
}

func releasePullRule(ctx context.Context, p *probe, root, branch, strategy string) string {
	type rule struct {
		Type       string `json:"type"`
		Parameters struct {
			Methods []string `json:"allowed_merge_methods"`
		} `json:"parameters"`
	}
	rules, err := stagedBranchRules[rule](ctx, p, root, branch)
	if err != nil {
		return "branch_rules_unconfirmed"
	}
	active := false
	for _, rule := range rules {
		if rule.Type == "pull_request" {
			active = true
			if !slices.Contains(rule.Parameters.Methods, strategy) {
				return "integration_strategy_not_confirmed"
			}
		}
	}
	if !active {
		return "pull_request_rule_missing"
	}
	return ""
}
