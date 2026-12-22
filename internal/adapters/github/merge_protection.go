package github

import (
	"context"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

type MergeProtectionObservation struct {
	Repository         contracts.PublicGitHubRepository `json:"repository"`
	Branch             string                           `json:"branch"`
	Revision           string                           `json:"revision,omitempty"`
	State              string                           `json:"state"`
	Reasons            []string                         `json:"reasons"`
	RulesetIDs         []uint64                         `json:"ruleset_ids"`
	RequiredApprovals  int                              `json:"required_approvals"`
	PinnedCodeReview   bool                             `json:"pinned_code_review"`
	PinnedPolicy       bool                             `json:"pinned_review_policy,omitempty"`
	PinnedSecurity     bool                             `json:"pinned_security_review"`
	BypassVerification string                           `json:"bypass_verification"`
	Reviewer           *MergeReviewerObservation        `json:"reviewer,omitempty"`
	ObservedAt         time.Time                        `json:"observed_at"`
}

type mergeProtectionRule struct {
	Type       string `json:"type"`
	RulesetID  uint64 `json:"ruleset_id"`
	Source     string `json:"ruleset_source"`
	SourceType string `json:"ruleset_source_type"`
	Parameters struct {
		Approvals *int     `json:"required_approving_review_count"`
		Dismiss   *bool    `json:"dismiss_stale_reviews_on_push"`
		LastPush  *bool    `json:"require_last_push_approval"`
		Resolve   *bool    `json:"required_review_thread_resolution"`
		Methods   []string `json:"allowed_merge_methods"`
		Strict    *bool    `json:"strict_required_status_checks_policy"`
		Checks    *[]struct {
			Name  string `json:"context"`
			AppID *int64 `json:"integration_id"`
		} `json:"required_status_checks"`
	} `json:"parameters"`
}

// ObserveMergeProtection is a read-only prerequisite check. The public API
// proves which rules apply to the branch. When requested, the owner's
// GitHub CLI session confirms that the active rulesets have no bypass actors.
func ObserveMergeProtection(ctx context.Context, repo contracts.PublicGitHubRepository, branch, strategy string,
	reviews contracts.ReviewProfiles, owner MergeOwnerReadback,
) (MergeProtectionObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	var readOwner readMergeOwnerAPI
	if owner.VerifyBypass || owner.Reviewer != "" || owner.Contributor != "" {
		executable, err := mergeOwnerCLI(ctx, apiVersion, owner.Contributor)
		if err != nil {
			return MergeProtectionObservation{}, err
		}
		readOwner = executable
	}
	return observeMergeProtection(ctx, &probe{client: client, origin: apiOrigin}, repo, branch, strategy, reviews, owner, readOwner, time.Now)
}

func observeMergeProtection(ctx context.Context, p *probe, repo contracts.PublicGitHubRepository, branch, strategy string,
	reviews contracts.ReviewProfiles, owner MergeOwnerReadback, readOwner readMergeOwnerAPI, now func() time.Time,
) (out MergeProtectionObservation, err error) {
	if repo.Validate() != nil || !validRef(branch) || !slices.Contains([]string{"merge", "squash", "rebase"}, strategy) ||
		(reviews != (contracts.ReviewProfiles{}) && reviews.Validate() != nil) {
		return out, contracts.Reject(contracts.CodeInvalid, "merge protection preflight requires a pinned repository and integration method with valid review check identities")
	}
	if !validMergeReviewerPair(owner) {
		return out, contracts.Reject(contracts.CodeInvalid, "supply distinct GitHub reviewer and prospective contributor logins together")
	}
	if (owner.VerifyBypass || owner.Reviewer != "") && readOwner == nil {
		return out, contracts.Reject(contracts.CodeInvalid, "owner readback requires an authenticated read-only client")
	}
	out = MergeProtectionObservation{Repository: repo, Branch: branch, State: "hold",
		Reasons: []string{}, RulesetIDs: []uint64{}, BypassVerification: "owner_readback_required"}
	defer func() { out.ObservedAt = now().UTC() }()
	window := timeout
	if readOwner != nil {
		window = 35 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	fullName := repo.Owner + "/" + repo.Name
	root := "/repos/" + fullName
	var remote struct {
		appRepository
		DefaultBranch string `json:"default_branch"`
	}
	if _, why := p.get(ctx, root, &remote); why != "" {
		out.Reasons = append(out.Reasons, "repository_"+why)
		return out, nil
	}
	if remote.ID != repo.ID || !strings.EqualFold(remote.FullName, fullName) || remote.Visibility != "public" ||
		!appFalse(remote.Private) || !appFalse(remote.Archived) || !appFalse(remote.Disabled) || remote.DefaultBranch != branch {
		out.Reasons = append(out.Reasons, "repository_or_default_branch_unconfirmed")
		return out, nil
	}
	tip, why := readProtectedMergeTip(ctx, p, root, branch)
	if why != "" {
		out.Reasons = append(out.Reasons, why)
		return out, nil
	}
	first, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, branch)
	if err != nil {
		out.Reasons = append(out.Reasons, "branch_rules_unconfirmed")
		return out, nil
	}
	var bypassStatus string
	if owner.VerifyBypass {
		bypassStatus = observeMergeBypass(ctx, readOwner, root, first, now)
	}
	var reviewer *MergeReviewerObservation
	if owner.Reviewer != "" {
		reviewer = observeMergeReviewer(ctx, readOwner, root, owner)
	}
	second, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, branch)
	if err != nil {
		out.Reasons = append(out.Reasons, "branch_rules_unconfirmed")
		return out, nil
	}
	before, err := contracts.Digest(first)
	if err != nil {
		return out, err
	}
	after, err := contracts.Digest(second)
	if err != nil {
		return out, err
	}
	if current, why := readProtectedMergeTip(ctx, p, root, branch); current != tip || why != "" || before != after {
		out.Reasons = append(out.Reasons, "protected_branch_changed_during_readback")
		return out, nil
	}
	out.Revision = tip
	summarizeMergeProtection(&out, second, strategy, reviews)
	if owner.VerifyBypass {
		out.BypassVerification = bypassStatus
		if bypassStatus != "no_bypass_actors_observed" {
			out.State = "hold"
			out.Reasons = append(out.Reasons, bypassStatus)
		}
	}
	out.Reviewer = reviewer
	if reviewer != nil && reviewer.State != "eligible_account_observed" {
		out.State = "hold"
		out.Reasons = append(out.Reasons, reviewer.State)
	}
	return out, nil
}

