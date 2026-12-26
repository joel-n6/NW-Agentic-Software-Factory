package github

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReviewGateTarget pins the exact change and the two independently interpreted
// check producers. It is supplied by the operator, never inferred from a comment.
type ReviewGateTarget struct {
	Solo          bool        `json:"solo_maintainer,omitzero"`
	SchemaVersion int         `json:"schema_version"`
	Pull          Target      `json:"pull"`
	Code          ReviewCheck `json:"code"`
	Security      ReviewCheck `json:"security"`
}

type ReviewCheck = contracts.ReviewCheck

type ReviewGateResult struct {
	externalID string
	Expected   ReviewCheck `json:"expected"`
	State      string      `json:"state"`
	Reason     string      `json:"reason"`
	Check      *Check      `json:"check,omitempty"`
	Evidence   string      `json:"evidence,omitempty"`
}

type ReviewGateReport struct {
	// CI is a display-only snapshot. It cannot authorize a merge.
	CI []ReviewGateResult `json:"ci,omitempty"`

	SoloPolicy       *ReviewGateResult `json:"solo_policy,omitempty"`
	CodeRequired     *bool             `json:"code_required,omitempty"`
	SecurityRequired *bool             `json:"security_required,omitempty"`
	Policy           string            `json:"policy,omitempty"`
	SchemaVersion    int               `json:"schema_version"`
	Scope            contracts.Scope   `json:"scope"`
	RepositoryID     uint64            `json:"repository_id,string"`
	PullID           uint64            `json:"pull_id,string"`
	PullNumber       uint64            `json:"pull_number,string"`
	BaseSHA          string            `json:"base_sha,omitempty"`
	IntegrationSHA   string            `json:"integration_sha,omitempty"`
	HeadSHA          string            `json:"head_sha"`
	ObservedAt       time.Time         `json:"observed_at"`
	State            string            `json:"state"`
	Reason           string            `json:"reason,omitempty"`
	Code             ReviewGateResult  `json:"code"`
	Security         ReviewGateResult  `json:"security"`
}

// MatchesDisposition binds both published results to one locally verified
// statement. Arbitrary external IDs are never returned in the public report.
func (out ReviewGateReport) MatchesDisposition(id contracts.ReviewPullIdentity, digest string) bool {
	return id.Validate() == nil && contracts.IsDigest(digest) && out.State == "reviews_passed" &&
		out.Policy == "required" && out.CodeRequired != nil && *out.CodeRequired && out.SecurityRequired != nil && *out.SecurityRequired && out.Scope == id.Scope &&
		out.PullID == id.PullID && out.PullNumber == id.PullNumber && out.HeadSHA == id.Head && out.BaseSHA == id.Base &&
		(out.SoloPolicy == nil || out.SoloPolicy.externalID == "nwaf-review-policy-"+digest) && out.Code.externalID == "nwaf-review-code-"+digest && out.Security.externalID == "nwaf-review-security-"+digest
}

// Validate checks enrollment and review identities before opening a signed-in reader.
func (t ReviewGateTarget) Validate(e contracts.Enrollment) error {
	pins := contracts.ReviewProfiles{Solo: t.Solo, Code: t.Code, Security: t.Security}
	if t.SchemaVersion != contracts.Version || pins.Validate() != nil ||
		t.Pull.CheckName != "" || t.Pull.CheckAppID != 0 {
		return contracts.Reject(contracts.CodeInvalid, "supply two distinct, trusted review check identities")
	}
	first := t.Pull
	first.CheckName, first.CheckAppID = t.Code.Name, t.Code.AppID
	return first.validate(e)
}

// ObserveReviewGates reads the public Checks API only. Its report is evidence
// for the operator and grants no permission to merge or publish.
func ObserveReviewGates(ctx context.Context, e contracts.Enrollment, t ReviewGateTarget) (ReviewGateReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	p := &probe{client: client, origin: apiOrigin}
	return observeReviewGates(ctx, e, t, p, time.Now)
}

func observeReviewGates(ctx context.Context, e contracts.Enrollment, t ReviewGateTarget, p *probe, now func() time.Time) (out ReviewGateReport, err error) {
	if err := t.Validate(e); err != nil {
		return out, err
	}
	return readOpenReviews(ctx, t, p, now, false, "")
}

// ObserveOpenReviews resolves a PR number only inside the saved repository.
// Pass an empty strategy for display only. Merge callers supply the configured
// method and must also compare all identities with the signed review.
func ObserveOpenReviews(ctx context.Context, scope contracts.Scope, repo contracts.PublicGitHubRepository,
	branch string, number uint64, pins contracts.ReviewProfiles, strategy string) (ReviewGateReport, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return observeOpenReviews(ctx, &probe{client: client, origin: apiOrigin}, scope, repo, branch, number, pins, strategy)
}

