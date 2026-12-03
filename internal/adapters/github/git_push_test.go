//go:build darwin || linux

package github

import (
	"bufio"
	"bytes"
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/textproto"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const (
	syntheticPushToken = "synthetic-contents-write-token"
	syntheticPushBlob  = "Exact candidate bytes.\n"
)

func TestGitPushCandidateTransport(t *testing.T) {
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) {
			for _, test := range []struct {
				name, existing, expect string
				postCount              int32
				loseResponse           bool
				cancelPush             bool
			}{
				{name: "new branch", expect: "new_ref_acknowledged", postCount: 1},
				{name: "conflicting existing branch", existing: "base", expect: "unconfirmed"},
				{name: "already exact branch", existing: "candidate", expect: "already_current"},
				{name: "response lost after write", expect: "unconfirmed", postCount: 1, loseResponse: true},
				{name: "cancel active HTTPS helper", expect: "unconfirmed", postCount: 1, cancelPush: true},
			} {
				t.Run(test.name, func(t *testing.T) {
					dir, repo, base, candidate := newGitPushFixture(t, format)
					target := Target{Owner: "fixture", Repository: "example", RepositoryID: 53, HeadRepositoryID: 53,
						BaseBranch: "main", BaseSHA: base, HeadBranch: "factory-fixture/nested/candidate", HeadSHA: candidate}
					ref := "refs/heads/" + target.HeadBranch
					if test.existing == "base" {
						fixtureGit(t, repo, nil, "update-ref", ref, base)
					}
					if test.existing == "candidate" {
						fixtureGit(t, repo, nil, "fetch", "--quiet", filepath.Join(dir, "source.git"), "refs/heads/local-candidate")
						fixtureGit(t, repo, nil, "update-ref", ref, candidate)
					}
					var requests, posts atomic.Int32
					canceled := make(chan struct{})
					state, cancel := context.WithCancel(t.Context())
					defer cancel()
					origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
						requests.Add(1)
						if test.cancelPush && r.Method == http.MethodPost {
							posts.Add(1)
							// Read the full body before waiting for the transport
							// to close so the server can observe cancellation.
							body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
							if err != nil || len(body) == 0 {
								t.Error("request did not reach the HTTPS helper")
							}
							cancel()
							select {
							case <-r.Context().Done():
								close(canceled)
							case <-time.After(2 * time.Second):
								t.Error("canceled Git left its HTTPS connection open")
							}
							return
						}
						if r.Method == http.MethodPost {
							posts.Add(1)
						}
						response := httptest.NewRecorder()
						serveFixtureGit(t, dir, response, r)
						if r.Method == http.MethodPost && test.loseResponse {
							if response.Code != http.StatusOK {
								t.Errorf("backend refused the test push: %d", response.Code)
							}
							panic(http.ErrAbortHandler)
						}
						for key, values := range response.Header() {
							w.Header()[key] = values
						}
						w.WriteHeader(response.Code)
						_, _ = w.Write(response.Body.Bytes())
					}))
					defer origin.Close()
					ca := filepath.Join(dir, "ca.pem")
					writeFixtureCA(t, origin, ca)
					got := pushGitCandidateAt(state, filepath.Join(dir, "source.git"), target, format, syntheticPushToken, origin.URL, ca)
					if got.State != test.expect || !got.ProcessStarted || posts.Load() != test.postCount || requests.Load() == 0 {
						t.Errorf("push outcome %+v, requests %d, POSTs %d", got, requests.Load(), posts.Load())
					}
					if test.cancelPush {
						select {
						case <-canceled:
						case <-time.After(3 * time.Second):
							t.Fatal("Git HTTPS helper did not stop on cancellation")
						}
						if refs := fixtureGit(t, repo, nil, "for-each-ref", "--format=%(refname)", "refs/heads"); refs != "refs/heads/main\n" {
							t.Fatalf("canceling before receive-pack changed refs: %q", refs)
						}
						return
					}
					if tip := fixtureGit(t, repo, nil, "rev-parse", "refs/heads/main"); tip != base+"\n" {
						t.Fatalf("push modified protected main: %s", tip)
					}
					wantTip := candidate
					if test.existing == "base" {
						wantTip = base
					}
					if tip := fixtureGit(t, repo, nil, "rev-parse", ref); tip != wantTip+"\n" {
						t.Fatalf("unexpected remote head %s, want %s", tip, wantTip)
					}
					if wantTip == candidate {
						if fixtureGit(t, filepath.Join(dir, "source.git"), nil, "cat-file", "commit", candidate) !=
							fixtureGit(t, repo, nil, "cat-file", "commit", candidate) {
							t.Fatal("push changed the exact commit bytes")
						}
						if blob := fixtureGit(t, repo, nil, "cat-file", "blob", candidate+":candidate.txt"); blob != syntheticPushBlob {
							t.Fatalf("push changed the candidate blob: %q", blob)
						}
					}
					if refs := fixtureGit(t, repo, nil, "for-each-ref", "--format=%(refname)", "refs/heads", "refs/tags"); refs != ref+"\nrefs/heads/main\n" {
						t.Fatalf("push affected unrelated refs: %q", refs)
					}
				})
			}
		})
	}
}

