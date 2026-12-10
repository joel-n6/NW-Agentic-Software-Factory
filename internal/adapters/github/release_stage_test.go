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

func TestPreviewDraftCreationAndReconciliation(t *testing.T) {
	for _, tc := range []struct {
		change, state, reason string
	}{
		{"", "draft_observed", ""},
		{"lost", "unconfirmed", "draft_creation_outcome_unknown"},
		{"hidden", "unconfirmed", "draft_creation_outcome_unknown"},
		{"foreign", "unconfirmed", "draft_not_attributed_to_this_reservation"},
		{"broad", "unconfirmed", "dedicated_installation_permissions_changed"},
		{"wrong-tag", "unconfirmed", "release_tag_points_to_different_commit"},
	} {
		t.Run("preview-"+tc.change, func(t *testing.T) {
			_, pr := inputs(t)
			const botID = 77
			notes := []byte("Preview release notes\n")
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
			plan := PreviewDraftPlan{SchemaVersion: contracts.Version, Scope: pr.Scope, Revision: headSHA,
				Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Settings:   contracts.SHA256([]byte("settings")), Approval: contracts.SHA256([]byte("approval")),
				Tag: "v0.1.0-alpha.1", NotesSHA256: contracts.SHA256(notes), Installation: pin, BotID: botID}
			fixture := newAppFixture(pr, pin, "contents")
			perms := map[string]string{"contents": "write", "metadata": "read"}
			if tc.change == "broad" {
				perms["pull_requests"] = "write"
			}
			fixture.installation["permissions"] = perms
			var posts, revoked atomic.Int32
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				draft := map[string]any{"id": 99, "tag_name": plan.Tag, "name": plan.Tag, "body": string(notes),
					"draft": true, "prerelease": true, "published_at": nil, "created_at": observedTime,
					"author": map[string]any{"id": botID, "login": "preview-app[bot]", "type": "Bot"}}
				switch r.URL.Path {
				case testRepo:
					data = fixture.repo
				case testRepo + "/installation":
					data = fixture.installation
				case "/app":
					data = map[string]any{"id": pin.AppID, "slug": "preview-app"}
				case "/users/preview-app[bot]":
					data = draft["author"]
				case "/app/installations/39552/access_tokens":
					var minted struct {
						Repositories []uint64          `json:"repository_ids"`
						Permissions  map[string]string `json:"permissions"`
					}
					if json.NewDecoder(r.Body).Decode(&minted) != nil || len(minted.Repositories) != 1 ||
						minted.Repositories[0] != plan.Repository.ID || len(minted.Permissions) != 1 || minted.Permissions["contents"] != "write" {
						t.Error("mint escaped the dedicated Contents-only target")
					}
					w.WriteHeader(http.StatusCreated)
					data = fixture.mint
				case "/installation/repositories":
					data = fixture.inventory
				case "/installation/token":
					revoked.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case testRepo + "/git/ref/tags/" + plan.Tag:
					if tc.change == "wrong-tag" {
						fmt.Fprintf(w, `{"ref":"refs/tags/%s","object":{"sha":%q,"type":"commit"}}`, plan.Tag, newSHA)
					} else {
						fmt.Fprintf(w, `{"ref":"refs/tags/%s","object":{"sha":%q,"type":"commit"}}`, plan.Tag, plan.Revision)
					}
				case testRepo + "/releases":
					if r.Header.Get("Authorization") != "Bearer "+testAppToken {
						t.Error("incorrect credential for release inventory or create")
					}
					if r.Method == http.MethodGet {
						data = []any{}
						if tc.change == "foreign" || (tc.change != "hidden" && posts.Load() != 0) {
							data = []any{draft}
						}
						break
					}
					var body struct {
						Commit     string `json:"target_commitish"`
						Notes      string `json:"body"`
						Tag        string `json:"tag_name"`
						Draft      bool   `json:"draft"`
						Prerelease bool   `json:"prerelease"`
						Latest     string `json:"make_latest"`
					}
					posts.Add(1)
					if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&body) != nil ||
						body.Commit != plan.Revision || body.Tag != plan.Tag || body.Notes != string(notes) ||
						!body.Draft || !body.Prerelease || body.Latest != "false" {
						t.Error("write did not create only the exact authorized draft")
					}
					if tc.change == "lost" || tc.change == "hidden" {
						panic(http.ErrAbortHandler)
					}
					w.WriteHeader(http.StatusCreated)
					data = draft
				case testRepo + "/releases/99":
					data = draft
				default:
					t.Errorf("unexpected API request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			defer s.Close()
			var reservedAt time.Time
			stage := func() PreviewDraftObservation {
				out, err := stagePreviewDraft(t.Context(), plan, notes, strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"),
					func(_ context.Context, acquire bool) (time.Time, bool, error) {
						fresh := acquire && reservedAt.IsZero()
						if fresh {
							reservedAt = observedTime
						}
						return reservedAt, fresh, nil
					}, s.Client(), s.URL, func() time.Time { return observedTime })
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			first, second := stage(), stage()
			if first.State != tc.state || first.Reason != tc.reason {
				t.Fatalf("unexpected first staging report: %+v", first)
			}
			switch tc.change {
			case "foreign", "broad", "wrong-tag":
				if posts.Load() != 0 || !reservedAt.IsZero() {
					t.Fatal("unsafe staging attempt reached an external write")
				}
			case "hidden":
				if posts.Load() != 1 || second.Reason != "prior_draft_attempt_unconfirmed" || revoked.Load() != 2 {
					t.Fatalf("ambiguous write was repeated or falsely confirmed: %+v", second)
				}
			default:
				if posts.Load() != 1 || second.State != "draft_observed" || second.ReleaseID != 99 || revoked.Load() != 2 {
					t.Fatalf("draft was not reconciled without replay: %+v", second)
				}
			}
		})
	}
}
