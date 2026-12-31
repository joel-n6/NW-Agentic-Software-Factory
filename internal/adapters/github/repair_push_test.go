//go:build darwin || linux

package github

import (
	"net/http"
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestRepairPush(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			for _, name := range []string{"exact", "lost response", "already corrected", "deleted", "moved to base", "race", "wrong parent", "merge commit", "wrong branch", "no pull", "short parent", "first exact", "first race", "first lost response", "first existing", "first current", "first unrelated", "first wrong branch", "first missing base"} {
				t.Run(name, func(t *testing.T) {
					dir, repo, base, old := newGitPushFixture(t, format)
					source := filepath.Join(dir, "source.git")
					ref := "refs/heads/" + trialBranch(66)
					fixtureGit(t, repo, nil, "fetch", "--quiet", source, "refs/heads/local-candidate")
					fixtureGit(t, repo, nil, "update-ref", "refs/heads/"+TrialBase, base)
					args := []string{"commit-tree", base + "^{tree}", "-p", old}
					if name == "wrong parent" {
						args[3] = base
					}
					if name == "merge commit" {
						args = append(args, "-p", base)
					}
					next := strings.TrimSpace(fixtureGit(t, source, strings.NewReader("Correction\n"), args...))
					scope := TrialWriteScope{Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 53}, Issue: 66, Branch: trialBranch(66), Base: base, Publisher: 37, Criteria: contracts.SHA256([]byte("criteria"))}
					pull := contracts.ReviewPullIdentity{Scope: contracts.Scope{ProjectID: "fixture", RepositoryID: "example", SourceID: "github"}, PullID: 83, PullNumber: 11, Base: base, Head: old}
					tip, want, state, count := old, old, "not_attempted", int32(0)
					first := strings.HasPrefix(name, "first ")
					candidate := old
					if first {
						tip, want = "", ""
					}
					switch name {
					case "first exact":
						want, state, count = old, "new_ref_acknowledged", 1
					case "first lost response":
						want, state, count = old, "unconfirmed", 1
					case "first race":
						want, state, count = base, "unconfirmed", 1
					case "first existing":
						tip, want, state = base, base, "unconfirmed"
					case "first current":
						tip, want, state = old, old, "already_current"
					case "first unrelated":
						candidate = next
					case "first wrong branch":
						scope.Branch = "main"
					case "first missing base":
						scope.Base = ""
					case "exact":
						want, state, count = next, "fast_forward_acknowledged", 1
					case "lost response":
						want, state, count = next, "unconfirmed", 1
					case "race":
						want, state, count = base, "unconfirmed", 1
					case "deleted":
						tip, want, state = "", "", "unconfirmed"
					case "moved to base":
						tip, want, state = base, base, "unconfirmed"
					case "already corrected":
						fixtureGit(t, source, nil, "update-ref", "refs/heads/next", next)
						fixtureGit(t, repo, nil, "fetch", "--quiet", source, "refs/heads/next")
						tip, want, state = next, next, "already_current"
					case "wrong branch":
						scope.Branch = trialBranch(67)
					case "no pull":
						pull.PullNumber = 0
					case "short parent":
						pull.Head = old[:len(old)-1]
					}
					if tip != "" {
						fixtureGit(t, repo, nil, "update-ref", ref, tip)
					}
					var requests, posts atomic.Int32
					server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						requests.Add(1)
						if r.Method == http.MethodPost {
							posts.Add(1)
							if name == "race" || name == "first race" {
								move := exec.CommandContext(r.Context(), gitPushBinary, "update-ref", ref, base, tip)
								move.Dir = repo
								move.Env = []string{"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"}
								if err := move.Run(); err != nil {
									t.Error(err)
									http.Error(w, "fixture update failed", 500)
									return
								}
							}
							if name == "lost response" || name == "first lost response" {
								serveFixtureGit(t, dir, httptest.NewRecorder(), r)
								panic(http.ErrAbortHandler)
							}
						}
						serveFixtureGit(t, dir, w, r)
					}))
					defer server.Close()
					ca := filepath.Join(dir, "ca.pem")
					writeFixtureCA(t, server, ca)
					var got GitPushObservation
					if first {
						got = pushFirstRepairAt(t.Context(), source, scope, candidate, format, syntheticPushToken, server.URL, ca)
					} else {
						got = pushRepairAt(t.Context(), source, scope, pull, next, format, syntheticPushToken, server.URL, ca)
					}
					if got.State != state || posts.Load() != count || got.ProcessStarted != (state != "not_attempted") || state == "not_attempted" && requests.Load() != 0 {
						t.Errorf("got %+v with %d requests, %d POSTs, want %s and %d POSTs", got, requests.Load(), posts.Load(), state, count)
					}
					refs := "refs/heads/" + TrialBase + " " + base + "\n"
					if want != "" {
						refs += ref + " " + want + "\n"
					}
					refs += "refs/heads/main " + base + "\n"
					if actual := fixtureGit(t, repo, nil, "for-each-ref", "--format=%(refname) %(objectname)"); actual != refs {
						t.Errorf("refs %q want %q", actual, refs)
					}
				})
			}
		})
	}
}

func TestRepairPushAcknowledgement(t *testing.T) {
	const ref = "abcdef:refs/heads/test"
	for summary, want := range map[string]byte{"1234..abcd": ' ', "1234..ffff": 0, "ffff..abcd": 0, "1234...abcd": 0, "1234..abcd (forced update)": 0} {
		if got := pushAcknowledgement(" \t"+ref+"\t"+summary+"\n", ref, "123456", "abcdef"); got != want {
			t.Errorf("%s: got %q, want %q", summary, got, want)
		}
	}
}