func observeOpenReviews(ctx context.Context, p *probe, scope contracts.Scope, repo contracts.PublicGitHubRepository,
	branch string, number uint64, pins contracts.ReviewProfiles, strategy string) (ReviewGateReport, error) {
	var empty ReviewGateReport
	if scope.Validate() != nil || repo.Validate() != nil || !validRef(branch) || number == 0 || pins.Validate() != nil {
		return empty, contracts.Reject(contracts.CodeInvalid, "review lookup requires a saved repository, branch, PR and review pins")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var pr pull
	if _, why := p.get(ctx, "/repos/"+repo.Owner+"/"+repo.Name+"/pulls/"+strconv.FormatUint(number, 10), &pr); why != "" {
		return empty, contracts.Reject(contracts.CodeUnknown, "could not verify open PR")
	}
	id := contracts.ReviewPullIdentity{Scope: scope, PullID: pr.ID, PullNumber: number, Base: pr.Base.SHA, Head: pr.Head.SHA}
	if id.Validate() != nil || !matchesOpenReviewPull(pr, repo, branch, id) {
		return empty, contracts.Reject(contracts.CodeConflict, "expected a ready PR in the saved repository")
	}
	target := Target{SchemaVersion: contracts.Version, Scope: scope, Owner: repo.Owner, Repository: repo.Name,
		RepositoryID: repo.ID, DraftNumber: number, DraftID: pr.ID, BaseBranch: branch, BaseSHA: id.Base,
		HeadRepositoryID: repo.ID, HeadBranch: pr.Head.Ref, HeadSHA: id.Head, Deadline: time.Now().UTC().Add(timeout)}
	return readOpenReviews(ctx, ReviewGateTarget{Solo: pins.Solo, Pull: target, Code: pins.Code, Security: pins.Security}, p, time.Now, true, strategy)
}

func readOpenReviews(ctx context.Context, t ReviewGateTarget, p *probe, now func() time.Time, readyOnly bool, strategy string) (out ReviewGateReport, err error) {
	pr := t.Pull
	out = ReviewGateReport{SchemaVersion: contracts.Version, Scope: pr.Scope, RepositoryID: pr.RepositoryID,
		PullID: pr.DraftID, PullNumber: pr.DraftNumber, BaseSHA: pr.BaseSHA, HeadSHA: pr.HeadSHA,
		State: "hold", Policy: "unconfirmed", Code: ReviewGateResult{Expected: t.Code}, Security: ReviewGateResult{Expected: t.Security}}
	defer func() { out.ObservedAt = now().UTC() }()
	hold := func(reason string) {
		out.Reason = reason
		out.Policy = "unconfirmed"
		out.CodeRequired, out.SecurityRequired, out.CI = nil, nil, nil
		if t.Solo {
			out.enableSolo()
			out.SoloPolicy.State, out.SoloPolicy.Reason = "unconfirmed", reason
		}
		out.Code = ReviewGateResult{Expected: t.Code, State: "unconfirmed", Reason: reason}
		out.Security = ReviewGateResult{Expected: t.Security, State: "unconfirmed", Reason: reason}
	}
	if pr.HeadRepositoryID != pr.RepositoryID {
		hold("fork_head")
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	repoPath := "/repos/" + pr.Owner + "/" + pr.Repository
	prPath := repoPath + "/pulls/" + strconv.FormatUint(pr.DraftNumber, 10)
	var repo repository
	if _, why := p.get(ctx, repoPath, &repo); why != "" {
		hold(why)
		return out, nil
	}
	if repo.ID != pr.RepositoryID || !strings.EqualFold(repo.FullName, pr.Owner+"/"+pr.Repository) {
		hold("repository_identity_unconfirmed")
		return out, nil
	}
	draft := false
	readPull := func() string {
		var observed pull
		if _, why := p.get(ctx, prPath, &observed); why != "" {
			return why
		}
		if observed.State != "open" || observed.Draft == nil || (readyOnly && *observed.Draft) || observed.Merged == nil || *observed.Merged {
			return "pull_request_not_open"
		}
		draft = draft || *observed.Draft
		return pr.matchPull(observed, false)
	}
	if why := readPull(); why != "" {
		hold(why)
		return out, nil
	}
	if t.Solo {
		out.enableSolo()
	}
	out.readChecks(func(expected ReviewCheck) ReviewGateResult {
		return checkReviewGate(ctx, p, repoPath, pr, expected, func(run checkRun) (*Check, string, string) {
			return evaluateCheck(pr, run, now())
		})
	})
	seven := out.observeReviewRules(ctx, p, repoPath, pr.BaseBranch, strategy)
	if readyOnly && strategy == "" && seven {
		out.CI = observeFactoryCI(ctx, p, repoPath, t, now)
	}
	if why := readPull(); why != "" {
		hold(why)
		return out, nil
	}
	if draft {
		out.Reason = "pull_request_draft"
		return out, nil
	}
	if out.Policy != "required" {
		out.Reason = out.Policy
		return out, nil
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

// Check the active rules independently of check outcomes. Full merge
// protection (including human approvals and bypass) remains a separate gate.
func (out *ReviewGateReport) observeReviewRules(ctx context.Context, p *probe, root, branch, strategy string) bool {
	rules, err := stagedBranchRules[mergeProtectionRule](ctx, p, root, branch)
	if err != nil {
		out.Policy = "review_rules_unconfirmed"
		return false
	}
	var protection MergeProtectionObservation
	summarizeMergeProtection(&protection, rules, strategy, contracts.ReviewProfiles{
		Solo: out.SoloPolicy != nil, Code: out.Code.Expected, Security: out.Security.Expected,
	})
	if out.SoloPolicy != nil && protection.State != "rules_observed" {
		out.Policy = "solo_rules_unconfirmed"
		return false
	}
	for _, reason := range protection.Reasons {
		switch reason {
		case "configured_merge_method_disallowed", "rule_provenance_unconfirmed", "pull_request_rule_incomplete", "required_check_rule_incomplete":
			out.Policy = reason
			return false
		}
	}
	out.CodeRequired, out.SecurityRequired = &protection.PinnedCodeReview, &protection.PinnedSecurity
	out.Policy = "required"
	for _, reason := range protection.Reasons {
		switch reason {
		case "review_thread_resolution_missing", "up_to_date_checks_missing",
			"pinned_code_review_check_missing_or_conflicting", "pinned_security_review_check_missing_or_conflicting":
			out.Policy = reason
			return false
		}
	}
	return delegatedRules(rules, contracts.ReviewProfiles{
		Solo: out.SoloPolicy != nil, Code: out.Code.Expected, Security: out.Security.Expected,
	})
}

func (out *ReviewGateReport) readChecks(read func(ReviewCheck) ReviewGateResult) {
	if out.SoloPolicy != nil {
		*out.SoloPolicy = read(out.SoloPolicy.Expected)
	}
	out.Code, out.Security = read(out.Code.Expected), read(out.Security.Expected)
	if out.Code.State != "check_succeeded" || out.Security.State != "check_succeeded" {
		return
	}
	// Check again before reporting a pass in case a reviewer reran on
	// the same commit while the other result was being read.
	results := []*ReviewGateResult{&out.Code, &out.Security}
	if out.SoloPolicy != nil {
		if out.SoloPolicy.State != "check_succeeded" {
			return
		}
		results = append(results, out.SoloPolicy)
	}
	for _, result := range results {
		current := read(result.Expected)
		if current.State != "check_succeeded" || current.Check.ID != result.Check.ID ||
			current.externalID != result.externalID || !current.Check.CompletedAt.Equal(*result.Check.CompletedAt) {
			*result = ReviewGateResult{Expected: result.Expected, State: "unconfirmed", Reason: "review_check_changed"}
		}
	}
}

func checkReviewGate(ctx context.Context, p *probe, repoPath string, target Target, expected ReviewCheck,
	evaluate func(checkRun) (*Check, string, string)) ReviewGateResult {
	out := ReviewGateResult{Expected: expected}
	target.CheckAppID, target.CheckName = expected.AppID, expected.Name
	runs, _, state, reason := readDraftChecks(ctx, p, repoPath, target)
	switch {
	case reason != "":
		out.State, out.Reason = state, reason
	case len(runs) == 0:
		out.State, out.Reason = "missing", "review_check_missing"
	case len(runs) > 1:
		out.State, out.Reason = "ambiguous", "multiple_runs_for_review_check"
	default:
		out.externalID = runs[0].ExternalID
		out.Check, out.State, out.Reason = evaluate(runs[0])
		if out.Check != nil {
			out.Evidence = fmt.Sprintf("https://github.com/%s/%s/runs/%d", target.Owner, target.Repository, out.Check.ID)
		}
	}
	return out
}

func (out *ReviewGateReport) enableSolo() {
	out.SoloPolicy = &ReviewGateResult{Expected: ReviewCheck{Name: contracts.SoloCheckName, AppID: out.Code.Expected.AppID}}
}
func (out ReviewGateReport) soloPassed() bool {
	if out.SoloPolicy == nil {
		return true
	}
	digest, ok := strings.CutPrefix(out.Code.externalID, "nwaf-review-code-")
	return ok && contracts.IsDigest(digest) && out.SoloPolicy.State == "check_succeeded" && out.Security.externalID == "nwaf-review-security-"+digest && out.SoloPolicy.externalID == "nwaf-review-policy-"+digest
}
