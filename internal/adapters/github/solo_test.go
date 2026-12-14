package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestSoloAuthor(t *testing.T) {
	owner := contracts.GitHubReviewer{ID: 21, Login: "maintainer"}
	for _, tc := range []struct {
		account appAccount
		own, ok bool
	}{
		{appAccount{21, "Maintainer", "User"}, true, true},
		{appAccount{22, "publisher[bot]", "Bot"}, false, true},
		{appAccount{22, "maintainer", "User"}, false, false},
		{appAccount{21, "maintainer", "Bot"}, false, false},
		{appAccount{}, false, false},
	} {
		own, err := soloAuthor(tc.account, owner)
		if own != tc.own || (err == nil) != tc.ok {
			t.Fatalf("author %+v: %v %v", tc.account, own, err)
		}
	}
}

func TestSoloProtectionAndPreview(t *testing.T) {
	e, pr := inputs(t)
	repo := contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}
	pull := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}
	profiles := contracts.ReviewProfiles{Solo: true, Code: ReviewCheck{AppID: 20, Name: "Code"}, Security: ReviewCheck{AppID: 20, Name: "Security"}}
	const baseline = `[{"type":"deletion","ruleset_id":1},{"type":"non_fast_forward","ruleset_id":1},
 {"type":"pull_request","ruleset_id":1,"parameters":{"required_approving_review_count":0,"dismiss_stale_reviews_on_push":true,"require_last_push_approval":false,"required_review_thread_resolution":true,"allowed_merge_methods":["squash"]}},
 {"type":"required_status_checks","ruleset_id":1,"parameters":{"strict_required_status_checks_policy":true,
 "required_status_checks":[{"context":"Code","integration_id":20},{"context":"Security","integration_id":20},{"context":"Factory Review Policy","integration_id":20}]}}]`
	for _, tc := range []struct{ name, from, to string }{
		{"valid", "", ""}, {"missing", "Factory Review Policy", "Other"}, {"wrong producer", `Policy","integration_id":20`, `Policy","integration_id":21`}, {"missing security", "Security", "Missing"}, {"loose", "policy\":true", "policy\":false"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(baseline, tc.from, tc.to, 1)
			var rules []mergeProtectionRule
			if err := json.Unmarshal([]byte(raw), &rules); err != nil {
				t.Fatal(err)
			}
			var out MergeProtectionObservation
			summarizeMergeProtection(&out, rules, "squash", profiles)
			if (out.State == "rules_observed") != (tc.name == "valid") {
				t.Fatal(out)
			}
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, raw) }))
			defer srv.Close()
			plan, err := previewReviewChecks(t.Context(), &probe{client: srv.Client(), origin: srv.URL}, repo, pull, "main", profiles, contracts.SHA256([]byte("statement")), "accepted", "accepted")
			if tc.name == "valid" {
				if err != nil || plan.Policy == nil || plan.Policy.Payload.Conclusion != "success" || plan.Policy.Producer.Name != contracts.SoloCheckName {
					t.Fatal(plan, err)
				}
			} else if err == nil {
				t.Fatal("accepted invalid check bindings")
			}
		})
	}
}

func TestSoloRequiresSameStatement(t *testing.T) {
	d := contracts.SHA256([]byte("signed"))
	report := ReviewGateReport{Code: ReviewGateResult{externalID: "nwaf-review-code-" + d}, Security: ReviewGateResult{externalID: "nwaf-review-security-" + d}}
	report.enableSolo()
	if report.soloPassed() {
		t.Fatal("no policy check")
	}
	report.SoloPolicy.State = "check_succeeded"
	report.SoloPolicy.externalID = "nwaf-review-policy-" + d
	if !report.soloPassed() {
		t.Fatal("matching signed evidence")
	}
	report.Security.externalID = "nwaf-review-security-" + contracts.SHA256([]byte("other"))
	if report.soloPassed() {
		t.Fatal("mixed decisions")
	}
}
