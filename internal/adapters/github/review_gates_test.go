package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewGateReadbackRequiresTwoExactAttributedPasses(t *testing.T) {
	for _, c := range []struct {
		name, security, report, code, expectedSecurity string
		staleHead                                      bool
	}{
		{"security rule missing", "unpinned", "hold", "check_succeeded", "check_succeeded", false},
		{"open draft", "draft", "hold", "check_succeeded", "check_succeeded", false},
		{"both pass", "success", "reviews_passed", "check_succeeded", "check_succeeded", false},
		{"security failed", "failure", "hold", "check_succeeded", "check_failed", false},
		{"security skipped", "skipped", "hold", "check_succeeded", "inconclusive", false},
		{"untrusted security producer", "foreign", "hold", "check_succeeded", "missing", false},
		{"old security revision", "old", "hold", "check_succeeded", "unconfirmed", false},
		{"code rerun on same revision", "rerun", "hold", "unconfirmed", "check_succeeded", false},
		{"new push during lookup", "success", "hold", "unconfirmed", "unconfirmed", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			e, pr := inputs(t)
			pr.CheckName, pr.CheckAppID = "", 0
			target := ReviewGateTarget{SchemaVersion: e.SchemaVersion, Pull: pr,
				Code: ReviewCheck{AppID: 20, Name: "Review code"}, Security: ReviewCheck{AppID: 21, Name: "Review security"}}
			reads, codeReads := 0, 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/rules/branches/main":
					app := 21
					if c.security == "unpinned" {
						app = 99
					}
					fmt.Fprintf(w, `[{"type":"pull_request","ruleset_id":1,"parameters":{
						"required_approving_review_count":0,"dismiss_stale_reviews_on_push":false,
						"require_last_push_approval":false,"required_review_thread_resolution":true,
						"allowed_merge_methods":["squash"]}},
						{"type":"required_status_checks","ruleset_id":1,"parameters":{
						"strict_required_status_checks_policy":true,"required_status_checks":[
						{"context":"Review code","integration_id":20},{"context":"Review security","integration_id":%d}]}}]`, app)
				case testRepo + "/pulls/3":
					reads++
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					if c.security == "draft" {
						body = wirePR()
					}
					if reads > 1 && c.staleHead {
						body = strings.ReplaceAll(body, headSHA, newSHA)
					}
					fmt.Fprint(w, body)
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":2}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					name := r.URL.Query().Get("check_name")
					id, app, conclusion := uint64(1), target.Code.AppID, "success"
					if name == target.Security.Name {
						id, app, conclusion = 2, target.Security.AppID, c.security
						switch c.security {
						case "foreign":
							app, conclusion = 22, "success"
						case "old", "rerun", "unpinned", "draft":
							conclusion = "success"
						}
					} else {
						codeReads++
						if c.security == "rerun" && codeReads == 2 {
							id, conclusion = 3, "failure"
						}
					}
					run := wireCheck(id, app, "completed", conclusion, `"2026-12-02T11:59:00Z"`, wirePR())
					role := "code"
					if name == target.Security.Name {
						role = "security"
					}
					run = strings.Replace(run, `"name":"review / build"`, `"name":"`+name+`","external_id":"nwaf-review-`+role+"-"+strings.Repeat("d", 64)+`"`, 1)
					if name == target.Security.Name && c.security == "old" {
						run = strings.Replace(run, headSHA, newSHA, 1)
					}
					fmt.Fprint(w, checks(1, run))
				default:
					t.Errorf("unexpected review read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			out, err := observeReviewGates(t.Context(), e, target, p, func() time.Time { return observedTime })
			if err != nil || out.State != c.report || out.Code.State != c.code || out.Security.State != c.expectedSecurity {
				t.Fatalf("unexpected review report: %+v, %v", out, err)
			}
			if c.security == "draft" && out.Reason != "pull_request_draft" {
				t.Fatalf("draft report: %+v", out)
			}
			if c.report == "reviews_passed" {
				id := contracts.ReviewPullIdentity{Scope: pr.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Head: pr.HeadSHA, Base: pr.BaseSHA}
				if !out.MatchesDisposition(id, strings.Repeat("d", 64)) || out.MatchesDisposition(id, strings.Repeat("c", 64)) {
					t.Fatal("review results were not bound to the signed dispositions")
				}
				repo := contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}
				settings, err := observeOpenReviews(t.Context(), p, pr.Scope, repo, pr.BaseBranch, pr.DraftNumber,
					contracts.ReviewProfiles{Code: target.Code, Security: target.Security}, "")
				if err != nil || !settings.MatchesDisposition(id, strings.Repeat("d", 64)) {
					t.Fatalf("saved policy readback: %+v, %v", settings, err)
				}
			}
			if c.security == "unpinned" && (out.CodeRequired == nil || !*out.CodeRequired || out.SecurityRequired == nil || *out.SecurityRequired || out.Reason != "pinned_security_review_check_missing_or_conflicting") {
				t.Fatalf("unexpected effective policy: %+v", out)
			}
			if out.State == "reviews_passed" && (out.Code.Evidence == "" || out.Security.Evidence == "" ||
				out.Code.Evidence == out.Security.Evidence) {
				t.Fatal("the two review results have no individual attribution")
			}
			if c.staleHead && (out.Reason != "draft_head_changed" || out.Code.Check != nil || out.Security.Check != nil) {
				t.Fatal("stale evidence survived the changed head")
			}
		})
	}
}

