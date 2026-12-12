package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestHumanMergeBindsIndependentApprovalToExactHead(t *testing.T) {
	for _, scenario := range []struct {
		name, reason string
	}{
		{"exact", ""},
		{"legacy-exact", ""},
		{"missing-merge-id", "exact_merge_identity_unavailable"},
		{"legacy-conflict", "exact_merge_identity_unavailable"},
		{"post-merge-comment", ""},
		{"late-approval", "independent_exact_approval_missing"},
		{"ambiguous-time", "premerge_review_order_unconfirmed"},
		{"old-head", "independent_exact_approval_missing"},
		{"withdrawn", "independent_exact_approval_missing"},
		{"unrelated-reviewer", "independent_exact_approval_missing"},
		{"bot", "independent_exact_approval_missing"},
		{"author", "reviewer_is_pull_author"},
		{"bot-merge", "merge_attribution_unconfirmed"},
		{"moved-pr", "merge_changed_during_readback"},
		{"changed-reviews", "review_inventory_changed"},
		{"wrong-merge", "exact_merge_unconfirmed"},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			mergedAt := observedTime.Add(-time.Hour)
			target := HumanMergeTarget{Scope: contracts.Scope{ProjectID: "project", RepositoryID: "repo", SourceID: "source"},
				Settings: contracts.SHA256([]byte("settings")), Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 9007199254740993},
				Branch: "main", PullID: 901, PullNumber: 3, Head: headSHA, Merge: newSHA, ReviewerID: 45}
			var pullReads, inventoryReads atomic.Int32
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.Header.Get("Authorization") != "" {
					t.Errorf("merge readback used privileges or requested a mutation")
				}
				repo := map[string]any{"id": target.Repository.ID, "full_name": "fixture/example",
					"private": false, "disabled": false, "archived": false, "visibility": "public"}
				var result any
				switch r.URL.Path {
				case testRepo:
					result = repo
				case testRepo + "/pulls/3":
					author, merger, merge := uint64(46), "User", target.Merge
					n := pullReads.Add(1)
					if scenario.name == "author" {
						author = target.ReviewerID
					}
					if scenario.name == "bot-merge" {
						merger = "Bot"
					}
					if scenario.name == "wrong-merge" || scenario.name == "moved-pr" && n == 2 {
						merge = baseSHA
					}
					if scenario.name == "legacy-exact" || scenario.name == "legacy-conflict" || scenario.name == "missing-merge-id" {
						merge = ""
					}
					result = map[string]any{"id": target.PullID, "number": target.PullNumber, "merged": true, "state": "closed",
						"merged_at": mergedAt, "merge_commit_sha": merge, "user": map[string]any{"id": author, "type": "Bot"},
						"merged_by": map[string]any{"id": 47, "type": merger},
						"base":      map[string]any{"ref": "main", "repo": repo},
						"head":      map[string]any{"sha": target.Head, "repo": repo}}
				case testRepo + "/pulls/3/reviews":
					n := inventoryReads.Add(1)
					commit, actor, kind, when := target.Head, target.ReviewerID, "User", mergedAt.Add(-time.Minute)
					switch scenario.name {
					case "ambiguous-time":
						when = mergedAt
					case "late-approval":
						when = mergedAt.Add(time.Minute)
					case "old-head":
						commit = baseSHA
					case "unrelated-reviewer":
						actor++
					case "bot":
						kind = "Bot"
					}
					makeReview := func(id uint64, state string, timestamp time.Time) map[string]any {
						return map[string]any{"id": id, "state": state, "commit_id": commit,
							"submitted_at": timestamp, "pull_request_url": "https://" + r.Host + testRepo + "/pulls/3",
							"body": "review canary must not appear in approval readback", "user": map[string]any{"id": actor, "type": kind}}
					}
					rows := []any{makeReview(90, "APPROVED", when)}
					if scenario.name == "withdrawn" || scenario.name == "changed-reviews" && n == 2 {
						rows = append(rows, makeReview(91, "CHANGES_REQUESTED", mergedAt.Add(-time.Second)))
					}
					if scenario.name == "post-merge-comment" {
						rows = append(rows, makeReview(91, "COMMENTED", mergedAt.Add(time.Minute)))
					}
					result = rows
				default:
					t.Errorf("unexpected endpoint %s", r.URL.Path)
					http.NotFound(w, r)
				}
				if result != nil {
					_ = json.NewEncoder(w).Encode(result)
				}
			}))
			t.Cleanup(server.Close)
			var readLegacy readMergeOwnerAPI
			if scenario.name == "legacy-exact" || scenario.name == "legacy-conflict" {
				readLegacy = func(_ context.Context, path string, output any) bool {
					if path != testRepo+"/pulls/3" {
						t.Errorf("unexpected owner-only endpoint: %s", path)
						return false
					}
					legacy := output.(*humanMergePull)
					merged := true
					legacy.ID, legacy.Number, legacy.State, legacy.Merged = target.PullID, target.PullNumber, "closed", &merged
					legacy.Base = gitRef{Ref: target.Branch, Repo: repository{ID: target.Repository.ID, FullName: "fixture/example"}}
					legacy.Head = gitRef{SHA: target.Head, Repo: repository{ID: target.Repository.ID}}
					legacy.MergedAt, legacy.MergeCommit = &mergedAt, target.Merge
					legacy.Author, legacy.MergedBy = appAccount{ID: 46, Type: "Bot"}, appAccount{ID: 47, Type: "User"}
					if scenario.name == "legacy-conflict" {
						legacy.Head.SHA = baseSHA
					}
					return true
				}
			}
			out, err := observeHumanMerge(t.Context(), &probe{client: server.Client(), origin: server.URL}, target, readLegacy, func() time.Time { return observedTime })
			if err != nil || out.Reason != scenario.reason {
				t.Fatalf("unexpected readback: %+v %v", out, err)
			}
			if scenario.reason == "" {
				expectedIdentity := "public_pull"
				if scenario.name == "legacy-exact" {
					expectedIdentity = "authenticated_legacy_pull"
				}
				if out.MergeIdentity != expectedIdentity || out.State != "approval_observed" || out.Approval == nil || out.Approval.ID != 90 ||
					out.AuthorID != 46 || out.MergedByID != 47 || out.Approval.BodySHA256 != "" {
					t.Fatalf("exact approval and human merger were not retained: %+v", out)
				}
			} else if out.State != "hold" || out.Approval != nil {
				t.Fatalf("incomplete evidence produced approval: %+v", out)
			}
		})
	}
}
