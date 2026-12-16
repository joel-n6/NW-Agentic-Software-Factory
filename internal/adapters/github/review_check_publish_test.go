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

func TestReviewCheckPublisherReconcilesWithoutAnotherWrite(t *testing.T) {
	for _, tc := range []struct {
		name          string
		broad, hidden bool
		expected      string
	}{
		{"policy check", false, false, "observed"},
		{"service policy lost response", false, false, "observed"},
		{"lost response visible in readback", false, false, "observed"},
		{"lost response and delayed readback", false, true, "unconfirmed"},
		{"App with unrelated write permission", true, false, "unconfirmed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, pr := inputs(t)
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
			fixture := newAppFixture(pr, pin, "checks")
			permissions := map[string]string{"metadata": "read", "checks": "write"}
			if tc.broad {
				permissions["contents"] = "write"
			}
			fixture.installation["permissions"] = permissions
			out := ReviewCheckPlan{SchemaVersion: contracts.Version, State: "preview", Branch: "main",
				Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Pull:       contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}}
			out.Code = PlannedReviewCheck{Role: "code", Rule: "not_required", Producer: contracts.ReviewCheck{AppID: pin.AppID, Name: "Code review"}}
			out.Security = PlannedReviewCheck{Role: "security", Rule: "not_required", Producer: contracts.ReviewCheck{AppID: pin.AppID, Name: "Security review"}}
			out.Code.Payload = reviewCheckPayload(out.Code.Producer.Name, headSHA, "code", contracts.SHA256([]byte("statement")), "accepted")
			chosen := out.Code
			if tc.name == "policy check" || tc.name == "service policy lost response" {
				chosen = PlannedReviewCheck{Role: "policy", Rule: "required_with_current_branch", Producer: contracts.ReviewCheck{AppID: pin.AppID, Name: contracts.SoloCheckName}, Payload: reviewCheckPayload(contracts.SoloCheckName, headSHA, "policy", contracts.SHA256([]byte("statement")), "accepted")}
				out.Policy = &chosen
				if tc.name == "service policy lost response" {
					out.Code.Rule = chosen.Rule
					out.Security.Rule = chosen.Rule
					out.Security.Payload = reviewCheckPayload(out.Security.Producer.Name, headSHA, "security", contracts.SHA256([]byte("statement")), "accepted")
					var err error
					out, err = MachinePlan(out)
					if err != nil || out.Policy.Payload.Output.Summary != serviceSummary {
						t.Fatal(err)
					}
					chosen = *out.Policy
				}
			}
			var posts, revocations atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case testRepo:
					data = fixture.repo
				case testRepo + "/branches/main":
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, baseSHA)
				case testRepo + "/rules/branches/main":
					fmt.Fprint(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["squash"]}}]`)
				case testRepo + "/pulls/3":
					fmt.Fprint(w, strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1))
				case testRepo + "/git/ref/heads/fixture/change":
					fmt.Fprintf(w, `{"ref":"refs/heads/fixture/change","object":{"sha":%q,"type":"commit"}}`, headSHA)
				case testRepo + "/installation":
					data = fixture.installation
				case "/app/installations/39552/access_tokens":
					var body struct {
						Repositories []uint64          `json:"repository_ids"`
						Permissions  map[string]string `json:"permissions"`
					}
					if json.NewDecoder(r.Body).Decode(&body) != nil || len(body.Repositories) != 1 ||
						body.Repositories[0] != pr.RepositoryID || len(body.Permissions) != 1 || body.Permissions["checks"] != "write" {
						t.Error("token mint was not limited to checks on the selected repository")
					}
					w.WriteHeader(http.StatusCreated)
					data = fixture.mint
				case "/installation/repositories":
					data = fixture.inventory
				case "/installation/token":
					revocations.Add(1)
					if r.Method != http.MethodDelete || r.Header.Get("Authorization") != "Bearer "+testAppToken {
						t.Error("wrong token cleanup")
					}
					w.WriteHeader(http.StatusNoContent)
				case testRepo + "/commits/" + headSHA + "/check-suites":
					fmt.Fprint(w, `{"total_count":1}`)
				case testRepo + "/commits/" + headSHA + "/check-runs":
					if posts.Load() == 0 || tc.hidden {
						fmt.Fprint(w, checks(0))
						return
					}
					run := wireCheck(91, pin.AppID, "completed", "success", `"2026-12-02T12:00:00Z"`, wirePR())
					run = strings.Replace(run, `"name":"review / build"`, `"name":"`+chosen.Producer.Name+`","external_id":"`+chosen.Payload.ExternalID+`"`, 1)
					fmt.Fprint(w, checks(1, run))
				case testRepo + "/check-runs":
					posts.Add(1)
					var payload ReviewCheckPayload
					if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+testAppToken ||
						json.NewDecoder(r.Body).Decode(&payload) != nil || payload != chosen.Payload {
						t.Error("unexpected check write")
					}
					panic(http.ErrAbortHandler)
				default:
					t.Errorf("unexpected check publication request %s", r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			defer s.Close()
			reserved := false
			try := func() ReviewCheckPublication {
				result, err := publishReviewCheck(t.Context(), out, chosen.Role, "squash", pin,
					strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"), func(_ context.Context) (bool, error) {
						fresh := !reserved
						reserved = true
						return fresh, nil
					}, s.Client(), s.URL, func() time.Time { return observedTime })
				if err != nil {
					t.Fatal(err)
				}
				return result
			}
			first, second := try(), try()
			if first.State != tc.expected || second.State != tc.expected {
				t.Fatalf("publication state changed unexpectedly: %+v, %+v", first, second)
			}
			if tc.broad {
				if posts.Load() != 0 || reserved || revocations.Load() != 0 {
					t.Fatal("broader App reached check dispatch")
				}
			} else if posts.Load() != 1 || !reserved || revocations.Load() == 0 {
				t.Fatalf("failed to fence or clean up one dispatch: posts=%d reserved=%t revocations=%d", posts.Load(), reserved, revocations.Load())
			}
		})
	}
}
