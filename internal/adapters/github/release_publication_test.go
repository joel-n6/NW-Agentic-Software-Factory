package github

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestPublicReleaseMatchesSignedPreview(t *testing.T) {
	notes := "Tested preview\n"
	target := PublicReleaseTarget{Build: VerifiedCandidateArchive{
		SchemaVersion: contracts.Version, Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 9007199254740993},
		Revision: headSHA, ArchiveSHA256: contracts.SHA256([]byte("archive")), SBOMSHA256: contracts.SHA256([]byte("inventory")),
	}, Tag: "v0.1.0-alpha.1", NotesSHA256: contracts.SHA256([]byte(notes)), ApprovedAt: observedTime.Add(-time.Hour)}
	for _, tc := range []struct {
		name, change, reason string
	}{
		{"lightweight tag", "", ""},
		{"annotated tag", "annotated", ""},
		{"not public", "missing", "public_release_unavailable"},
		{"wrong repo", "repo", "repository_identity_unconfirmed"},
		{"draft", "draft", "preview_identity_unconfirmed"},
		{"stable release", "stable", "preview_identity_unconfirmed"},
		{"published before approval", "old", "preview_identity_unconfirmed"},
		{"different notes", "notes", "release_notes_differ"},
		{"tag points elsewhere", "wrong-tag", "release_tag_points_to_different_commit"},
		{"tag changes during readback", "moving-tag", "tag_changed_during_readback"},
		{"release replaced during readback", "moving-release", "release_changed_during_readback"},
		{"asset bytes differ", "digest", "release_asset_digest_unconfirmed"},
		{"asset ID changed during readback", "moving-asset", "assets_changed_during_readback"},
		{"missing asset", "missing-asset", "release_asset_set_differs"},
		{"unapproved assets", "extra", "release_asset_set_differs"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			releaseReads, tagReads, assetReads := 0, 0, 0
			s := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Error("publication readback attempted a write or used authentication")
				}
				send := func(x any) { _ = json.NewEncoder(w).Encode(x) }
				switch r.URL.Path {
				case testRepo:
					id := target.Build.Repository.ID
					if tc.change == "repo" {
						id++
					}
					fmt.Fprintf(w, `{"id":%d,"full_name":"fixture/example","archived":false,"disabled":false,"private":false,"visibility":"public"}`, id)
				case testRepo + "/releases/tags/" + target.Tag:
					if tc.change == "missing" {
						http.NotFound(w, r)
						return
					}
					releaseReads++
					body, publishedAt, id := notes, observedTime.Add(-time.Minute), 99
					if tc.change == "old" {
						publishedAt = target.ApprovedAt.Add(-time.Minute)
					}
					if tc.change == "notes" {
						body = "unreviewed notes"
					}
					if tc.change == "moving-release" && releaseReads > 1 {
						id++
					}
					send(map[string]any{"id": id, "tag_name": target.Tag, "body": body, "draft": tc.change == "draft",
						"prerelease": tc.change != "stable", "immutable": true, "published_at": publishedAt})
				case testRepo + "/git/ref/tags/" + target.Tag:
					tagReads++
					sha, kind := headSHA, "commit"
					if tc.change == "wrong-tag" || (tc.change == "moving-tag" && tagReads > 1) {
						sha = newSHA
					}
					if tc.change == "annotated" {
						sha, kind = baseSHA, "tag"
					}
					send(map[string]any{"ref": "refs/tags/" + target.Tag, "object": releaseObject{SHA: sha, Type: kind}})
				case testRepo + "/git/tags/" + baseSHA:
					send(map[string]any{"sha": baseSHA, "tag": target.Tag, "object": releaseObject{SHA: headSHA, Type: "commit"}})
				case testRepo + "/releases/99/assets":
					assetReads++
					asset := func(id int, name, digest string) map[string]any {
						return map[string]any{"id": id, "name": name, "size": 100, "state": "uploaded", "digest": "sha256:" + digest}
					}
					hash, id := target.Build.ArchiveSHA256, 1
					if tc.change == "digest" {
						hash = target.Build.SBOMSHA256
					}
					if tc.change == "moving-asset" && assetReads > 1 {
						id = 5
					}
					assets := []any{asset(id, candidateArchive, hash),
						asset(2, candidateArchive+".sha256", contracts.SHA256([]byte(candidateChecksum(target.Build.ArchiveSHA256)))),
						asset(3, candidateArchive+".spdx.json", target.Build.SBOMSHA256)}
					if tc.change == "missing-asset" {
						assets = assets[:2]
					}
					if tc.change == "extra" {
						assets = append(assets, asset(4, "unexpected", hash))
					}
					send(assets)
				default:
					t.Errorf("unexpected request: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			got, err := observePublicRelease(t.Context(), &probe{client: s.Client(), origin: s.URL}, target, func() time.Time { return observedTime })
			if err != nil || got.Reason != tc.reason {
				t.Fatalf("unexpected publication readback: %+v, %v", got, err)
			}
			if tc.reason == "" {
				if got.State != "publication_observed" || got.ReleaseID != 99 || len(got.Assets) != 3 ||
					got.Immutable == nil || !*got.Immutable || releaseReads != 2 || tagReads != 2 || assetReads != 2 {
					t.Fatalf("readback did not verify all publication facts: %+v", got)
				}
			} else if got.State != "hold" || got.ReleaseID != 0 || len(got.Assets) != 0 {
				t.Fatalf("held readback reported verified publication: %+v", got)
			}
		})
	}
}
