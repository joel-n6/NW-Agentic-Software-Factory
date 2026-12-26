package github

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	fixtureWorkflowName   = "factory-fixture.yml"
	fixtureWorkflowSHA256 = "cd5757eebca8efe3c4b667e60d9a89753979e6eaeb3749a25ee366f429919319"
	fixtureDraftCheck     = "Factory fixture draft"
	fixtureCheckAppID     = 15368
)

func validateFixturePublicationTarget(e contracts.Enrollment, t Target) error {
	if err := t.validateTarget(e); err != nil {
		return err
	}
	if t.DraftID != 0 || t.DraftNumber != 0 || t.HeadRepositoryID != t.RepositoryID || len(t.HeadSHA) != len(t.BaseSHA) ||
		t.BaseBranch != "main" || !strings.HasPrefix(t.HeadBranch, "factory-fixture/") ||
		t.CheckName != fixtureDraftCheck || t.CheckAppID != fixtureCheckAppID {
		return contracts.Reject(contracts.CodeInvalid, "publication requires the exact disposable workflow and a same-repository fixture branch")
	}
	return nil
}

func fixturePublicationWindow(e contracts.Enrollment, t Target, now time.Time) (time.Duration, error) {
	if err := e.Validate(now); err != nil {
		return 0, err
	}
	if err := validateFixturePublicationTarget(e, t); err != nil {
		return 0, err
	}
	if !now.Before(t.Deadline) || t.Deadline.After(e.ExpiresAt) {
		return 0, contracts.Reject(contracts.CodeExpired, "publication requires a current deadline inside the enrollment epoch")
	}
	return min(timeout, t.Deadline.Sub(now)), nil
}

func stagedDraftWindow(e contracts.Enrollment, intent DraftIntent, now time.Time) (time.Duration, error) {
	window, err := fixturePublicationWindow(e, intent.Target, now)
	if err != nil {
		return 0, err
	}
	if intent.SchemaVersion != contracts.Version || !contracts.IsDigest(intent.Marker) || intent.AppBotID == 0 {
		return 0, contracts.Reject(contracts.CodeInvalid, "draft creation requires an exact App bot and intent marker")
	}
	if parent := intent.RepairParentSHA; parent != "" &&
		(!revision.MatchString(parent) || len(parent) != len(intent.Target.HeadSHA) ||
			parent == intent.Target.BaseSHA || parent == intent.Target.HeadSHA) {
		return 0, contracts.Reject(contracts.CodeInvalid, "draft publication requires a distinct full repair parent in the same object format")
	}
	return window, nil
}

// verifyStagedDraft checks public target facts before requesting a write token.
// Effective settings and control of the two branches require operator evidence.
func verifyStagedDraft(ctx context.Context, e contracts.Enrollment, intent DraftIntent, client *http.Client, origin string, now func() time.Time) error {
	window, err := stagedDraftWindow(e, intent, now())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	target := intent.Target
	requests := probe{client: client, origin: origin}
	root := "/repos/" + target.Owner + "/" + target.Repository
	if err := checkStagedRefs(ctx, &requests, root, target); err != nil {
		return err
	}
	if err := checkStagedPublicationRules(ctx, &requests, root, target); err != nil {
		return err
	}
	githubTrees := make(map[string]bool, 3)
	chain := []string{target.BaseSHA}
	if intent.RepairParentSHA != "" {
		chain = append(chain, intent.RepairParentSHA)
	}
	chain = append(chain, target.HeadSHA)
	parent := ""
	for _, commit := range chain {
		if err := checkStagedWorkflow(ctx, &requests, root, commit, parent, githubTrees); err != nil {
			return err
		}
		parent = commit
	}
	if err := ctx.Err(); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "staged verification window ended", err)
	}
	_, err = stagedDraftWindow(e, intent, now())
	return err
}

// verifyStagedDraftRefs rereads mutable refs, pull requests and branch rules
// immediately before the durable dispatch reservation. The exact Git objects
// were verified earlier.
func verifyStagedDraftRefs(ctx context.Context, e contracts.Enrollment, intent DraftIntent, client *http.Client, origin string, now func() time.Time) error {
	window, err := stagedDraftWindow(e, intent, now())
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, window)
	defer cancel()
	target := intent.Target
	requests := probe{client: client, origin: origin}
	root := "/repos/" + target.Owner + "/" + target.Repository
	if err := checkStagedRefs(ctx, &requests, root, target); err != nil {
		return err
	}
	if err := checkStagedPublicationRules(ctx, &requests, root, target); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return contracts.WithCause(contracts.CodeUnknown, "staged verification window ended", err)
	}
	_, err = stagedDraftWindow(e, intent, now())
	return err
}

