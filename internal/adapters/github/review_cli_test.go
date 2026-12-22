package github

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReviewCLIOnlyBuildsScopedGETs(t *testing.T) {
	r := reviewReader{binary: "/tmp/fixture/gh", home: "/home/operator", root: testRepo}
	for _, path := range []string{"https://github.com", testRepo + "-other", testRepo + "/../other", testRepo + "/%2e%2e/other", testRepo + "/%252e%252e", testRepo + "/{branch}", testRepo + "//pulls", testRepo + "/pulls#fragment", "/user"} {
		if r.command(t.Context(), path) != nil {
			t.Fatalf("unexpected path %q", path)
		}
	}
	for _, path := range []string{testRepo, testRepo + "/issues/7/timeline?per_page=100", testRepo + "/rules/branches/feature%2Ftopic", testRepo + "/commits/abc/check-runs?check_name=Review+code"} {
		cmd := r.command(t.Context(), path)
		if cmd == nil || cmd.Path != r.binary || cmd.Dir != "/tmp/fixture" || cmd.Stdin != nil || strings.Join(cmd.Args[1:7], " ") != "api --hostname github.com --method GET --include" || cmd.Args[len(cmd.Args)-1] != path {
			t.Fatalf("unexpected command for %s", path)
		}
		for _, key := range []string{"GH_TOKEN=", "GITHUB_TOKEN=", "GH_HOST=", "GH_CONFIG_DIR=", "HTTP_PROXY="} {
			if strings.Contains(strings.Join(cmd.Env, "\n"), key) {
				t.Fatal("inherited environment")
			}
		}
	}
	ctx := context.WithValue(t.Context(), reviewReadKey{}, r)
	p := probe{origin: apiOrigin}
	if _, why := p.get(ctx, "/other", nil); why != "review_path_out_of_scope" {
		t.Fatal(why)
	}
	p.origin = "https://example.org"
	if _, why := p.get(ctx, testRepo, nil); why != "review_origin_unconfirmed" {
		t.Fatal(why)
	}
}
func TestReviewCLIStatusHeadersAndBody(t *testing.T) {
	const header = "HTTP/2.0 200 OK\nX-Github-Request-Id: abc\r\nLink: <next>; rel=\"next\"\r\n"
	const body = `{"id":123}`
	var out appRepository
	h, why := decodeReviewRead([]byte(header+"\r\n"+body), &out)
	if why != "" || out.ID != 123 || !nextLink.MatchString(h.Get("Link")) {
		t.Fatalf("lost response or pagination: %v %s", h, why)
	}
	for _, wire := range []string{body, "HTTP/2.0 200 OK\n\n" + body, strings.Replace(header, "200", "403", 1) + "\r\n" + body, header + "Location: elsewhere\r\n\r\n" + body, header + "\r\n" + body + body, header + "\r\n" + strings.Repeat(" ", maxBody) + body, header + "\r\n" + `{"id":1,"id":2}`} {
		if _, why := decodeReviewRead([]byte(wire), &out); why == "" {
			t.Fatal("invalid response accepted")
		}
	}
}
func TestReviewCLIRejectsUnpinnedBinary(t *testing.T) {
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 1}
	if _, _, err := WithReviewCLI(t.Context(), repo, "gh", ""); err == nil {
		t.Fatal("accepted unpinned reader")
	}
}

func TestSignedReviewPreflightNeverFallsBack(t *testing.T) {
	// A missing executable must stop before any anonymous HTTP request.
	// There is deliberately no HTTP client in this test.
	r := reviewReader{binary: t.TempDir() + "/missing", home: t.TempDir(), root: testRepo}
	ctx := context.WithValue(t.Context(), reviewReadKey{}, r)
	api := appScopeHTTP{origin: apiOrigin}
	for _, tc := range []struct{ method, path, body, want string }{
		{"GET", testRepo, "", "review_cli_unavailable"},
		{"GET", testRepo + "/installation", "", "review_path_out_of_scope"},
		{"GET", "/repos/other/repo", "", "review_path_out_of_scope"},
		{"POST", testRepo, "{}", "review_path_out_of_scope"},
		{"GET", testRepo, "{}", "review_path_out_of_scope"},
	} {
		if _, status, reason := api.request(ctx, tc.method, tc.path, "", tc.body, 200, &appRepository{}); status != 0 || reason != tc.want {
			t.Fatalf("%s: %d %s", tc.path, status, reason)
		}
	}
	if api.count != 1 {
		t.Fatal("unexpected public read count")
	}
}

func TestSignedReviewPreflightKeepsAppTrafficSeparate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Header.Get("Authorization") == "" || req.URL.Path != testRepo+"/installation" {
			t.Error("expected independent App request")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()
	ctx := context.WithValue(t.Context(), reviewReadKey{}, reviewReader{root: testRepo})
	api := appScopeHTTP{origin: server.URL, client: server.Client()}
	if _, status, reason := api.request(ctx, "GET", testRepo+"/installation", "fixture", "", 200, nil); status != 200 || reason != "" {
		t.Fatalf("App read incorrectly routed: %d %s", status, reason)
	}
	if _, _, reason := api.request(ctx, "GET", testRepo, "", "", 200, nil); reason != "review_path_out_of_scope" {
		t.Fatal("accepted alternate public origin")
	}
}

func TestPinnedMergeOwnerReads(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	r := reviewReader{binary: "/tmp/pinned/gh", home: "/home/operator", root: testRepo}
	ctx := context.WithValue(t.Context(), reviewReadKey{}, r)
	for _, tc := range []struct{ path, version, contributor string }{
		{testRepo + "/pulls/3", "2022-11-28", ""},
		{testRepo + "/rulesets/1?includes_parents=true", apiVersion, ""},
		{"/users/fixture%5Bbot%5D", apiVersion, "fixture[bot]"},
	} {
		if _, err := mergeOwnerCLI(ctx, tc.version, tc.contributor); err != nil {
			t.Fatal(err)
		}
		cmd := r.ownerCommand(ctx, tc.path, tc.version, tc.contributor)
		if cmd == nil || cmd.Path != r.binary || !strings.Contains(strings.Join(cmd.Args, " "), "X-GitHub-Api-Version: "+tc.version) || cmd.Args[len(cmd.Args)-1] != tc.path {
			t.Fatalf("unexpected pinned command for %s", tc.path)
		}
	}
	if r.ownerCommand(ctx, "/users/other", apiVersion, "fixture") != nil || r.command(ctx, "/users/fixture") != nil ||
		r.ownerCommand(ctx, testRepo+"-other/pulls/3", "2022-11-28", "") != nil ||
		r.ownerCommand(ctx, "/users/fixture", "2022-11-28", "fixture") != nil {
		t.Fatal("expanded owner read scope")
	}
}
