package github

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestReviewerInstallationBeforeAdmission(t *testing.T) {
	const jwt = "eyJhbGciOiJSUzI1NiJ9.e30.YQ"
	for _, name := range []string{"current", "invalid pin", "cancelled", "revoked", "rate limited", "wrong app", "wrong target", "wrong owner", "different installation", "wrong type", "all repositories", "suspended", "missing state", "extra permission", "missing checks", "invalid metadata", "malformed"} {
		t.Run(name, func(t *testing.T) {
			b := readerFixture()
			pin := b.Reader.App
			repo := b.Repository
			fx := newAppFixture(Target{Owner: repo.Owner, Repository: repo.Name, RepositoryID: repo.ID}, pin, "checks")
			i := fx.installation
			account := i["account"].(map[string]any)
			account["type"], i["target_type"] = "User", "User"
			permissions := map[string]string{"checks": "write", "metadata": "read"}
			i["permissions"] = permissions
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			code, expected := 200, 1
			switch name {
			case "invalid pin":
				pin.AccountID, expected = 0, 0
			case "cancelled":
				cancel()
				expected = 0
			case "revoked":
				code = 401
			case "rate limited":
				code = 403
			case "wrong app":
				i["app_id"] = pin.AppID + 1
			case "wrong target":
				i["target_id"] = pin.AccountID + 1
			case "wrong owner":
				account["login"] = "other"
			case "different installation":
				i["id"] = pin.InstallationID + 1
			case "wrong type":
				i["target_type"] = "Organization"
			case "all repositories":
				i["repository_selection"] = "all"
			case "suspended":
				i["suspended_at"] = observedTime
			case "missing state":
				delete(i, "suspended_at")
			case "extra permission":
				permissions["contents"] = "write"
			case "missing checks":
				permissions["checks"] = "read"
			case "invalid metadata":
				permissions["metadata"] = "write"
			}
			calls := 0
			transport := rateLimitTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.String() != apiOrigin+"/repos/fixture/example/installation" || r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer "+jwt || r.Body != nil {
					t.Fatal("unexpected request")
				}
				raw, err := json.Marshal(i)
				if err != nil {
					t.Fatal(err)
				}
				if name == "malformed" || code != 200 {
					raw = []byte(appReplySecret)
				}
				return &http.Response{StatusCode: code, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(string(raw)))}, nil
			})
			api := &appScopeHTTP{origin: apiOrigin, client: &http.Client{Transport: transport}, now: func() time.Time { return observedTime }}
			err := checkReviewerInstallation(ctx, repo, pin, strings.NewReader(jwt), api)
			if (err == nil) != (name == "current") || calls != expected {
				t.Fatalf("preflight calls %d, error %v", calls, err)
			}
			if err != nil && (strings.Contains(err.Error(), jwt) || strings.Contains(err.Error(), appReplySecret)) {
				t.Fatal("request details in failure")
			}
		})
	}
}
