package github

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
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

func TestCreateDraftSingleDispatchAndReadback(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name                        string
		status                      string
		state                       string
		mint, reserve, post, revoke int32
		revokeRefused, loseResponse bool
		rejectResponse, badBotID    bool
		movedRef, priorPR           bool
		conflictReservation         bool
		extraInstallationGrant      bool
		wantError                   bool
		unavailableReadback         bool
		createdReply                string
		wantResponseHint            bool
	}{
		{name: "exact draft", status: "attempted", state: "draft_observed", mint: 1, reserve: 1, post: 1, revoke: 1, wantResponseHint: true},
		{name: "retained response IDs allow later exact readback", status: "attempted", state: "unconfirmed", mint: 1, reserve: 1,
			post: 1, revoke: 1, unavailableReadback: true, wantResponseHint: true},
		{name: "creation response missing ID is only discovered publicly", status: "attempted", state: "draft_observed", mint: 1,
			reserve: 1, post: 1, revoke: 1, createdReply: `{"number":3}`},
		{name: "malformed creation ID is only discovered publicly", status: "attempted", state: "draft_observed", mint: 1,
			reserve: 1, post: 1, revoke: 1, createdReply: `{"id":"9007199254740999","number":3}`},
		{name: "lost response discovers existing draft", status: "attempted", state: "draft_observed", mint: 1, reserve: 1, post: 1, revoke: 1, loseResponse: true},
		{name: "unknown response never repeats POST", status: "attempted", state: "unconfirmed", mint: 1, reserve: 1, post: 1, revoke: 1, rejectResponse: true},
		{name: "observed draft with unconfirmed token cleanup", status: "attempted", state: "unconfirmed", mint: 1, reserve: 1, post: 1, revoke: 1,
			revokeRefused: true, wantResponseHint: true},
		{name: "wrong bot prevents mint", status: "not_attempted", state: "blocked", badBotID: true},
		{name: "expanded publisher permissions prevent mint", status: "not_attempted", state: "blocked", extraInstallationGrant: true},
		{name: "changed head after mint", status: "not_attempted", state: "blocked", mint: 1, revoke: 1, movedRef: true, wantError: true},
		{name: "competing pull request after mint", status: "not_attempted", state: "blocked", mint: 1, revoke: 1, priorPR: true, wantError: true},
		{name: "prior reservation prevents dispatch", status: "not_attempted", state: "blocked", mint: 1, reserve: 1, revoke: 1, conflictReservation: true, wantError: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			enrollment, intent := stagedTestIntent(t)
			target := intent.Target
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 197001358}
			credential := testApplicationJWT(t, key, pin.AppID)
			fixture := newAppFixture(target, pin, "pull_requests")
			if tc.extraInstallationGrant {
				fixture.installation["permissions"].(map[string]string)["administration"] = "write"
			}
			paths := stagedTestReplies()
			root := "/repos/" + target.Owner + "/" + target.Repository
			mintPath := fmt.Sprintf("/app/installations/%d/access_tokens", pin.InstallationID)
			const login = "factory-trial[bot]"
			const draftID uint64 = 9007199254740999
			ids := pullIdentity{ID: draftID, Number: 3}
			wire := strings.ReplaceAll(wirePR(), "fixture/change", target.HeadBranch)
			wire = strings.Replace(wire, `"id":48`, fmt.Sprintf(`"id":%d`, draftID), 1)
			wire = strings.ReplaceAll(wire, "9007199254740993", fmt.Sprint(target.RepositoryID))
			repoURL := "https://github.com/" + target.Owner + "/" + target.Repository
			body := fmt.Sprintf("**At draft creation, the required PR check is awaiting observation.** "+
				"Open this pull request's **Checks** tab for `Factory fixture draft` and its logs.\n\n"+
				"[Compare the reviewed base and candidate](%s/compare/%s...%s). Candidate commit `%s`.\n\n"+
				"<!-- factory-draft-intent: %s -->\n", repoURL, target.BaseSHA, target.HeadSHA, target.HeadSHA, intent.Marker)
			wire = strings.TrimSuffix(wire, "}") + fmt.Sprintf(`,"user":{"id":%d,"type":"Bot"},"body":%q}`, intent.AppBotID, body)
			var mints, reservations, posts, revocations, draftReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.TLS == nil || r.Header.Get("X-GitHub-Api-Version") != apiVersion || r.Header.Get("Cookie") != "" {
					t.Error("unexpected API transport")
				}
				send := func(status int, value any) {
					w.WriteHeader(status)
					if value != nil {
						if err := json.NewEncoder(w).Encode(value); err != nil {
							t.Errorf("encode fixture response: %v", err)
						}
					}
				}
				requireAuth := func(token string) {
					if token != "" {
						token = "Bearer " + token
					}
					if r.Header.Get("Authorization") != token {
						t.Errorf("unexpected credential on %s %s", r.Method, r.URL.Path)
					}
				}
				switch {
				case r.Method == http.MethodGet && r.URL.Path == "/app":
					requireAuth(credential)
					send(http.StatusOK, map[string]any{"id": pin.AppID, "slug": "factory-trial"})
				case r.Method == http.MethodGet && r.URL.Path == "/users/"+login:
					requireAuth("")
					id := intent.AppBotID
					if tc.badBotID {
						id++
					}
					send(http.StatusOK, map[string]any{"id": id, "login": login, "type": "Bot"})
				case r.Method == http.MethodGet && r.URL.Path == root+"/installation":
					requireAuth(credential)
					send(http.StatusOK, fixture.installation)
				case r.Method == http.MethodPost && r.URL.Path == mintPath:
					mints.Add(1)
					requireAuth(credential)
					send(http.StatusCreated, fixture.mint)
				case r.Method == http.MethodGet && r.URL.Path == "/installation/repositories":
					requireAuth(testAppToken)
					send(http.StatusOK, fixture.inventory)
				case r.Method == http.MethodDelete && r.URL.Path == "/installation/token":
					revocations.Add(1)
					requireAuth(testAppToken)
					if tc.revokeRefused {
						send(http.StatusServiceUnavailable, map[string]string{"message": appReplySecret})
					} else {
						send(http.StatusNoContent, nil)
					}
				case r.Method == http.MethodPost && r.URL.Path == root+"/pulls":
					posts.Add(1)
					requireAuth(testAppToken)
					var request struct {
						Title               string `json:"title"`
						Base                string `json:"base"`
						Head                string `json:"head"`
						Body                string `json:"body"`
						Draft               bool   `json:"draft"`
						MaintainerCanModify *bool  `json:"maintainer_can_modify"`
					}
					decoder := json.NewDecoder(r.Body)
					decoder.DisallowUnknownFields()
					if decoder.Decode(&request) != nil || request.Title != "Factory fixture candidate" ||
						request.Base != target.BaseBranch || request.Head != target.HeadBranch || request.Body != body ||
						!request.Draft || request.MaintainerCanModify == nil || *request.MaintainerCanModify || reservations.Load() != 1 {
						t.Error("POST did not contain the exact staged draft after reservation")
					}
					if tc.loseResponse {
						panic(http.ErrAbortHandler)
					}
					switch {
					case tc.rejectResponse:
						send(http.StatusServiceUnavailable, map[string]string{"message": appReplySecret})
					case tc.createdReply != "":
						w.WriteHeader(http.StatusCreated)
						fmt.Fprint(w, tc.createdReply)
					default:
						send(http.StatusCreated, ids)
					}
				case r.Method == http.MethodGet && r.URL.Path == root+"/pulls":
					requireAuth("")
					if r.URL.Query().Get("head") != target.Owner+":"+target.HeadBranch || r.URL.Query().Get("state") != "all" {
						t.Error("draft inventory must cover all states for the exact staged branch")
					}
					if (posts.Load() > 0 && !tc.rejectResponse) || (mints.Load() > 0 && tc.priorPR) {
						send(http.StatusOK, []pullIdentity{ids})
					} else {
						send(http.StatusOK, []pullIdentity{})
					}
				case r.Method == http.MethodGet && r.URL.Path == root+"/pulls/3":
					requireAuth("")
					if revocations.Load() != 1 {
						t.Error("public draft was read before token cleanup")
					}
					if draftReads.Add(1) == 1 && tc.unavailableReadback {
						send(http.StatusNotFound, nil)
						return
					}
					fmt.Fprint(w, wire)
				case r.Method == http.MethodGet && r.URL.Path == root+"/git/ref/heads/"+target.HeadBranch && mints.Load() > 0 && tc.movedRef:
					requireAuth("")
					fmt.Fprint(w, wireRef(target.HeadBranch, newSHA))
				case r.Method == http.MethodGet && r.URL.Path == root:
					requireAuth("")
					reply := paths[r.URL.RequestURI()]
					var data map[string]json.RawMessage
					if err := json.Unmarshal([]byte(reply.body), &data); err != nil {
						t.Errorf("invalid staged repo fixture: %v", err)
						send(http.StatusInternalServerError, nil)
						return
					}
					ownerJSON, err := json.Marshal(fixture.repo["owner"])
					if err != nil {
						t.Errorf("encode fixture owner: %v", err)
						send(http.StatusInternalServerError, nil)
						return
					}
					data["owner"] = ownerJSON
					send(http.StatusOK, data)
				default:
					requireAuth("")
					reply, ok := paths[r.URL.RequestURI()]
					if r.Method != http.MethodGet || !ok {
						t.Errorf("unexpected mock GitHub request %s %s", r.Method, r.URL.RequestURI())
						send(http.StatusNotFound, nil)
						return
					}
					if reply.code != 0 {
						w.WriteHeader(reply.code)
					}
					fmt.Fprint(w, reply.body)
				}
			}))
			t.Cleanup(server.Close)
			client := server.Client()
			client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			reserve := func(context.Context) error {
				reservations.Add(1)
				if tc.conflictReservation {
					return contracts.Reject(contracts.CodeConflict, "publication was already reserved")
				}
				return nil
			}
			got, err := createDraft(t.Context(), enrollment, intent, pin, strings.NewReader(credential), reserve, client, server.URL,
				func() time.Time { return observedTime })
			if (err != nil) != tc.wantError || got.DispatchStatus != tc.status || got.State != tc.state {
				t.Errorf("unexpected result: %+v, %v", got, err)
			}
			wantIDs := DraftIDs{ID: draftID, Number: 3}
			if tc.wantResponseHint {
				if got.ResponseDraft == nil || *got.ResponseDraft != wantIDs {
					t.Fatalf("wrong creation response hint: %+v", got.ResponseDraft)
				}
			} else if got.ResponseDraft != nil {
				t.Fatalf("unexpected creation response hint: %+v", got.ResponseDraft)
			}
			if tc.unavailableReadback {
				if got.Reconciliation == nil || got.Reconciliation.State != "unconfirmed" ||
					got.Reconciliation.Reason != "draft_resource_unavailable" || got.Reconciliation.ObservedDraft != nil {
					t.Fatalf("creation response was confused with public observation: %+v", got.Reconciliation)
				}
				recovered, err := reconcileDraft(t.Context(), enrollment, intent, *got.ResponseDraft, client, server.URL,
					func() time.Time { return observedTime })
				if err != nil || recovered.State != "draft_observed" || recovered.IntentBindingSHA256 != got.Reconciliation.IntentBindingSHA256 ||
					recovered.ObservedDraft == nil || *recovered.ObservedDraft != wantIDs || recovered.APIRequests != 5 {
					t.Fatalf("exact readback did not recover the original draft: %+v, %v", recovered, err)
				}
			}
			if mints.Load() != tc.mint || reservations.Load() != tc.reserve || posts.Load() != tc.post || revocations.Load() != tc.revoke {
				t.Errorf("unexpected mint/reserve/post/revoke counts: %d/%d/%d/%d", mints.Load(), reservations.Load(), posts.Load(), revocations.Load())
			}
			if tc.post != 0 && got.Reconciliation == nil {
				t.Error("an attempted draft had no independent public readback")
			}
			if tc.state == "draft_observed" && (got.Reconciliation == nil || got.Reconciliation.ObservedDraft == nil ||
				*got.Reconciliation.ObservedDraft != wantIDs) {
				t.Errorf("wrong exact observed draft IDs: %+v", got.Reconciliation)
			}
			encoded, encodeErr := json.Marshal(got)
			if encodeErr != nil {
				t.Fatal(encodeErr)
			}
			var response struct {
				Response map[string]string `json:"response_draft"`
			}
			if err := json.Unmarshal(encoded, &response); err != nil {
				t.Fatal(err)
			}
			if tc.wantResponseHint && (response.Response["id"] != fmt.Sprint(draftID) || response.Response["number"] != "3") {
				t.Errorf("creation response hint did not round-trip as decimal strings: %+v", response.Response)
			}
			if !tc.wantResponseHint && strings.Contains(string(encoded), `"response_draft"`) {
				t.Error("absent creation response hint changed the JSON receipt")
			}
			for _, forbidden := range []string{credential, testAppToken, appReplySecret, intent.Marker} {
				if strings.Contains(string(encoded), forbidden) || strings.Contains(fmt.Sprint(err), forbidden) {
					t.Error("draft result disclosed credentials or private response content")
				}
			}
		})
	}
}