func TestGitPushRejectsDivergentObjectFormat(t *testing.T) {
	dir, _, base, candidate := newGitPushFixture(t, "sha1")
	target := Target{Owner: "fixture", Repository: "example", RepositoryID: 53, HeadRepositoryID: 53,
		BaseBranch: "main", BaseSHA: base, HeadBranch: "factory-fixture/candidate", HeadSHA: candidate}
	got := pushGitCandidateAt(t.Context(), filepath.Join(dir, "source.git"), target, "sha256", syntheticPushToken, "https://invalid.example", "")
	if got != (GitPushObservation{State: "not_attempted", Reason: "git_object_store_format_unconfirmed"}) {
		t.Fatalf("unexpected result: %+v", got)
	}
	target.HeadSHA = candidate[:10]
	got = pushGitCandidateAt(t.Context(), filepath.Join(dir, "source.git"), target, "sha1", syntheticPushToken, "https://invalid.example", "")
	if got != (GitPushObservation{State: "not_attempted", Reason: "git_candidate_unconfirmed"}) {
		t.Fatalf("abbreviated commit reached the push: %+v", got)
	}
}

func TestGitPushNeverFollowsRedirect(t *testing.T) {
	dir, _, base, candidate := newGitPushFixture(t, "sha1")
	target := Target{Owner: "fixture", Repository: "example", RepositoryID: 53, HeadRepositoryID: 53,
		BaseBranch: "main", BaseSHA: base, HeadBranch: "factory-fixture/candidate", HeadSHA: candidate}
	var originCalls, redirectedCalls atomic.Int32
	afterRedirect := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		redirectedCalls.Add(1)
		http.Error(w, "must not reach redirected origin", http.StatusForbidden)
	}))
	defer afterRedirect.Close()
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		originCalls.Add(1)
		username, token, ok := r.BasicAuth()
		if !ok || username != "x-access-token" || token != syntheticPushToken {
			t.Error("original GitHub fixture did not receive the scoped credential")
		}
		http.Redirect(w, r, afterRedirect.URL+r.URL.RequestURI(), http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	ca := filepath.Join(dir, "ca.pem")
	writeFixtureCA(t, origin, ca)
	got := pushGitCandidateAt(t.Context(), filepath.Join(dir, "source.git"), target, "sha1", syntheticPushToken, origin.URL, ca)
	if got.State != "unconfirmed" || !got.ProcessStarted || originCalls.Load() != 1 || redirectedCalls.Load() != 0 {
		t.Fatalf("unexpected redirect result %+v, origin %d, destination %d", got, originCalls.Load(), redirectedCalls.Load())
	}
}

func writeFixtureCA(t *testing.T, server *httptest.Server, ca string) {
	t.Helper()
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})
	if err := os.WriteFile(ca, cert, 0o600); err != nil {
		t.Fatal(err)
	}
}