func readProtectedMergeTip(ctx context.Context, p *probe, root, branch string) (string, string) {
	var tip struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, why := p.get(ctx, root+"/branches/"+url.PathEscape(branch), &tip); why != "" {
		return "", why
	}
	if tip.Name != branch || tip.Protected == nil || !*tip.Protected || !revision.MatchString(tip.Commit.SHA) {
		return "", "protected_tip_unconfirmed"
	}
	return tip.Commit.SHA, ""
}

func summarizeMergeProtection(out *MergeProtectionObservation, rules []mergeProtectionRule, strategy string, reviews contracts.ReviewProfiles) {
	approvals, dismiss, lastPush, resolve, method, strict, deleteRule, fastForward := false, false, false, false, false, false, false, false
	var codeConflict, securityConflict, policyConflict bool
	for _, rule := range rules {
		if rule.Type == "" || rule.RulesetID == 0 {
			out.Reasons = append(out.Reasons, "rule_provenance_unconfirmed")
			return
		}
		if !slices.Contains(out.RulesetIDs, rule.RulesetID) {
			out.RulesetIDs = append(out.RulesetIDs, rule.RulesetID)
		}
		fields := rule.Parameters
		switch rule.Type {
		case "deletion":
			deleteRule = true
		case "non_fast_forward":
			fastForward = true
		case "pull_request":
			if fields.Approvals == nil || *fields.Approvals < 0 || fields.Dismiss == nil ||
				fields.LastPush == nil || fields.Resolve == nil || fields.Methods == nil {
				out.Reasons = append(out.Reasons, "pull_request_rule_incomplete")
				return
			}
			// Review-only observations have no configured merge strategy.
			// Still evaluate every rule, including strictness and thread resolution.
			if strategy != "" && !slices.Contains(fields.Methods, strategy) {
				out.Reasons = append(out.Reasons, "configured_merge_method_disallowed")
				return
			}
			method = true
			out.RequiredApprovals = max(out.RequiredApprovals, *fields.Approvals)
			approvals = approvals || *fields.Approvals >= 1
			dismiss, lastPush, resolve = dismiss || *fields.Dismiss, lastPush || *fields.LastPush, resolve || *fields.Resolve
		case "required_status_checks":
			if fields.Strict == nil || fields.Checks == nil {
				out.Reasons = append(out.Reasons, "required_check_rule_incomplete")
				return
			}
			strict = strict || *fields.Strict
			for _, check := range *fields.Checks {
				if check.Name == "" {
					out.Reasons = append(out.Reasons, "required_check_rule_incomplete")
					return
				}
				// Profiles with the same name but different Apps require both
				// pins. Only treat an unexpected producer as ambiguous.
				if reviews.Solo && check.Name == contracts.SoloCheckName {
					if check.AppID == nil || *check.AppID <= 0 || uint64(*check.AppID) != reviews.Code.AppID {
						policyConflict = true
					} else if *fields.Strict {
						out.PinnedPolicy = true
					}
				}
				matchCode := check.Name == reviews.Code.Name && check.AppID != nil && *check.AppID > 0 && uint64(*check.AppID) == reviews.Code.AppID
				matchSecurity := check.Name == reviews.Security.Name && check.AppID != nil && *check.AppID > 0 && uint64(*check.AppID) == reviews.Security.AppID
				codeConflict = codeConflict || check.Name == reviews.Code.Name && !matchCode && !matchSecurity
				securityConflict = securityConflict || check.Name == reviews.Security.Name && !matchSecurity && !matchCode
				out.PinnedCodeReview = out.PinnedCodeReview || matchCode && (!reviews.Solo || *fields.Strict)
				out.PinnedSecurity = out.PinnedSecurity || matchSecurity && (!reviews.Solo || *fields.Strict)
			}
		}
	}
	slices.Sort(out.RulesetIDs)
	out.PinnedPolicy = out.PinnedPolicy && !policyConflict
	if reviews.Solo {
		if !out.PinnedPolicy {
			out.Reasons = append(out.Reasons, "pinned_review_policy_missing_or_conflicting")
		}
		// In Solo the App enforces approval on the reviewed head. A universal
		// human requirement would prevent the maintainer from landing changes.
		if out.RequiredApprovals != 0 || lastPush {
			out.Reasons = append(out.Reasons, "solo_universal_approval_conflict")
		}
	}
	out.PinnedCodeReview = out.PinnedCodeReview && !codeConflict
	out.PinnedSecurity = out.PinnedSecurity && !securityConflict
	for _, check := range []struct {
		ok     bool
		reason string
	}{
		{method, "pull_request_rule_missing"}, {approvals || reviews.Solo, "required_approval_missing"},
		{dismiss, "stale_review_dismissal_missing"}, {lastPush || reviews.Solo, "last_push_approval_missing"},
		{resolve, "review_thread_resolution_missing"}, {strict, "up_to_date_checks_missing"},
		{deleteRule, "branch_deletion_rule_missing"}, {fastForward, "force_push_rule_missing"},
	} {
		if !check.ok {
			out.Reasons = append(out.Reasons, check.reason)
		}
	}
	if reviews == (contracts.ReviewProfiles{}) {
		out.Reasons = append(out.Reasons, "review_check_producers_not_configured")
	} else {
		if !out.PinnedCodeReview {
			out.Reasons = append(out.Reasons, "pinned_code_review_check_missing_or_conflicting")
		}
		if !out.PinnedSecurity {
			out.Reasons = append(out.Reasons, "pinned_security_review_check_missing_or_conflicting")
		}
	}
	if len(out.Reasons) == 0 {
		out.State = "rules_observed"
	}
}
