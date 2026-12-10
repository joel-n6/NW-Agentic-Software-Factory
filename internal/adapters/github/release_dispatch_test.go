package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestDispatchCandidateBuildIsScopedAndAttemptsOnlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name                          string
		broad, moved, lost, noContent bool
		expected                      string
	}{
		{"one acknowledged build", false, false, false, false, "dispatch_acknowledged"},
		{"acknowledged without run details", false, false, false, true, "dispatch_acknowledged"},
		{"ambiguous response", false, false, true, false, "dispatch_outcome_unknown"},
		{"broader permissions", true, false, false, false, "dedicated_installation_permissions_changed"},
		{"advanced main", false, true, false, false, "protected_source_changed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, pr := inputs(t)
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
			plan := CandidateBuildPlan{SchemaVersion: contracts.Version, Scope: pr.Scope, Revision: headSHA,
				Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Settings:   contracts.SHA256([]byte("settings")), Selection: contracts.SHA256([]byte("selection")),
				Cutoff: observedTime.Add(-time.Hour), Installation: pin}
			intent, err := plan.Intent()
			if err != nil {
				t.Fatal(err)
			}
			fixture := newAppFixture(pr, pin, "actions")
			fixture.repo["default_branch"] = "main"
			permissions := map[string]string{"metadata": "read", "actions": "write"}
			if tc.broad {
				permissions["contents"] = "write"
			}
			fixture.installation["permissions"] = permissions
			var posts, revocations atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case testRepo:
					data = fixture.repo
				case testRepo + "/installation":
					data = fixture.installation
				case "/app/installations/39552/access_tokens":
					var mint struct {
						Repositories []uint64          `json:"repository_ids"`
						Permissions  map[string]string `json:"permissions"`
					}
					if json.NewDecoder(r.Body).Decode(&mint) != nil || len(mint.Repositories) != 1 ||
						mint.Repositories[0] != pr.RepositoryID || len(mint.Permissions) != 1 || mint.Permissions["actions"] != "write" {
						t.Error("installation token scope changed")
					}
					w.WriteHeader(http.StatusCreated)
					data = fixture.mint
				case "/installation/repositories":
					data = fixture.inventory
				case "/installation/token":
					if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer "+testAppToken {
						t.Error("wrong token cleanup")
					}
					revocations.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case testRepo + "/actions/workflows/release-candidate.yml":
					fmt.Fprint(w, `{"id":99,"path":".github/workflows/release-candidate.yml","state":"active"}`)
				case testRepo + "/branches/main":
					sha := plan.Revision
					if tc.moved {
						sha = newSHA
					}
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, sha)
				case testRepo + "/actions/workflows/99/dispatches":
					var dispatch struct {
						Ref    string            `json:"ref"`
						Inputs map[string]string `json:"inputs"`
					}
					posts.Add(1)
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+testAppToken ||
						json.NewDecoder(r.Body).Decode(&dispatch) != nil || dispatch.Ref != "main" || len(dispatch.Inputs) != 2 ||
						dispatch.Inputs["revision"] != plan.Revision || dispatch.Inputs["release_intent"] != intent {
						t.Error("dispatch escaped its approved plan")
					}
					if tc.lost {
						panic(http.ErrAbortHandler)
					}
					if tc.noContent {
						w.WriteHeader(http.StatusNoContent)
						return
					}
					fmt.Fprint(w, `{"workflow_run_id":50,"html_url":"https://unexpected.example"}`)
				default:
					t.Errorf("unexpected API request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			defer s.Close()
			reserved := false
			try := func() CandidateBuildDispatch {
				got, err := dispatchCandidateBuild(t.Context(), plan, strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"),
					func(ctx context.Context) (bool, error) {
						deadline, ok := ctx.Deadline()
						if !ok || time.Until(deadline) <= timeout {
							t.Fatalf("dispatch reservation inherited the shorter scope deadline: %v", deadline)
						}
						fresh := !reserved
						reserved = true
						return fresh, nil
					}, s.Client(), s.URL, func() time.Time { return observedTime })
				if err != nil {
					t.Fatal(err)
				}
				return got
			}
			first, second := try(), try()
			if first.Reason != tc.expected && first.State != tc.expected {
				t.Fatalf("unexpected first result: %+v", first)
			}
			if tc.broad || tc.moved {
				if reserved || posts.Load() != 0 {
					t.Fatal("unsafe request reached dispatch")
				}
				return
			}
			if !reserved || posts.Load() != 1 || second.Reason != "prior_dispatch_reserved" || revocations.Load() != 2 {
				t.Fatalf("duplicate dispatch or missing token cleanup: %+v, %+v", first, second)
			}
			if tc.noContent && (first.RunID != 0 || first.RunURL != "") {
				t.Fatalf("invented run identity for no-content response: %+v", first)
			}
			if !tc.lost && !tc.noContent && (first.RunID != 50 || first.RunURL != "https://github.com/"+pr.Owner+"/"+pr.Repository+"/actions/runs/50") {
				t.Fatalf("acknowledged run identity lost: %+v", first)
			}
		})
	}
}
