package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

const (
	preflightRepo      = `{"id":9007199254740993,"full_name":"fixture/example","archived":false,"disabled":false,"visibility":"public"}`
	preflightRules     = `[{"type":"pull_request","parameters":{"required_approving_review_count":0}},{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"review / build","integration_id":20}]}}]`
	preflightPolicy    = `{"enabled":true,"allowed_actions":"selected"}`
	preflightWorkflow  = `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":false}`
	preflightNoRunners = `{"total_count":0,"runners":[]}`
)

func wireRef(name, sha string) string {
	return fmt.Sprintf(`{"ref":%q,"object":{"type":"commit","sha":%q}}`, "refs/heads/"+name, sha)
}

func TestPreflightReportsObservedFactsButNeverAuthorizesPublication(t *testing.T) {
	path := testRepo + "/actions/permissions"
	targetRef := testRepo + "/git/matching-refs/heads/fixture/change"
	runnerList := testRepo + "/actions/runners?per_page=1"
	cases := []struct {
		name, endpoint, body        string
		status                      int
		state, reason, candidateRef string
		requests                    int
	}{
		{"public settings not visible", path, `{}`, 403, "unconfirmed", "actions_permissions_access_or_rate_limit", "exact_ref_not_listed", 5},
		{"private runner settings hidden", runnerList, `{}`, 404, "unconfirmed", "repository_runners_resource_unavailable", "exact_ref_not_listed", 7},
		{"readable facts still need review", "", "", 0, "unconfirmed", "effective_push_and_pull_request_execution_requires_review", "exact_ref_not_listed", 8},
		{"unrecognized case alias", path, `{"Enabled":false}`, 0, "unconfirmed", "actions_permissions_incomplete", "exact_ref_not_listed", 5},
		{"conflicting duplicate key", path, `{"enabled":false,"enabled":true}`, 0, "unconfirmed", "actions_permissions_response_unconfirmed", "exact_ref_not_listed", 5},
		{"disabled Actions", path, `{"enabled":false}`, 0, "unconfirmed", "repository_actions_disabled", "exact_ref_not_listed", 5},
		{"workflow token can write", path + "/workflow", `{"default_workflow_permissions":"write","can_approve_pull_request_reviews":false}`, 0, "unconfirmed", "privileged_default_workflow_permissions", "exact_ref_not_listed", 6},
		{"workflow can approve", path + "/workflow", `{"default_workflow_permissions":"read","can_approve_pull_request_reviews":true}`, 0, "unconfirmed", "privileged_default_workflow_permissions", "exact_ref_not_listed", 6},
		{"self hosted runner reported", runnerList, `{"total_count":1,"runners":[{"id":1}]}`, 0, "unconfirmed", "repository_self_hosted_runner_present", "exact_ref_not_listed", 7},
		{"runner inventory incomplete", runnerList, `{"total_count":0}`, 0, "unconfirmed", "repository_runner_inventory_incomplete", "exact_ref_not_listed", 7},
		{"exact candidate already exists", targetRef, "[" + wireRef("fixture/change", headSHA) + "]", 0, "reconcile", "candidate_branch_already_exists", "matching_revision", 3},
		{"foreign candidate already exists", targetRef, "[" + wireRef("fixture/change", newSHA) + "]", 0, "blocked", "candidate_branch_changed", "different_revision", 3},
		{"ref visibility unavailable", targetRef, `{}`, 404, "unconfirmed", "candidate_ref_resource_unavailable", "", 3},
		{"prefix collision", targetRef, "[" + wireRef("fixture/change/owned", newSHA) + "]", 0, "blocked", "candidate_branch_has_descendants", "", 3},
		{"base changed", testRepo + "/git/ref/heads/main", wireRef("main", newSHA), 0, "blocked", "enrolled_base_changed", "", 2},
		{"repository changed", testRepo, `{"id":1,"full_name":"fixture/example","archived":false,"disabled":false,"visibility":"public"}`, 0, "blocked", "repository_identity_changed", "", 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			e, target := inputs(t)
			target.DraftID, target.DraftNumber = 0, 0
			responses := map[string]string{
				testRepo: preflightRepo, testRepo + "/git/ref/heads/main": wireRef("main", baseSHA),
				testRepo + "/rules/branches/main?per_page=100": preflightRules,
				targetRef: "[]", path: preflightPolicy, path + "/workflow": preflightWorkflow, runnerList: preflightNoRunners,
			}
			calls := 0
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls++
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" ||
					r.Header.Get("X-GitHub-Api-Version") != apiVersion {
					t.Errorf("preflight request unexpectedly used credentials or mutation")
				}
				body, ok := responses[r.RequestURI]
				if !ok {
					t.Errorf("unexpected request path: %s", r.RequestURI)
					http.NotFound(w, r)
					return
				}
				if r.RequestURI == tc.endpoint {
					body = tc.body
					if tc.status != 0 {
						w.WriteHeader(tc.status)
					}
				}
				fmt.Fprint(w, body)
			}))
			defer s.Close()
			result, err := preflight(t.Context(), e, target, s.Client(), s.URL, func() time.Time { return observedTime })
			if err != nil || result.State != tc.state || result.Reason != tc.reason || result.CandidateRef != tc.candidateRef ||
				result.APIRequests != tc.requests || calls != tc.requests {
				t.Fatalf("unexpected preflight: %+v, error %v, requests %d", result, err, calls)
			}
			if tc.state == "unconfirmed" && tc.candidateRef == "exact_ref_not_listed" {
				rules := result.BaseRulesets
				if rules == nil || rules.PullRequestRule == nil || !*rules.PullRequestRule ||
					rules.MaxRequiredApprovalCount == nil || *rules.MaxRequiredApprovalCount != 0 ||
					rules.PinnedCheckRequired == nil || !*rules.PinnedCheckRequired {
					t.Fatalf("base ruleset facts missing: %+v", rules)
				}
			}
			if tc.endpoint == "" && (result.ActionsEnabled == nil || !*result.ActionsEnabled ||
				result.RepositoryRunnerCount == nil || *result.RepositoryRunnerCount != 0 ||
				result.DefaultTokenPermissions != "read" || result.ActionsCanApprove == nil || *result.ActionsCanApprove) {
				t.Fatalf("known facts were lost: %+v", result)
			}
		})
	}
}

