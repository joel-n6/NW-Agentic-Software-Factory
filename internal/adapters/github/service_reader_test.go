package github

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func readerFixture() ReaderBinding {
	return ReaderBinding{ServiceUID: 488, Issue: 70, PublisherSlug: "trial-publisher", Repository: contracts.PublicGitHubRepository{Owner: "fixture", Name: "example", ID: 12}, Reader: ServiceReader{App: AppInstallationTarget{SchemaVersion: contracts.Version, AppID: 19, InstallationID: 93, AccountID: 42}, PublicSHA256: contracts.SHA256([]byte("public")), BinarySHA256: contracts.SHA256([]byte("binary"))}}
}
func TestServiceReadPaths(t *testing.T) {
	b := readerFixture()
	if !b.valid() {
		t.Fatal("fixture rejected")
	}
	root := "/repos/fixture/example"
	for _, suffix := range []string{"", "/branches/" + url.PathEscape(TrialBase), "/rules/branches/" + url.PathEscape(TrialBase) + "?per_page=100", "/issues/70", "/git/matching-refs/heads/joel/unattended-69-candidate-70", "/issues/73/timeline?per_page=100", "/pulls/73", "/pulls/73/reviews?per_page=100", "/pulls/73/files?per_page=100", "/git/ref/heads/joel/unattended-69-candidate-70", "/contents/" + TrialFile + "?ref=" + headSHA, "/git/trees/" + headSHA + "?recursive=1", "/commits/" + headSHA, "/commits/" + headSHA + "/check-suites?per_page=1", "/commits/" + headSHA + "/check-runs?filter=all&per_page=100", "/commits/" + headSHA + "/check-runs?app_id=12&check_name=Factory+Review+Policy&filter=all&page=1&per_page=50"} {
		if !b.allows(root + suffix) {
			t.Fatal(suffix)
		}
	}
	if !b.allows("/users/" + url.PathEscape("trial-publisher[bot]")) {
		t.Fatal("bot")
	}
	for _, p := range []string{"/users/other", "/graphql", root + "/../other", root + "/issues/71", root + "/git/matching-refs/heads/joel/unattended-69-candidate-71", root + "/git/matching-refs/heads/", root + "/pulls/1?x=1", root + "/pulls/%2e%2e", root + "/contents/other?ref=" + headSHA, root + "-other", "https://api.github.com" + root, root + "/installation", root + "/git/ref/heads/main", root + "/branches/main", root + "/actions/secrets"} {
		if b.allows(p) {
			t.Fatal(p)
		}
	}
}
func TestServiceReaderSession(t *testing.T) {
	for _, tc := range []string{"valid", "wrong installation", "extra permission", "write token", "two repos", "failed read", "failed revocation", "wrong owner", "redirect", "unknown node"} {
		t.Run(tc, func(t *testing.T) {
			b := readerFixture()
			pin := b.Reader.App
			fx := newAppFixture(Target{Owner: b.Repository.Owner, Repository: b.Repository.Name, RepositoryID: b.Repository.ID}, pin, "contents")
			fx.repo["owner"].(map[string]any)["type"] = "User"
			fx.installation["target_type"] = "User"
			fx.inventory["repositories"] = []any{fx.repo}
			perms := func() map[string]string {
				return map[string]string{"contents": "read", "pull_requests": "read", "issues": "read", "checks": "read", "metadata": "read"}
			}
			fx.installation["permissions"] = perms()
			fx.mint["permissions"] = perms()
			switch tc {
			case "wrong installation":
				fx.installation["id"] = 20
			case "extra permission":
				fx.installation["permissions"].(map[string]string)["actions"] = "read"
			case "write token":
				fx.mint["permissions"].(map[string]string)["checks"] = "write"
			case "two repos":
				fx.inventory["total_count"] = 2
			case "wrong owner":
				fx.installation["target_id"] = 17
			}
			calls := 0
			revoked := false
			minted := false
			transport := rateLimitTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.Header.Get("Authorization") == "" || r.URL.Host != "api.github.com" {
					t.Fatal("anonymous or off-origin")
				}
				status := 200
				var result any
				switch r.Method + " " + r.URL.RequestURI() {
				case "GET /repos/fixture/example/installation":
					result = fx.installation
				case "POST /app/installations/93/access_tokens":
					minted = true
					status = 201
					result = fx.mint
				case "GET /installation/repositories?per_page=2":
					result = fx.inventory
				case "GET /repos/fixture/example":
					if tc == "failed read" {
						status = 403
					}
					if tc == "redirect" {
						status = 302
					}
					result = fx.repo
				case "DELETE /installation/token":
					revoked = true
					status = 204
					if tc == "failed revocation" {
						status = 500
					}
				default:
					t.Fatal("unexpected request")
				}
				raw, _ := json.Marshal(result)
				h := http.Header{}
				h.Set("X-GitHub-Request-Id", "fixture")
				return &http.Response{StatusCode: status, Header: h, Body: io.NopCloser(bytes.NewReader(raw))}, nil
			})
			api := &appScopeHTTP{origin: apiOrigin, client: &http.Client{Transport: transport}, now: func() time.Time { return observedTime }}
			var out bytes.Buffer
			request := `{"Path":"/repos/fixture/example"}`
			if tc == "unknown node" {
				request = `{"Node":"arbitrary"}`
			}
			err := b.session(context.Background(), api, strings.NewReader("eyJhbGciOiJSUzI1NiJ9.e30.YQ"), func(token string) error {
				return b.serve(t.Context(), api, token, strings.NewReader(request+"\n"), &out)
			})
			if (err == nil) != (tc == "valid") || revoked != minted || strings.Contains(out.String(), testAppToken) || calls == 0 {
				t.Fatalf("err %v minted %t revoked %t calls %d", err, minted, revoked, calls)
			}
			if (tc == "valid" || tc == "failed revocation") && !strings.Contains(out.String(), "fixture/example") {
				t.Fatal("missing response")
			}
			if tc != "valid" && tc != "failed revocation" && out.Len() != 0 {
				t.Fatal("returned unverified data")
			}
		})
	}
}

func TestMissingTrialRequests(t *testing.T) {
	event, summary, security, _, code := hostedTestEvents(t)
	rocket := code
	rocket.Body = strings.Replace(code.Body, "More of your lovely PRs please.", ":rocket:", 1)
	for _, tc := range []struct {
		events []hostedEvent
		want   string
	}{
		{[]hostedEvent{summary}, codeRequest + "|" + securityRequest},
		{[]hostedEvent{code}, securityRequest},
		{[]hostedEvent{rocket}, securityRequest},
		{[]hostedEvent{security}, codeRequest},
		{[]hostedEvent{security, code}, ""},
		{[]hostedEvent{event(7, codeRequest), event(8, securityRequest)}, ""},
	} {
		got, err := missingRequests(tc.events, headSHA)
		if err != nil || strings.Join(got, "|") != tc.want {
			t.Fatal(fmt.Sprint(got), err)
		}
	}
}