func checkStagedRefs(ctx context.Context, requests *probe, root string, t Target) error {
	if _, err := readFixtureRepository(ctx, requests, root, t); err != nil {
		return err
	}
	if err := checkProtectedFixtureBase(ctx, requests, root, t); err != nil {
		return err
	}
	if ref := readDraftBranch(ctx, requests, root, t.HeadBranch, t.HeadSHA); ref.State != "matches_intent" {
		return contracts.Reject(contracts.CodeConflict, "cannot verify the exact staged head: "+ref.State)
	}
	return checkUnusedDraftHead(ctx, requests, root, t)
}

func readFixtureRepository(ctx context.Context, requests *probe, root string, t Target) (appRepository, error) {
	var repo struct {
		appRepository
		DefaultBranch string `json:"default_branch"`
	}
	if _, reason := requests.get(ctx, root, &repo); reason != "" {
		return appRepository{}, contracts.Reject(contracts.CodeUnknown, "cannot verify the publication repository: "+reason)
	}
	if repo.ID != t.RepositoryID || !strings.EqualFold(repo.FullName, t.Owner+"/"+t.Repository) ||
		!appFalse(repo.Archived) || !appFalse(repo.Disabled) || !appFalse(repo.Private) ||
		repo.Visibility != "public" || repo.DefaultBranch != t.BaseBranch {
		return appRepository{}, contracts.Reject(contracts.CodeConflict, "publication requires the exact active public repository with main as its default")
	}
	return repo.appRepository, nil
}