func TestPreflightDeniesWrongScopeExpiredOrExistingDraftWithoutRequests(t *testing.T) {
	e, existing := inputs(t)
	future := func() time.Time { return observedTime }
	if _, err := preflight(t.Context(), e, existing, nil, "", future); err == nil {
		t.Fatal("existing draft accepted by first-publish preflight")
	}
	target := existing
	target.DraftID, target.DraftNumber = 0, 0
	target.Scope.ProjectID = "another-project"
	if _, err := preflight(t.Context(), e, target, nil, "", future); err == nil {
		t.Fatal("foreign scope accepted")
	}
	target.Scope = e.Scope
	if _, err := preflight(t.Context(), e, target, nil, "", func() time.Time { return e.IssuedAt.Add(-time.Second) }); err == nil {
		t.Fatal("future enrollment accepted")
	}
	out, err := preflight(t.Context(), e, target, nil, "", func() time.Time { return target.Deadline })
	if err != nil || out.State != "timed_out" || out.APIRequests != 0 {
		t.Fatalf("expired preflight made a request: %+v %v", out, err)
	}
}

func TestBaseRulesetsSummarizesOnlyCompleteActiveRules(t *testing.T) {
	_, target := inputs(t)
	target.BaseBranch = "release/example"
	const counts = `[{"type":"pull_request","parameters":{"required_approving_review_count":2}},{"type":"pull_request","parameters":{"required_approving_review_count":1}},{"type":"deletion"}]`
	const unpinned = `[{"type":"required_status_checks","parameters":{"required_status_checks":[{"context":"review / build","integration_id":21},{"context":"review / build","integration_id":null},{"context":"different","integration_id":20}]}}]`
	for _, tc := range []struct {
		name, response, why  string
		status               int
		paged, hasPR, pinned bool
		count                int // -1 means absent
	}{
		{"multiple rulesets", counts, "", 200, false, true, false, 2},
		{"check from enrolled app", preflightRules, "", 200, false, true, true, 0},
		{"no exact producer", unpinned, "", 200, false, false, false, -1},
		{"no active rulesets", "[]", "", 200, false, false, false, -1},
		{"incomplete pages", preflightRules, "incomplete_rule_inventory", 200, true, false, false, -1},
		{"no list", "null", "incomplete_rule_inventory", 200, false, false, false, -1},
		{"missing count", `[{"type":"pull_request","parameters":{}}]`, "incomplete_rule_inventory", 200, false, false, false, -1},
		{"missing checks", `[{"type":"required_status_checks","parameters":{}}]`, "incomplete_rule_inventory", 200, false, false, false, -1},
		{"access denied", "{}", "access_or_rate_limit", 403, false, false, false, -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.RequestURI != testRepo+"/rules/branches/release%2Fexample?per_page=100" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Errorf("unexpected rules request: %s %s", r.Method, r.RequestURI)
				}
				if tc.paged {
					w.Header().Set("Link", `<https://api.github.com/next>; rel="next"`)
				}
				w.WriteHeader(tc.status)
				fmt.Fprint(w, tc.response)
			}))
			defer s.Close()
			p := probe{client: s.Client(), origin: s.URL}
			facts := readBaseRulesets(t.Context(), &p, testRepo, target)
			if p.count != 1 || facts.Unavailable != tc.why {
				t.Fatalf("unexpected rules observation: %+v, requests %d", facts, p.count)
			}
			if tc.why != "" {
				if facts.PullRequestRule != nil || facts.PinnedCheckRequired != nil || facts.MaxRequiredApprovalCount != nil {
					t.Fatal("partial inventory produced an enforcement claim")
				}
				return
			}
			if facts.PullRequestRule == nil || *facts.PullRequestRule != tc.hasPR ||
				facts.PinnedCheckRequired == nil || *facts.PinnedCheckRequired != tc.pinned ||
				(facts.MaxRequiredApprovalCount != nil) != (tc.count >= 0) ||
				(facts.MaxRequiredApprovalCount != nil && *facts.MaxRequiredApprovalCount != tc.count) {
				t.Fatalf("wrong base rule facts: %+v", facts)
			}
		})
	}
}
