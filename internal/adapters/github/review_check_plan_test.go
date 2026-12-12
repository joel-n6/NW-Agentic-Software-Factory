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

func TestReviewCheckPlanProjectsOnlyPublicOutcomeAndPinnedRules(t *testing.T) {
	e, pr := inputs(t)
	repo := contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}
	pull := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}
	profiles := contracts.ReviewProfiles{
		Code:     contracts.ReviewCheck{AppID: 20, Name: "Factory code review"},
		Security: contracts.ReviewCheck{AppID: 20, Name: "Factory security review"},
	}
	for _, tc := range []struct {
		name, rules, codeRule, securityRule string
	}{
		{"strict check app pins", `[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,
			"required_status_checks":[{"context":"Factory code review","integration_id":20},{"context":"Factory security review","integration_id":20}]}}]`,
			"required_with_current_branch", "required_with_current_branch"},
		{"missing and foreign rules", `[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":true,
			"required_status_checks":[{"context":"Factory security review","integration_id":21}]}}]`,
			"not_required", "unconfirmed_producer"},
		{"unpinned producer", `[{"type":"required_status_checks","parameters":{"strict_required_status_checks_policy":false,
			"required_status_checks":[{"context":"Factory code review"},{"context":"Factory security review","integration_id":20}]}}]`,
			"unconfirmed_producer", "required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != "" || r.URL.Path != testRepo+"/rules/branches/main" {
					t.Errorf("unexpected preview transport: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				fmt.Fprint(w, tc.rules)
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			plan, err := previewReviewChecks(t.Context(), p, repo, pull, "main", profiles,
				contracts.SHA256([]byte("verified statement")), "accepted", "changes_required")
			if err != nil || plan.State != "preview" || plan.Code.Rule != tc.codeRule || plan.Security.Rule != tc.securityRule ||
				plan.Code.Payload.Conclusion != "success" || plan.Security.Payload.Conclusion != "failure" ||
				plan.Code.Payload.Head != pull.Head || plan.Security.Payload.Head != pull.Head ||
				plan.Code.Payload.ExternalID == plan.Security.Payload.ExternalID {
				t.Fatalf("unexpected check preview: %+v, %v", plan, err)
			}
			raw, err := json.Marshal(plan)
			if err != nil || strings.Contains(string(raw), "verified statement") ||
				strings.Contains(string(raw), "notes_sha256") || strings.Contains(string(raw), "principal") {
				t.Fatal("preview included private statement fields")
			}
		})
	}
}
