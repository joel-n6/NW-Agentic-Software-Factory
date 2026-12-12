package github

import (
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
			out, err := observeMergedReviewGates(t.Context(), p, target, func() time.Time { return observedTime })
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