func newGitPushFixture(t *testing.T, format string) (string, string, string, string) {
	t.Helper()
	dir := t.TempDir()
	source := filepath.Join(dir, "source.git")
	repo := filepath.Join(dir, "fixture", "example.git")
	for _, path := range []string{source, repo} {
		if err := os.MkdirAll(path, 0o700); err != nil {
			t.Fatal(err)
		}
		fixtureGit(t, path, nil, "init", "--bare", "--quiet", "--template=", "--object-format="+format, "--initial-branch=main")
	}
	tree := strings.TrimSpace(fixtureGit(t, source, nil, "mktree"))
	base := strings.TrimSpace(fixtureGit(t, source, strings.NewReader("Base\n"), "commit-tree", tree))
	blob := strings.TrimSpace(fixtureGit(t, source, strings.NewReader(syntheticPushBlob), "hash-object", "-w", "--stdin"))
	nextTree := strings.TrimSpace(fixtureGit(t, source, strings.NewReader("100644 blob "+blob+"\tcandidate.txt\n"), "mktree"))
	candidate := strings.TrimSpace(fixtureGit(t, source, strings.NewReader("Candidate\n\nExact multiline bytes.\n"), "commit-tree", nextTree, "-p", base))
	fixtureGit(t, source, nil, "update-ref", "refs/heads/main", base)
	fixtureGit(t, source, nil, "update-ref", "refs/heads/local-candidate", candidate)
	fixtureGit(t, source, nil, "update-ref", "refs/heads/unrelated", candidate)
	fixtureGit(t, source, nil, "tag", "-a", "unrelated-tag", "-m", "Unrelated tag", candidate)
	fixtureGit(t, repo, nil, "fetch", "--quiet", source, "refs/heads/main")
	fixtureGit(t, repo, nil, "update-ref", "refs/heads/main", base)
	return dir, repo, base, candidate
}

func fixtureGit(t *testing.T, dir string, input io.Reader, args ...string) string {
	t.Helper()
	command := exec.CommandContext(t.Context(), gitPushBinary, args...)
	command.Dir, command.Stdin = dir, input
	command.Env = []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_AUTHOR_EMAIL=fixture@example.invalid", "GIT_COMMITTER_EMAIL=fixture@example.invalid",
		"GIT_AUTHOR_NAME=Factory fixture", "GIT_COMMITTER_NAME=Factory fixture",
		"GIT_AUTHOR_DATE=2026-12-03T17:00:00Z", "GIT_COMMITTER_DATE=2026-12-03T17:00:00Z",
	}
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("git fixture %v: %s: %v", args, output, err)
	}
	return string(output)
}

func serveFixtureGit(t *testing.T, dir string, w http.ResponseWriter, r *http.Request) {
	t.Helper()
	username, password, ok := r.BasicAuth()
	if !ok || username != "x-access-token" || password != syntheticPushToken || r.TLS == nil ||
		r.Proto != "HTTP/1.1" || !r.Close || r.Header.Get("Cookie") != "" || r.Header.Get("Proxy-Authorization") != "" {
		t.Error("unexpected Git transport or credential")
		http.Error(w, "not authorized", http.StatusForbidden)
		return
	}
	path := r.URL.Path
	if !(path == "/fixture/example.git/info/refs" && r.Method == http.MethodGet && r.URL.RawQuery == "service=git-receive-pack" ||
		path == "/fixture/example.git/git-receive-pack" && r.Method == http.MethodPost && r.URL.RawQuery == "") {
		t.Errorf("unexpected Git HTTP request: %s %s", r.Method, path)
		http.NotFound(w, r)
		return
	}
	input, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err != nil {
		t.Errorf("cannot read backend input: %v", err)
		http.Error(w, "bad input", http.StatusBadRequest)
		return
	}
	command := exec.CommandContext(r.Context(), gitPushBinary, "http-backend")
	command.Dir, command.Stdin = dir, bytes.NewReader(input)
	command.Env = []string{
		"PATH=/usr/bin:/bin", "LC_ALL=C", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1", "PATH_INFO=" + path, "REQUEST_METHOD=" + r.Method,
		"QUERY_STRING=" + r.URL.RawQuery, "CONTENT_TYPE=" + r.Header.Get("Content-Type"),
		"CONTENT_LENGTH=" + strconv.Itoa(len(input)), "REMOTE_USER=x-access-token", "REMOTE_ADDR=127.0.0.1",
	}
	output, err := command.Output()
	if err != nil {
		t.Errorf("git http-backend failed: %v", err)
		http.Error(w, "backend failure", http.StatusInternalServerError)
		return
	}
	body := bufio.NewReader(bytes.NewReader(output))
	headers, err := textproto.NewReader(body).ReadMIMEHeader()
	if err != nil {
		t.Errorf("cannot decode git http-backend headers: %v", err)
		http.Error(w, "invalid backend response", http.StatusInternalServerError)
		return
	}
	status := http.StatusOK
	if value := headers.Get("Status"); value != "" {
		code, _, _ := strings.Cut(value, " ")
		status, err = strconv.Atoi(code)
		if err != nil || status < 100 || status > 599 {
			t.Errorf("invalid git http-backend status %q", value)
			status = http.StatusInternalServerError
		}
		headers.Del("Status")
	}
	for key, values := range headers {
		w.Header()[key] = values
	}
	w.WriteHeader(status)
	_, _ = io.Copy(w, body)
}
