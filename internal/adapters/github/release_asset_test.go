package github

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPreviewAssetUploadBoundToOneStagedDraft(t *testing.T) {
	for _, tc := range []struct {
		mode, firstState, reason string
	}{
		{"ack", "asset_observed", ""},
		{"lost", "unconfirmed", "asset_upload_outcome_unknown"},
		{"foreign", "unconfirmed", "asset_not_attributed_to_this_reservation"},
		{"published", "unconfirmed", "asset_target_not_exact_staged_draft"},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			dir := t.TempDir()
			_, pr := inputs(t)
			const botID, releaseID, assetID = 77, 99, 123
			const contents = "checked fixture archive"
			notes := "Preview notes\n"
			pin := AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
			plan := PreviewAssetPlan{Draft: PreviewDraftPlan{SchemaVersion: contracts.Version, Scope: pr.Scope, Revision: headSHA,
				Repository: contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID},
				Settings:   contracts.SHA256([]byte("settings")), Approval: contracts.SHA256([]byte("approval")),
				Tag: "v0.1.0-alpha.1", NotesSHA256: contracts.SHA256([]byte(notes)), Installation: pin, BotID: botID},
				ReleaseID: releaseID, Name: candidateArchive, SHA256: contracts.SHA256([]byte(contents))}
			input := filepath.Join(dir, plan.Name)
			if err := os.WriteFile(input, []byte(contents), 0600); err != nil {
				t.Fatal(err)
			}
			author := appAccount{ID: botID, Type: "Bot", Login: "preview-app[bot]"}
			fixture := newAppFixture(pr, pin, "contents")
			fixture.installation["permissions"] = map[string]string{"contents": "write", "metadata": "read"}
			var posts, revoked atomic.Int32
			path := testRepo + "/releases/99/assets"
			asset := previewAssetRecord{ID: assetID, Name: plan.Name, State: "uploaded", Size: int64(len(contents)),
				Digest: "sha256:" + plan.SHA256, Uploader: author, CreatedAt: observedTime}
			upload := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				raw, err := io.ReadAll(r.Body)
				if err != nil || string(raw) != contents || r.URL.Path != path || r.URL.Query().Get("name") != plan.Name ||
					r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer "+testAppToken ||
					r.Header.Get("Content-Type") != "application/octet-stream" || r.ContentLength != int64(len(contents)) {
					t.Error("upload escaped the staged asset request")
				}
				posts.Add(1)
				if tc.mode == "lost" {
					panic(http.ErrAbortHandler)
				}
				w.WriteHeader(http.StatusCreated)
				_ = json.NewEncoder(w).Encode(asset)
			}))
			defer upload.Close()
			api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var data any
				switch r.URL.Path {
				case testRepo:
					if err := os.WriteFile(input, []byte("changed source file after staging"), 0600); err != nil {
						t.Error(err)
					}
					data = fixture.repo
				case testRepo + "/installation":
					data = fixture.installation
				case "/app":
					data = map[string]any{"id": pin.AppID, "slug": "preview-app"}
				case "/users/preview-app[bot]":
					data = author
				case "/app/installations/39552/access_tokens":
					w.WriteHeader(http.StatusCreated)
					data = fixture.mint
				case "/installation/repositories":
					data = fixture.inventory
				case "/installation/token":
					revoked.Add(1)
					w.WriteHeader(http.StatusNoContent)
				case testRepo + "/releases/99":
					data = map[string]any{"id": releaseID, "tag_name": plan.Draft.Tag, "name": plan.Draft.Tag,
						"draft": tc.mode != "published", "prerelease": true, "body": notes,
						"author": author, "created_at": observedTime, "upload_url": "https://untrusted.invalid/"}
				case testRepo + "/git/ref/tags/" + plan.Draft.Tag:
					fmt.Fprintf(w, `{"ref":"refs/tags/%s","object":{"sha":%q,"type":"commit"}}`, plan.Draft.Tag, plan.Draft.Revision)
				case path:
					data = []previewAssetRecord{}
					if posts.Load() > 0 || tc.mode == "foreign" {
						data = []previewAssetRecord{asset}
					}
				default:
					t.Errorf("unexpected API request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
				}
				if data != nil {
					_ = json.NewEncoder(w).Encode(data)
				}
			}))
			defer api.Close()
			var reservedAt time.Time
			run := func() PreviewAssetObservation {
				t.Helper()
				if err := os.WriteFile(input, []byte(contents), 0600); err != nil {
					t.Fatal(err)
				}
				out, err := uploadPreviewAsset(t.Context(), plan, dir, observedTime.Add(-time.Minute),
					strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"), func(_ context.Context, acquire bool) (time.Time, bool, error) {
						fresh := acquire && reservedAt.IsZero()
						if fresh {
							reservedAt = observedTime
						}
						return reservedAt, fresh, nil
					}, api.Client(), api.URL, upload.URL, func() time.Time { return observedTime })
				if err != nil {
					t.Fatal(err)
				}
				return out
			}
			first, second := run(), run()
			if first.State != tc.firstState || first.Reason != tc.reason {
				t.Fatalf("unexpected first upload report: %+v", first)
			}
			if tc.mode == "foreign" || tc.mode == "published" {
				if posts.Load() != 0 || !reservedAt.IsZero() || second.Asset != nil {
					t.Fatalf("unsafe write reached upload: %+v", second)
				}
			} else if posts.Load() != 1 || second.State != "asset_observed" ||
				second.Asset == nil || second.Asset.ID != assetID || revoked.Load() != 2 {
				t.Fatalf("asset was not recovered without another upload: %+v", second)
			}
			if err := os.WriteFile(input, []byte("different archive digest"), 0600); err != nil {
				t.Fatal(err)
			}
			if err := CheckPreviewAsset(t.Context(), plan, dir); err == nil {
				t.Fatal("a changed file passed the plan check")
			}
		})
	}
}
