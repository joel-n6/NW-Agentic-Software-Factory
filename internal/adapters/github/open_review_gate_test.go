package github

import (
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

func TestOpenReviewGateChecksExactReadyPRAndBothRefs(t *testing.T) {
	for _, tc := range []struct {
		name, branchTip, headRef, changeFrom, changeTo string
		ok                                             bool
	}{
		{name: "exact", branchTip: baseSHA, headRef: headSHA, ok: true},
		{name: "base advanced", branchTip: newSHA, headRef: headSHA},
		{name: "head advanced", branchTip: baseSHA, headRef: newSHA},
		{name: "PR closed", branchTip: baseSHA, headRef: headSHA, changeFrom: `"state":"open"`, changeTo: `"state":"closed"`},
		{name: "PR returned to draft", branchTip: baseSHA, headRef: headSHA, changeFrom: `"draft":false`, changeTo: `"draft":true`},
		{name: "different pull", branchTip: baseSHA, headRef: headSHA, changeFrom: `"id":48`, changeTo: `"id":49`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, pr := inputs(t)
			repo := contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}
			id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}
			s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case testRepo:
					fmt.Fprint(w, `{"id":9007199254740993,"full_name":"fixture/example",
						"archived":false,"disabled":false,"private":false,"visibility":"public"}`)
				case testRepo + "/branches/main":
					fmt.Fprintf(w, `{"name":"main","protected":true,"commit":{"sha":%q}}`, tc.branchTip)
				case testRepo + "/rules/branches/main":
					fmt.Fprint(w, `[{"type":"pull_request","parameters":{"allowed_merge_methods":["squash"]}}]`)
				case testRepo + "/pulls/3":
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					fmt.Fprint(w, strings.Replace(body, tc.changeFrom, tc.changeTo, 1))
				case testRepo + "/git/ref/heads/fixture/change":
					fmt.Fprintf(w, `{"ref":"refs/heads/fixture/change","object":{"sha":%q,"type":"commit"}}`, tc.headRef)
				default:
					t.Errorf("unexpected PR review read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer s.Close()
			p := &probe{client: s.Client(), origin: s.URL}
			if err := confirmOpenReviewPull(t.Context(), p, repo, "main", "squash", id); (err == nil) != tc.ok {
				t.Fatalf("unexpected pull review preflight: %v", err)
			}
		})
	}
}

func TestOpenIndependentReviewRequiresCurrentApprovalFromPinnedNonAuthor(t *testing.T) {
	for _, test := range []struct {
		name          string
		approvalState string
		reviewerID    uint64
		changeHead    bool
		staleApproval bool
		pass          bool
	}{
		{name: "exact approval", approvalState: "APPROVED", reviewerID: 72, pass: true},
		{name: "pull author", approvalState: "APPROVED", reviewerID: 73},
		{name: "different account", approvalState: "APPROVED", reviewerID: 74},
		{name: "dismissed", approvalState: "DISMISSED", reviewerID: 72},
		{name: "changes requested", approvalState: "CHANGES_REQUESTED", reviewerID: 72},
		{name: "outdated approval", approvalState: "APPROVED", reviewerID: 72, staleApproval: true},
		{name: "pull changed during review", approvalState: "APPROVED", reviewerID: 72, changeHead: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			e, target := inputs(t)
			repo := contracts.PublicGitHubRepository{Owner: target.Owner, Name: target.Repository, ID: target.RepositoryID}
			expected := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: target.DraftID, PullNumber: target.DraftNumber,
				Base: baseSHA, Head: headSHA}
			prPath := testRepo + "/pulls/3"
			var pulls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case prPath:
					count := pulls.Add(1)
					body := strings.Replace(wirePR(), `"draft":true`, `"draft":false`, 1)
					if test.changeHead && count > 1 {
						body = strings.Replace(body, headSHA, newSHA, 1)
					}
					fmt.Fprint(w, strings.TrimSuffix(body, "}")+`,"user":{"id":73,"login":"author","type":"User"}}`)
				case prPath + "/reviews":
					submitted := observedTime.Add(-time.Minute)
					review := reviewResponse{ID: 1, State: test.approvalState, Commit: headSHA,
						PullURL: "http://" + r.Host + prPath, SubmittedAt: &submitted}
					review.User.ID, review.User.Type = 72, "User"
					if test.staleApproval {
						review.Commit = newSHA
					}
					if err := json.NewEncoder(w).Encode([]reviewResponse{review}); err != nil {
						t.Error(err)
					}
				default:
					t.Errorf("unexpected reviewer read: %s", r.URL.Path)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			p := &probe{client: server.Client(), origin: server.URL}
			reviewer := contracts.GitHubReviewer{Login: "reviewer", ID: test.reviewerID}
			got, err := confirmOpenReviewApproval(t.Context(), p, repo, "main", expected, reviewer, func() time.Time { return observedTime })
			if (err == nil) != test.pass || (got.ID == 1 && got.CommitSHA == headSHA && got.ReviewerID == 72) != test.pass {
				t.Fatalf("unexpected reviewer gate: %+v %v", got, err)
			}
		})
	}
}

