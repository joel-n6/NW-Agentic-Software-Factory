package github

import (
	"context"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// PublicationPreflight reports directly observed facts before a draft exists.
// The anonymous reader never grants publication or reviews workflow contents.
type PublicationPreflight struct {
	SchemaVersion           int           `json:"schema_version"`
	Target                  Target        `json:"target"`
	State                   string        `json:"state"`
	Reason                  string        `json:"reason"`
	ObservedAt              time.Time     `json:"observed_at"`
	APIRequests             int           `json:"api_requests"`
	BaseRefMatched          bool          `json:"base_ref_matched"`
	BaseRulesets            *BaseRulesets `json:"base_rulesets,omitempty"`
	CandidateRef            string        `json:"candidate_ref,omitempty"`
	ActionsEnabled          *bool         `json:"actions_enabled,omitempty"`
	DefaultTokenPermissions string        `json:"default_token_permissions,omitempty"`
	ActionsCanApprove       *bool         `json:"actions_can_approve,omitempty"`
	RepositoryRunnerCount   *int          `json:"repository_runner_count,omitempty"`
}

// BaseRulesets summarizes just the active rulesets returned for the enrolled
// base. Classic protection, bypass authority and individual reviews are separate.
type BaseRulesets struct {
	Unavailable              string `json:"unavailable,omitempty"`
	PullRequestRule          *bool  `json:"pull_request_rule,omitempty"`
	MaxRequiredApprovalCount *int   `json:"max_required_approval_count,omitempty"`
	PinnedCheckRequired      *bool  `json:"pinned_check_required,omitempty"`
}

func readBaseRulesets(ctx context.Context, p *probe, root string, t Target) *BaseRulesets {
	var rules *[]struct {
		Type       string `json:"type"`
		Parameters struct {
			Approvals *int `json:"required_approving_review_count"`
			Checks    *[]struct {
				Context string `json:"context"`
				AppID   *int64 `json:"integration_id"`
			} `json:"required_status_checks"`
		} `json:"parameters"`
	}
	header, why := p.get(ctx, root+"/rules/branches/"+url.PathEscape(t.BaseBranch)+"?per_page=100", &rules)
	if why != "" {
		return &BaseRulesets{Unavailable: why}
	}
	incomplete := &BaseRulesets{Unavailable: "incomplete_rule_inventory"}
	if rules == nil || len(*rules) > 100 || len(header.Values("Link")) != 0 {
		return incomplete
	}
	prRule, pinned := false, false
	var approvals *int
	for _, rule := range *rules {
		switch rule.Type {
		case "":
			return incomplete
		case "pull_request":
			n := rule.Parameters.Approvals
			if n == nil || *n < 0 {
				return incomplete
			}
			prRule = true
			if approvals == nil || *n > *approvals {
				approvals = n
			}
		case "required_status_checks":
			if rule.Parameters.Checks == nil {
				return incomplete
			}
			for _, check := range *rule.Parameters.Checks {
				if check.Context == "" {
					return incomplete
				}
				if check.Context == t.CheckName && check.AppID != nil && *check.AppID > 0 && uint64(*check.AppID) == t.CheckAppID {
					pinned = true
				}
			}
		}
	}
	return &BaseRulesets{PullRequestRule: &prRule, MaxRequiredApprovalCount: approvals, PinnedCheckRequired: &pinned}
}

type reference struct {
	Name   string `json:"ref"`
	Object struct {
		Type string `json:"type"`
		SHA  string `json:"sha"`
	} `json:"object"`
}

func (r reference) valid() bool {
	name, ok := strings.CutPrefix(r.Name, "refs/heads/")
	return ok && validRef(name) && r.Object.Type == "commit" && revision.MatchString(r.Object.SHA)
}

// Preflight uses the same anonymous fixed-origin GET transport as Observe.
func Preflight(ctx context.Context, e contracts.Enrollment, target Target) (PublicationPreflight, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return preflight(ctx, e, target, client, apiOrigin, time.Now)
}

func preflight(ctx context.Context, e contracts.Enrollment, t Target, client *http.Client, origin string, now func() time.Time) (out PublicationPreflight, err error) {
	if err := t.validateTarget(e); err != nil {
		return out, err
	}
	if t.DraftID != 0 || t.DraftNumber != 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "publication preflight precedes any draft identity")
	}
	out = PublicationPreflight{SchemaVersion: contracts.Version, Target: t}
	set := func(state, reason string) (PublicationPreflight, error) {
		out.State, out.Reason = state, reason
		return out, nil
	}
	requests := probe{client: client, origin: origin}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), requests.count
	}()
	started := now()
	if started.Before(e.IssuedAt) {
		return out, contracts.Reject(contracts.CodeInvalid, "enrollment epoch has not started")
	}
	window := min(timeout, t.Deadline.Sub(started), e.ExpiresAt.Sub(started))
	if window <= 0 {
		return set("timed_out", "preflight_or_enrollment_deadline_elapsed")
	}
	if t.HeadRepositoryID != t.RepositoryID {
		return set("unsupported", "fork_head")
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	root := "/repos/" + t.Owner + "/" + t.Repository
	var repo struct {
		repository
		Archived   *bool  `json:"archived"`
		Disabled   *bool  `json:"disabled"`
		Visibility string `json:"visibility"`
	}
	if _, reason := requests.get(ctx, root, &repo); reason != "" {
		return set("unconfirmed", "repository_"+reason)
	}
	if repo.ID == 0 || repo.FullName == "" || repo.Archived == nil ||
		repo.Disabled == nil || repo.Visibility == "" {
		return set("unconfirmed", "repository_metadata_incomplete")
	}
	if repo.ID != t.RepositoryID || !strings.EqualFold(repo.FullName, t.Owner+"/"+t.Repository) {
		return set("blocked", "repository_identity_changed")
	}
	if repo.Visibility != "public" || *repo.Archived || *repo.Disabled {
		return set("blocked", "repository_is_not_active_and_public")
	}
	readBase := func() (string, string) {
		var ref reference
		if _, reason := requests.get(ctx, root+"/git/ref/heads/"+t.BaseBranch, &ref); reason != "" {
			return "unconfirmed", "base_" + reason
		}
		if !ref.valid() || ref.Name != "refs/heads/"+t.BaseBranch {
			return "unconfirmed", "base_reference_incomplete"
		}
		if ref.Object.SHA != t.BaseSHA {
			return "blocked", "enrolled_base_changed"
		}
		return "", ""
	}
	if state, why := readBase(); why != "" {
		return set(state, why)
	}
	out.BaseRefMatched = true
	head := "refs/heads/" + t.HeadBranch
	var matching *[]reference
	header, reason := requests.get(ctx, root+"/git/matching-refs/heads/"+t.HeadBranch, &matching)
	if reason != "" {
		return set("unconfirmed", "candidate_ref_"+reason)
	}
	if matching == nil || len(*matching) > 64 || len(header.Values("Link")) != 0 {
		return set("unconfirmed", "candidate_ref_inventory_incomplete")
	}
	seen := map[string]bool{}
	for _, ref := range *matching {
		if !ref.valid() || !strings.HasPrefix(ref.Name, head) || seen[ref.Name] {
			return set("unconfirmed", "candidate_ref_inventory_inconsistent")
		}
		seen[ref.Name] = true
		if ref.Name == head {
			if ref.Object.SHA != t.HeadSHA {
				out.CandidateRef = "different_revision"
				return set("blocked", "candidate_branch_changed")
			}
			out.CandidateRef = "matching_revision"
		}
		if strings.HasPrefix(ref.Name, head+"/") {
			return set("blocked", "candidate_branch_has_descendants")
		}
	}
	if out.CandidateRef == "matching_revision" {
		return set("reconcile", "candidate_branch_already_exists")
	}
	out.CandidateRef = "exact_ref_not_listed"
	out.BaseRulesets = readBaseRulesets(ctx, &requests, root, t)

	var policy struct {
		Enabled *bool `json:"enabled"`
	}
	if _, reason = requests.get(ctx, root+"/actions/permissions", &policy); reason != "" {
		return set("unconfirmed", "actions_permissions_"+reason)
	}
	if policy.Enabled == nil {
		return set("unconfirmed", "actions_permissions_incomplete")
	}
	out.ActionsEnabled = policy.Enabled
	if !*policy.Enabled {
		return set("unconfirmed", "repository_actions_disabled")
	}
	var permissions struct {
		Token   string `json:"default_workflow_permissions"`
		Approve *bool  `json:"can_approve_pull_request_reviews"`
	}
	if _, reason = requests.get(ctx, root+"/actions/permissions/workflow", &permissions); reason != "" {
		return set("unconfirmed", "workflow_permissions_"+reason)
	}
	if permissions.Approve == nil || permissions.Token != "read" && permissions.Token != "write" {
		return set("unconfirmed", "workflow_permissions_incomplete")
	}
	out.DefaultTokenPermissions, out.ActionsCanApprove = permissions.Token, permissions.Approve
	if permissions.Token != "read" || *permissions.Approve {
		return set("unconfirmed", "privileged_default_workflow_permissions")
	}
	var runners struct {
		Total   *int                   `json:"total_count"`
		Records *[]struct{ ID uint64 } `json:"runners"`
	}
	if _, reason = requests.get(ctx, root+"/actions/runners?per_page=1", &runners); reason != "" {
		return set("unconfirmed", "repository_runners_"+reason)
	}
	if runners.Total == nil || runners.Records == nil || *runners.Total < 0 ||
		(*runners.Total > 0) != (len(*runners.Records) == 1) || len(*runners.Records) > 1 {
		return set("unconfirmed", "repository_runner_inventory_incomplete")
	}
	out.RepositoryRunnerCount = runners.Total
	if *runners.Total > 0 {
		return set("unconfirmed", "repository_self_hosted_runner_present")
	}
	if state, why := readBase(); why != "" {
		out.BaseRefMatched = false
		return set(state, why)
	}
	if ended := now(); !ended.Before(t.Deadline) || !ended.Before(e.ExpiresAt) {
		return set("timed_out", "preflight_or_enrollment_deadline_elapsed")
	}
	return set("unconfirmed", "effective_push_and_pull_request_execution_requires_review")
}
