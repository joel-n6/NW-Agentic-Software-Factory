package github

import (
	"context"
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