func checkProtectedFixtureBase(ctx context.Context, requests *probe, root string, t Target) error {
	var base struct {
		Name      string `json:"name"`
		Protected *bool  `json:"protected"`
		Commit    struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	if _, reason := requests.get(ctx, root+"/branches/main", &base); reason != "" {
		return contracts.Reject(contracts.CodeUnknown, "cannot verify the protected base: "+reason)
	}
	if base.Name != t.BaseBranch || base.Protected == nil || !*base.Protected || base.Commit.SHA != t.BaseSHA {
		return contracts.Reject(contracts.CodeConflict, "publication base differs from the exact protected main")
	}
	return nil
}

func checkUnusedDraftHead(ctx context.Context, requests *probe, root string, t Target) error {
	_, _, reason := findDraft(ctx, requests, root, t)
	if reason != "no_draft_observed" {
		if reason == "" || reason == "multiple_pull_requests_for_head" {
			return contracts.Reject(contracts.CodeConflict, "a pull request already used the fixture head")
		}
		return contracts.Reject(contracts.CodeUnknown, "cannot verify that the fixture head has no pull requests: "+reason)
	}
	return nil
}

func checkStagedPublicationRules(ctx context.Context, requests *probe, root string, t Target) error {
	if err := checkStagedBaseRules(ctx, requests, root, t); err != nil {
		return err
	}
	return checkStagedHeadRules(ctx, requests, root, t)
}

func stagedBranchRules[Rule any](ctx context.Context, requests *probe, root, branch string) ([]Rule, error) {
	var rules *[]Rule
	header, reason := requests.get(ctx, root+"/rules/branches/"+url.PathEscape(branch)+"?per_page=100", &rules)
	if reason != "" || rules == nil || len(*rules) >= 100 || len(header.Values("Link")) != 0 {
		return nil, contracts.Reject(contracts.CodeUnknown, "cannot verify the complete active rules for the approved branch")
	}
	return *rules, nil
}

func checkStagedBaseRules(ctx context.Context, requests *probe, root string, t Target) error {
	type baseRule struct {
		Type       string `json:"type"`
		Parameters struct {
			Approvals *int  `json:"required_approving_review_count"`
			Strict    *bool `json:"strict_required_status_checks_policy"`
			Checks    *[]struct {
				Context string  `json:"context"`
				AppID   *uint64 `json:"integration_id"`
			} `json:"required_status_checks"`
		} `json:"parameters"`
	}
	rules, err := stagedBranchRules[baseRule](ctx, requests, root, t.BaseBranch)
	if err != nil {
		return err
	}
	review, check := false, false
	for _, rule := range rules {
		switch rule.Type {
		case "":
			return contracts.Reject(contracts.CodeUnknown, "active base rule type is missing")
		case "pull_request":
			if rule.Parameters.Approvals == nil || *rule.Parameters.Approvals < 0 {
				return contracts.Reject(contracts.CodeUnknown, "required approval count is unconfirmed")
			}
			review = review || *rule.Parameters.Approvals >= 1
		case "required_status_checks":
			if rule.Parameters.Checks == nil || rule.Parameters.Strict == nil {
				return contracts.Reject(contracts.CodeUnknown, "active required checks are unconfirmed")
			}
			for _, required := range *rule.Parameters.Checks {
				if required.Context == "" {
					return contracts.Reject(contracts.CodeUnknown, "required check name is missing")
				}
				if required.Context != t.CheckName {
					continue
				}
				if required.AppID == nil || *required.AppID != t.CheckAppID {
					return contracts.Reject(contracts.CodeConflict, "active draft check lacks the reviewed GitHub Actions producer")
				}
				check = check || *rule.Parameters.Strict
			}
		}
	}
	if !review || !check {
		return contracts.Reject(contracts.CodeConflict, "protected main must require an approval and a current draft check from GitHub Actions")
	}
	return nil
}

func checkStagedHeadRules(ctx context.Context, requests *probe, root string, t Target) error {
	type headRule struct {
		Type       string         `json:"type"`
		Parameters jsontext.Value `json:"parameters"`
	}
	rules, err := stagedBranchRules[headRule](ctx, requests, root, t.HeadBranch)
	if err != nil {
		return err
	}
	update, deletion := false, false
	for _, rule := range rules {
		switch rule.Type {
		case "":
			return contracts.Reject(contracts.CodeUnknown, "active staged head rule type is missing")
		case "update":
			// GitHub omits parameters when the rule applies the default
			// update restriction with no fetch-and-merge exception.
			if rule.Parameters != nil {
				var parameters map[string]jsontext.Value
				if json.Unmarshal(rule.Parameters, &parameters) != nil || parameters == nil {
					return contracts.Reject(contracts.CodeUnknown, "active staged head update parameters are incomplete")
				}
				flag, exists := parameters["update_allows_fetch_and_merge"]
				if len(parameters) > 1 || len(parameters) == 1 && !exists {
					return contracts.Reject(contracts.CodeUnknown, "active staged head update parameters are unsupported")
				}
				if exists {
					var allowed *bool
					if json.Unmarshal(flag, &allowed) != nil || allowed == nil {
						return contracts.Reject(contracts.CodeUnknown, "active staged head update exception is unconfirmed")
					}
					if *allowed {
						return contracts.Reject(contracts.CodeConflict, "staged head update rule allows fetch and merge")
					}
				}
			}
			update = true
		case "deletion":
			if rule.Parameters != nil {
				var parameters map[string]jsontext.Value
				if json.Unmarshal(rule.Parameters, &parameters) != nil || parameters == nil || len(parameters) != 0 {
					return contracts.Reject(contracts.CodeUnknown, "active staged head deletion parameters are unsupported")
				}
			}
			deletion = true
		}
	}
	if !update || !deletion {
		return contracts.Reject(contracts.CodeConflict, "staged head must restrict updates and deletion")
	}
	return nil
}

type stagedGitObject struct {
	SHA string `json:"sha"`
}

type stagedTreeEntry struct {
	stagedGitObject
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
}

func (o stagedGitObject) validFor(commit string) bool {
	return len(o.SHA) == len(commit) && revision.MatchString(o.SHA)
}

func readStagedTree(ctx context.Context, requests *probe, root, sha string) ([]stagedTreeEntry, error) {
	var tree struct {
		stagedGitObject
		Truncated *bool              `json:"truncated"`
		Entries   *[]stagedTreeEntry `json:"tree"`
	}
	if _, reason := requests.get(ctx, root+"/git/trees/"+sha, &tree); reason != "" ||
		tree.SHA != sha || tree.Truncated == nil || *tree.Truncated || tree.Entries == nil {
		return nil, contracts.Reject(contracts.CodeUnknown, "cannot verify the complete exact Git tree for the draft")
	}
	return *tree.Entries, nil
}

func stagedChildTree(entries []stagedTreeEntry, expected, commit string) (string, error) {
	var sha string
	for _, entry := range entries {
		if !strings.EqualFold(entry.Path, expected) {
			continue
		}
		if sha != "" || entry.Path != expected || entry.Type != "tree" || entry.Mode != "040000" || !entry.validFor(commit) {
			return "", contracts.Reject(contracts.CodeConflict, "unexpected Git tree entry for "+expected)
		}
		sha = entry.SHA
	}
	if sha == "" {
		return "", contracts.Reject(contracts.CodeConflict, "missing Git tree for "+expected)
	}
	return sha, nil
}

type stagedGitCommit struct {
	stagedGitObject
	Tree    stagedGitObject   `json:"tree"`
	Parents []stagedGitObject `json:"parents"`
}

func readStagedCommit(ctx context.Context, requests *probe, root, commit string) (stagedGitCommit, error) {
	var gitCommit stagedGitCommit
	if _, reason := requests.get(ctx, root+"/git/commits/"+commit, &gitCommit); reason != "" ||
		gitCommit.SHA != commit || !gitCommit.Tree.validFor(commit) {
		return gitCommit, contracts.Reject(contracts.CodeUnknown, "cannot verify the exact commit and its Git tree")
	}
	return gitCommit, nil
}

func checkStagedWorkflow(ctx context.Context, requests *probe, root, commit, parent string, checked map[string]bool) error {
	gitCommit, err := readStagedCommit(ctx, requests, root, commit)
	if err != nil {
		return err
	}
	if parent != "" && (len(gitCommit.Parents) != 1 || gitCommit.Parents[0].SHA != parent) {
		return contracts.Reject(contracts.CodeConflict, "staged commit does not directly descend from its reviewed parent")
	}
	rootEntries, err := readStagedTree(ctx, requests, root, gitCommit.Tree.SHA)
	if err != nil {
		return err
	}
	githubTree, err := stagedChildTree(rootEntries, ".github", commit)
	if err != nil || checked[githubTree] {
		return err
	}
	githubEntries, err := readStagedTree(ctx, requests, root, githubTree)
	if err != nil {
		return err
	}
	workflowsTree, err := stagedChildTree(githubEntries, "workflows", commit)
	if err != nil {
		return err
	}
	entries, err := readStagedTree(ctx, requests, root, workflowsTree)
	if err != nil {
		return err
	}
	if len(entries) != 1 || entries[0].Path != fixtureWorkflowName || entries[0].Mode != "100644" ||
		entries[0].Type != "blob" || !entries[0].validFor(commit) {
		return contracts.Reject(contracts.CodeConflict, "draft target must use the reviewed file as its sole workflow")
	}
	var blob struct {
		stagedGitObject
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if _, reason := requests.get(ctx, root+"/git/blobs/"+entries[0].SHA, &blob); reason != "" ||
		blob.SHA != entries[0].SHA || blob.Encoding != "base64" {
		return contracts.Reject(contracts.CodeUnknown, "cannot verify the exact workflow blob")
	}
	workflow, err := base64.StdEncoding.DecodeString(blob.Content)
	if err != nil || contracts.SHA256(workflow) != fixtureWorkflowSHA256 {
		return contracts.Reject(contracts.CodeConflict, "draft workflow differs from the reviewed bytes")
	}
	checked[githubTree] = true
	return nil
}

// InspectStagedBranch verifies public facts for an existing branch. The read
// window is local to this inspection and never changes the approved intent.
func InspectStagedBranch(ctx context.Context, e contracts.Enrollment, intent DraftIntent, app AppInstallationTarget) (BranchPushObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return inspectStagedBranch(ctx, e, intent, app, client, apiOrigin, time.Now)
}

func inspectStagedBranch(ctx context.Context, e contracts.Enrollment, intent DraftIntent, app AppInstallationTarget, client *http.Client, origin string, now func() time.Time) (BranchPushObservation, error) {
	if app.SchemaVersion != contracts.Version || app.AppID == 0 || app.InstallationID == 0 || app.AccountID == 0 {
		return BranchPushObservation{}, contracts.Reject(contracts.CodeInvalid, "staged branch requires reviewed installation pins")
	}
	original := intent.Target
	started := now().UTC()
	deadline := started.Add(timeout)
	if deadline.After(e.ExpiresAt) {
		deadline = e.ExpiresAt
	}
	ctx, cancel := context.WithTimeout(ctx, deadline.Sub(started))
	defer cancel()
	intent.Target.Deadline = deadline
	if err := verifyStagedDraft(ctx, e, intent, client, origin, now); err != nil {
		return BranchPushObservation{}, err
	}
	// Check the account and both mutable refs again after reading the workflow.
	return observeBranchPush(ctx, e, original, app, client, origin, now)
}