func TestSoloPathHold(t *testing.T) {
	e, pr := inputs(t)
	repo := contracts.PublicGitHubRepository{Owner: pr.Owner, Name: pr.Repository, ID: pr.RepositoryID}
	id := contracts.ReviewPullIdentity{Scope: e.Scope, PullID: pr.DraftID, PullNumber: pr.DraftNumber, Base: baseSHA, Head: headSHA}
	owner := contracts.GitHubReviewer{Login: "owner", ID: 10}
	for _, tc := range []struct {
		name, files                             string
		count                                   int
		bot, defaultRoute, more, moved, allowed bool
	}{
		{name: "unchanged default", defaultRoute: true, allowed: true},
		{name: "publisher needs human", bot: true, allowed: true},
		{name: "ordinary", count: 1, files: `[{"filename":"src/main.go","status":"modified"}]`, allowed: true},
		{name: "prefix sibling", count: 1, files: `[{"filename":".github/workflows-old/a","status":"added"}]`, allowed: true},
		{name: "directory", count: 1, files: `[{"filename":".github/workflows/build.yml","status":"modified"}]`},
		{name: "delete", count: 1, files: `[{"filename":"go.mod","status":"removed"}]`},
		{name: "rename out", count: 1, files: `[{"filename":"new","previous_filename":"go.mod","status":"renamed"}]`},
		{name: "rename in", count: 1, files: `[{"filename":"go.mod","previous_filename":"old","status":"renamed"}]`},
		{name: "incomplete rename", count: 1, files: `[{"filename":"new","status":"renamed"}]`},
		{name: "unknown", count: 1, files: `[{"filename":"new","status":"unknown"}]`},
		{name: "duplicate", count: 2, files: `[{"filename":"a","status":"added"},{"filename":"a","status":"added"}]`},
		{name: "partial", count: 2, files: `[{"filename":"a","status":"added"}]`},
		{name: "paged", count: 1, files: `[{"filename":"a","status":"added"}]`, more: true},
		{name: "new head", count: 1, files: `[{"filename":"a","status":"added"}]`, moved: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := []string{"go.mod", ".github/workflows"}
			if tc.defaultRoute {
				paths = nil
			}
			var reads atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.RequestURI() {
				case testRepo + "/pulls/3":
					author := `{"id":10,"login":"owner","type":"User"}`
					if tc.bot {
						author = `{"id":11,"login":"writer","type":"Bot"}`
					}
					body := strings.Replace(wirePR(), `"draft":true`, fmt.Sprintf(`"draft":false,"user":%s,"changed_files":%d`, author, tc.count), 1)
					if reads.Add(1) > 1 && tc.moved {
						body = strings.Replace(body, headSHA, newSHA, 1)
					}
					fmt.Fprint(w, body)
				case testRepo + "/pulls/3/files?per_page=100":
					if tc.bot || tc.defaultRoute {
						t.Error("unneeded file read")
					}
					if tc.more {
						w.Header().Set("Link", "next")
					}
					fmt.Fprint(w, tc.files)
				default:
					t.Error(r.URL)
					http.NotFound(w, r)
				}
			}))
			defer server.Close()
			self, err := soloRoute(t.Context(), &probe{client: server.Client(), origin: server.URL}, repo, "main", id, owner, paths)
			if (err == nil) != tc.allowed || self != (tc.allowed && !tc.bot) {
				t.Fatalf("maintainer route %t, err %v", self, err)
			}
		})
	}
}
