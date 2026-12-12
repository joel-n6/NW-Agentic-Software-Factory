package github

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleaseSourceObservesCurrentProtectedMerge(t *testing.T) {
	for _, tc := range []struct {
		name, branchTipAfter, rule, merge, reason string
	}{
		{"exact source", headSHA, "squash", headSHA, ""},
		{"current schema omits merge commit", headSHA, "squash", "", ""},
		{"advanced branch", newSHA, "squash", headSHA, "protected_tip_changed"},
		{"disallowed integration method", headSHA, "merge", headSHA, "integration_strategy_not_confirmed"},
		{"wrong merge object", headSHA, "squash", newSHA, "exact_protected_merge_unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 9007199254740993}
			branchReads := 0
			pull := func(sha string) string {
				return fmt.Sprintf(`{"id":48,"number":3,"merged":true,"state":"closed","merge_commit_sha":%q,
					"merged_at":"2026-12-01T23:10:00Z","base":{"ref":"main","repo":{"id":9007199254740993,"full_name":"fixture/example"}},
					"head":{"sha":%q}}`, sha, baseSHA)
			}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example","default_branch":"main",
						"archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/main":
					branchReads++
					sha := headSHA
					if branchReads > 1 {
						sha = tc.branchTipAfter
					}
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, sha)
				case testRepo + "/rules/branches/main":
					fmt.Fprintf(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":[%q]}}]`, tc.rule)
				case testRepo + "/commits/" + headSHA + "/pulls":
					sha := headSHA
					if tc.merge == "" {
						sha = ""
					}
					fmt.Fprint(w, "["+pull(sha)+"]")
				case testRepo + "/pulls/3":
					fmt.Fprint(w, pull(tc.merge))
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			p := &probe{client: s.Client(), origin: s.URL}
			out, err := observeReleaseSource(t.Context(), p, repo, "main", "squash", func() time.Time { return observedTime })
			if err != nil || out.Reason != tc.reason {
				t.Fatalf("unexpected observation: %+v, %v", out, err)
			}
			if tc.reason == "" && (out.State != "source_observed" || out.Revision != headSHA || out.PullHead != baseSHA ||
				out.PullNumber != 3 || out.MergedAt == nil || out.Repository != repo) {
				t.Fatalf("observation lost exact merge evidence: %+v", out)
			}
			if tc.reason != "" && (out.State != "hold" || out.Revision != "") {
				t.Fatalf("unconfirmed source was proposed: %+v", out)
			}
		})
	}
}