func TestReviewGateRejectsGeneralCIAndDuplicateReviewerIdentity(t *testing.T) {
	e, pr := inputs(t)
	pr.CheckName, pr.CheckAppID = "", 0
	for _, security := range []ReviewCheck{
		{AppID: 15368, Name: "Go checks"},
		{AppID: 57789, Name: "CodeQL"},
		{AppID: 20, Name: "Review code"},
	} {
		target := ReviewGateTarget{SchemaVersion: e.SchemaVersion, Pull: pr,
			Code: ReviewCheck{AppID: 20, Name: "Review code"}, Security: security}
		if err := target.Validate(e); err == nil {
			t.Fatalf("wrong review source accepted: %+v", security)
		}
		target.Code, target.Security = target.Security, target.Code
		if err := target.Validate(e); err == nil {
			t.Fatalf("wrong code review source accepted: %+v", target.Code)
		}
	}
}

func TestReviewPolicyIndependentOfMergeStrategyAndRuleOrder(t *testing.T) {
	for _, method := range []string{"merge", "rebase"} {
		for _, checksFirst := range []bool{true, false} {
			for _, tc := range []struct {
				strict, resolve bool
				want            string
			}{
				{true, true, "required"},
				{false, true, "up_to_date_checks_missing"},
				{true, false, "review_thread_resolution_missing"},
			} {
				t.Run(fmt.Sprintf("%s/checksFirst=%t/%s", method, checksFirst, tc.want), func(t *testing.T) {
					pr := fmt.Sprintf(`{"type":"pull_request","ruleset_id":1,"parameters":{
      "required_approving_review_count":0,"dismiss_stale_reviews_on_push":false,
      "require_last_push_approval":false,"required_review_thread_resolution":%t,
      "allowed_merge_methods":[%q]}}`, tc.resolve, method)
					checks := fmt.Sprintf(`{"type":"required_status_checks","ruleset_id":2,"parameters":{
      "strict_required_status_checks_policy":%t,"required_status_checks":[
      {"context":"Review code","integration_id":20},{"context":"Review security","integration_id":21}]}}`, tc.strict)
					first, second := pr, checks
					if checksFirst {
						first, second = checks, pr
					}
					server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						fmt.Fprintf(w, "[%s,%s]", first, second)
					}))
					defer server.Close()
					var out ReviewGateReport
					out.Code.Expected = ReviewCheck{AppID: 20, Name: "Review code"}
					out.Security.Expected = ReviewCheck{AppID: 21, Name: "Review security"}
					out.observeReviewRules(t.Context(), &probe{client: server.Client(), origin: server.URL}, testRepo, "main", "")
					if out.Policy != tc.want || out.CodeRequired == nil || !*out.CodeRequired || out.SecurityRequired == nil || !*out.SecurityRequired {
						t.Fatalf("policy = %+v", out)
					}
					out.observeReviewRules(t.Context(), &probe{client: server.Client(), origin: server.URL}, testRepo, "main", "squash")
					if out.Policy != "configured_merge_method_disallowed" {
						t.Fatalf("disallowed strategy passed: %+v", out)
					}
				})
			}
		}
	}
}
