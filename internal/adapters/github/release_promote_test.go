package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPreviewPromotionMatchesDraftAndReconcilesWithoutReplay(t *testing.T) {
	for _, scenario := range []struct {
		change, state, reason string
		patch                 bool
	}{
		{"success", "publication_observed", "", true},
		{"response-lost", "publication_observed", "", true},
		{"not-visible", "unconfirmed", "public_release_unavailable", true},
		{"asset-replaced", "unconfirmed", "draft_asset_identity_changed", false},
		{"tag-changed", "unconfirmed", "release_tag_points_to_different_commit", false},
		{"changed-after-reserve", "unconfirmed", "publication_target_not_exact_staged_draft", false},
		{"public-asset-replaced", "unconfirmed", "public_assets_differ_from_reserved_promotion", true},
	} {
		t.Run(scenario.change, func(t *testing.T) {
			_, pr := inputs(t)
			const botID = 77
			const notes = "Approved preview notes"
			const draftID = 99
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
			draft := PreviewDraftPlan{SchemaVersion: contracts.Version, Scope: pr.Scope, Revision: headSHA,
				Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Settings:   contracts.SHA256([]byte("settings")), Approval: contracts.SHA256([]byte("approval")),
				Tag: "v0.1.0-alpha.1", NotesSHA256: contracts.SHA256([]byte(notes)), Installation: pin, BotID: botID}
			build := VerifiedCandidateArchive{SchemaVersion: contracts.Version, Repository: draft.Repository, Revision: draft.Revision,
				ArchiveSHA256: contracts.SHA256([]byte("archive")), SBOMSHA256: contracts.SHA256([]byte("inventory"))}
			plan := PreviewPromotionPlan{Draft: draft, Build: build, ReleaseID: draftID,
				ApprovedAt: observedTime.Add(-time.Hour), StagedAt: observedTime.Add(-30 * time.Minute)}
			for i, asset := range approvedReleaseAssets(build) {
				asset.ID = uint64(i + 1)
				plan.Assets[i] = PreviewPromotionAsset{PublishedReleaseAsset: asset, ReservedAt: observedTime.Add(-time.Minute)}
			}
			fixture := newAppFixture(pr, pin, "contents")
			fixture.installation["permissions"] = map[string]string{"contents": "write", "metadata": "read"}
			var patches, revocations atomic.Int32
			var reserved atomic.Bool
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				bot := map[string]any{"id": botID, "login": "preview-app[bot]", "type": "Bot"}
				var data any
				auth := r.Header.Get("Authorization")
				switch r.URL.Path {
				case testRepo:
					data = fixture.repo
				case testRepo + "/installation":
					data = fixture.installation
				case "/app":
					data = map[string]any{"id": pin.AppID, "slug": "preview-app"}
				case "/users/preview-app[bot]":
					data = bot
				case "/app/installations/39552/access_tokens":
					w.WriteHeader(http.StatusCreated)
					data = fixture.mint
				case "/installation/repositories":
					data = fixture.inventory
				case "/installation/token":
					revocations.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case testRepo + "/git/ref/tags/" + draft.Tag:
					sha := headSHA
					if scenario.change == "tag-changed" {
						sha = newSHA
					}
					data = map[string]any{"ref": "refs/tags/" + draft.Tag, "object": releaseObject{SHA: sha, Type: "commit"}}
				case testRepo + "/releases/99/assets":
					var assets []map[string]any
					for _, asset := range plan.Assets {
						id := asset.ID
						if id == 1 && (scenario.change == "asset-replaced" ||
							(scenario.change == "public-asset-replaced" && auth == "")) {
							id += 10
						}
						assets = append(assets, map[string]any{"id": id, "name": asset.Name,
							"size": 80, "state": "uploaded", "digest": "sha256:" + asset.SHA256,
							"uploader": bot, "created_at": observedTime.Add(-time.Minute)})
					}
					data = assets
				case testRepo + "/releases/99", testRepo + "/releases/tags/" + draft.Tag:
					isPublic := r.URL.Path != testRepo+"/releases/99"
					if (isPublic && auth != "") || (!isPublic && auth != "Bearer "+testAppToken) {
						t.Error("release request used the wrong credential")
					}
					if r.Method == http.MethodPatch {
						var body map[string]any
						if isPublic || !reserved.Load() || json.NewDecoder(r.Body).Decode(&body) != nil ||
							len(body) != 3 || body["draft"] != false || body["prerelease"] != true || body["make_latest"] != "false" {
							t.Error("PATCH exceeded the approved publication effect or lacked a reservation")
						}
						patches.Add(1)
						if scenario.change == "response-lost" {
							panic(http.ErrAbortHandler)
						}
					} else if r.Method != http.MethodGet {
						t.Errorf("unexpected release method %s", r.Method)
					}
					var published any
					if patches.Load() != 0 {
						published = observedTime
					}
					if isPublic && (published == nil || scenario.change == "not-visible") {
						http.NotFound(w, r)
						return
					}
					body := notes
					if reserved.Load() && scenario.change == "changed-after-reserve" {
						body = "Changed notes"
					}
					data = map[string]any{"id": draftID, "tag_name": draft.Tag, "name": draft.Tag, "body": body,
						"draft": published == nil, "prerelease": true, "published_at": published,
						"created_at": plan.StagedAt, "author": bot}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			defer server.Close()
			run := func() PreviewPromotionObservation {
				out, err := promotePreview(t.Context(), plan, strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"),
					func(_ context.Context, acquire bool) (time.Time, bool, error) {
						fresh := acquire && reserved.CompareAndSwap(false, true)
						if !reserved.Load() {
							return time.Time{}, false, nil
						}
						return observedTime, fresh, nil
					}, server.Client(), server.URL, func() time.Time { return observedTime })
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			first := run()
			if first.State != scenario.state || first.Reason != scenario.reason {
				t.Fatalf("first attempt: %+v", first)
			}
			if reserved.Load() {
				second := run()
				if second.App != nil || (second.State == "publication_observed") != (scenario.state == "publication_observed") {
					t.Fatalf("reserved attempt used App access or failed reconciliation: %+v", second)
				}
			}
			if (patches.Load() == 1) != scenario.patch || patches.Load() > 1 || revocations.Load() != 1 {
				t.Fatalf("unexpected effect count: %d PATCH requests, %d revocations", patches.Load(), revocations.Load())
			}
		})
	}
}
