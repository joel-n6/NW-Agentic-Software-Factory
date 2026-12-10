package github

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestMergeProtectionChecksLiveRulesAndExactProducers(t *testing.T) {
	profiles := contracts.ReviewProfiles{
		Code:     contracts.ReviewCheck{Name: "Codex review", AppID: 410},
		Security: contracts.ReviewCheck{Name: "Codex security review", AppID: 411},
	}
	target := contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 9007199254740993}
	for _, test := range []struct {
		name, reason string
	}{
		{"configured", ""},
		{"solo", "required_approval_missing"},
		{"same-author-last-push", "last_push_approval_missing"},
		{"wrong-producer", "pinned_security_review_check_missing_or_conflicting"},
		{"any-producer", "pinned_security_review_check_missing_or_conflicting"},
		{"loose-checks", "up_to_date_checks_missing"},
		{"method", "configured_merge_method_disallowed"},
		{"missing-ruleset-id", "rule_provenance_unconfirmed"},
		{"changing-rules", "protected_branch_changed_during_readback"},
		{"moving-tip", "protected_branch_changed_during_readback"},
		{"pagination", "branch_rules_unconfirmed"},
		{"no-profile", "review_check_producers_not_configured"},
	} {
		t.Run(test.name, func(t *testing.T) {
			var ruleReads, branchReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Error("public preflight requested privileges or attempted a write")
				}
				var data any
				switch r.URL.Path {
				case testRepo:
					data = map[string]any{"id": target.ID, "full_name": "fixture/example", "default_branch": "main",
						"private": false, "archived": false, "disabled": false, "visibility": "public"}
				case testRepo + "/branches/main":
					sha := headSHA
					if branchReads.Add(1) > 1 && test.name == "moving-tip" {
						sha = newSHA
					}
					data = map[string]any{"name": "main", "protected": true, "commit": map[string]any{"sha": sha}}
				case testRepo + "/rules/branches/main":
					read := ruleReads.Add(1)
					if test.name == "pagination" {
						w.Header().Set("Link", "<untrusted>; rel=\"next\"")
					}
					approvals, ruleset := 1, 810
					if test.name == "solo" || test.name == "changing-rules" && read > 1 {
						approvals = 0
					}
					if test.name == "missing-ruleset-id" {
						ruleset = 0
					}
					methods := []string{"squash", "merge"}
					if test.name == "method" {
						methods = []string{"rebase"}
					}
					rule := func(kind string, params map[string]any) map[string]any {
						return map[string]any{"type": kind, "ruleset_id": ruleset, "parameters": params}
					}
					checks := []map[string]any{
						{"context": profiles.Code.Name, "integration_id": profiles.Code.AppID},
						{"context": profiles.Security.Name, "integration_id": profiles.Security.AppID},
					}
					if test.name == "wrong-producer" {
						checks = append(checks, map[string]any{"context": profiles.Security.Name, "integration_id": 15368})
					}
					if test.name == "any-producer" {
						checks[1]["integration_id"] = -1
					}
					data = []any{rule("deletion", nil), rule("non_fast_forward", nil), rule("pull_request", map[string]any{
						"required_approving_review_count": approvals, "dismiss_stale_reviews_on_push": true,
						"require_last_push_approval": test.name != "same-author-last-push", "required_review_thread_resolution": true,
						"allowed_merge_methods": methods,
					}), rule("required_status_checks", map[string]any{"strict_required_status_checks_policy": test.name != "loose-checks",
						"required_status_checks": checks})}
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			t.Cleanup(server.Close)
			configured := profiles
			if test.name == "no-profile" {
				configured = contracts.ReviewProfiles{}
			}
			out, err := observeMergeProtection(t.Context(), &probe{client: server.Client(), origin: server.URL},
				target, "main", "squash", configured, MergeOwnerReadback{}, nil, func() time.Time { return observedTime })
			if err != nil || out.BypassVerification != "owner_readback_required" {
				t.Fatalf("unexpected preflight: %+v %v", out, err)
			}
			if test.reason == "" {
				if out.State != "rules_observed" || !out.PinnedCodeReview || !out.PinnedSecurity ||
					out.RequiredApprovals != 1 || len(out.Reasons) != 0 || !slices.Equal(out.RulesetIDs, []uint64{810}) {
					t.Fatalf("complete public rules were not observed: %+v", out)
				}
			} else if out.State != "hold" || !slices.Contains(out.Reasons, test.reason) {
				t.Fatalf("unsafe or missing rules passed: %+v", out)
			}
		})
	}
}
