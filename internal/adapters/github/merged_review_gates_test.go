package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestMergedReviewGatesUseExactHeadAndPreMergeEvidence(t *testing.T) {
	for _, tc := range []struct {
		name, securityCompletion, state, reason string
	}{
		{"both completed before merge", "2026-12-02T11:57:00Z", "reviews_passed", ""},
		{"re-review completed after merge", "2026-12-02T11:59:00Z", "hold", "review_completed_after_merge"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, pr := inputs(t)
			target := contracts.MergedReviewTarget{
				Scope: e.Scope, Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Branch: pr.BaseBranch, Revision: newSHA, HeadSHA: pr.HeadSHA, PullID: pr.DraftID, PullNumber: pr.DraftNumber,
				MergedAt: observedTime.Add(-2 * time.Minute), Profiles: contracts.ReviewProfiles{
					Code: ReviewCheck{Name: "Code review", AppID: 20}, Security: ReviewCheck{Name: "Security review", AppID: 21},
				},
			}
			body := strings.NewReplacer(`"merged":false`, `"merged":true`,
				`"state":"open"`, `"state":"closed","merged_at":"2026-12-02T11:58:00Z"`,
				`"id":9007199254740993}`, `"id":9007199254740993,"full_name":"fixture/example"}`).Replace(wirePR())
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/pulls/3":
					fmt.Fprint(w, body)
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":2}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					pin := target.Profiles.Code
					id, completedAt := uint64(1), "2026-12-02T11:57:00Z"
					if r.URL.Query().Get("check_name") == target.Profiles.Security.Name {
						pin, id, completedAt = target.Profiles.Security, 2, tc.securityCompletion
					}
					run := wireCheck(id, pin.AppID, "completed", "success", fmt.Sprintf("%q", completedAt), body)
					fmt.Fprint(w, checks(1, strings.Replace(run, "review / build", pin.Name, 1)))
				default:
					t.Errorf("unexpected read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			out, err := observeMergedReviewGates(t.Context(), p, target, func() time.Time { return observedTime }, "", "", nil)
			raw, marshalErr := json.Marshal(out)
			if marshalErr != nil || strings.Contains(string(raw), `"code_required"`) || strings.Contains(string(raw), `"security_required"`) {
				t.Fatal("historical status invented rule evidence")
			}

			if err != nil || out.State != tc.state || out.IntegrationSHA != newSHA || out.HeadSHA != headSHA ||
				out.Code.State != "check_succeeded" || tc.reason != "" && out.Security.Reason != tc.reason {
				t.Fatalf("unexpected retained review status: %+v, %v", out, err)
			}
		})
	}
}

func TestSoloMergedCheckAttribution(t *testing.T) {
	digest := contracts.SHA256([]byte("signed owner decision"))
	for _, tc := range []string{"match", "mixed", "mixed simultaneous", "legacy", "legacy mismatch", "no binding", "other decision", "wrong role", "missing field", "different pull", "late", "wrong base", "changed merge", "wrong app", "failed"} {
		t.Run(tc, func(t *testing.T) {
			e, pr := inputs(t)
			target := contracts.MergedReviewTarget{Scope: e.Scope, Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}, Branch: pr.BaseBranch, Revision: newSHA, HeadSHA: pr.HeadSHA, PullID: pr.DraftID, PullNumber: pr.DraftNumber, MergedAt: observedTime.Add(-2 * time.Minute), Profiles: contracts.ReviewProfiles{Solo: true, Code: ReviewCheck{Name: "Code review", AppID: 20}, Security: ReviewCheck{Name: "Security review", AppID: 20}}}
			body := strings.NewReplacer(`"merged":false`, `"merged":true,"merge_commit_sha":"`+newSHA+`"`, `"state":"open"`, `"state":"closed","merged_at":"2026-12-02T11:58:00Z"`, `"id":9007199254740993}`, `"id":9007199254740993,"full_name":"fixture/example"}`).Replace(wirePR())
			var legacy readMergeOwnerAPI
			if strings.HasPrefix(tc, "legacy") {
				original := body
				body = strings.Replace(body, newSHA, "", 1)
				legacy = func(_ context.Context, path string, out any) bool {
					if tc == "legacy mismatch" {
						original = strings.Replace(original, headSHA, baseSHA, 1)
					}
					return path == testRepo+"/pulls/3" && json.Unmarshal([]byte(original), out) == nil
				}
			}
			reads := 0
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example"}`)
				case testRepo + "/pulls/3":
					reads++
					if tc == "changed merge" && reads == 2 {
						fmt.Fprint(w, strings.Replace(body, newSHA, headSHA, 1))
						return
					}
					fmt.Fprint(w, body)
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":1}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					name := r.URL.Query().Get("check_name")
					role := map[string]string{"Code review": "code", "Security review": "security", contracts.SoloCheckName: "policy"}[name]
					id := map[string]uint64{"code": 1, "security": 2, "policy": 3}[role]
					app, conclusion, completed, assoc := uint64(20), "success", `"2026-12-02T11:57:00Z"`, ""
					if role == "security" {
						switch tc {
						case "mixed", "mixed simultaneous":
							assoc = body
							if tc == "mixed simultaneous" {
								completed = `"2026-12-02T11:58:00Z"`
							}
						case "different pull":
							assoc = strings.Replace(body, `"number":3`, `"number":4`, 1)
						case "wrong role":
							role = "code"
						case "late":
							completed = `"2026-12-02T11:59:00Z"`
						case "wrong app":
							app = 21
						case "failed":
							conclusion = "failure"
						}
					}
					run := wireCheck(id, app, "completed", conclusion, completed, assoc)
					run = strings.Replace(run, `"name":"review / build"`, fmt.Sprintf(`"name":%q,"external_id":%q`, name, "nwaf-review-"+role+"-"+digest), 1)
					if tc == "missing field" {
						run = strings.Replace(run, `,"pull_requests":[]`, "", 1)
					}
					fmt.Fprint(w, checks(1, run))
				default:
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			base, pin := baseSHA, digest
			switch tc {
			case "no binding":
				pin = ""
			case "other decision":
				pin = contracts.SHA256([]byte("another decision"))
			case "wrong base":
				base = headSHA
			}
			report, err := observeMergedReviewGates(t.Context(), &probe{client: server.Client(), origin: server.URL}, target, func() time.Time { return observedTime }, base, pin, legacy)
			if err != nil || (report.State == "reviews_passed") != (tc == "match" || tc == "mixed" || tc == "legacy") {
				t.Fatalf("%+v %v", report, err)
			}
		})
	}
}
