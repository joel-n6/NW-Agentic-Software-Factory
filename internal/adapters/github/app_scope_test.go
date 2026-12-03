package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

const (
	testAppToken        = "ghs_123.jwt." + testTokenPadding + testTokenPadding + testTokenPadding + testTokenPadding
	testTokenPadding    = "abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef0123456789"
	appFixtureRepo      = "repository"
	appFixtureInstall   = "installation"
	appFixtureMint      = "mint"
	appFixtureInventory = "inventory"
	appFixtureRevoke    = "revoke"
	appReplySecret      = "untrusted response body that must stay private"
)

type appFixture struct {
	repo, installation, mint, inventory map[string]any
	mintStatus, revokeStatus            int
	foreignURL                          string
	redirect                            string
	inventoryHasNext, loseMint          bool
	cancelAtInventory                   bool
	rawMint                             string
}

func newAppFixture(target Target, pin AppInstallationTarget, effectPermission string) appFixture {
	owner := map[string]any{"id": pin.AccountID, "login": target.Owner, "type": "Organization"}
	repo := map[string]any{"id": target.RepositoryID, "full_name": target.Owner + "/" + target.Repository,
		"owner": owner, "private": false, "archived": false, "disabled": false, "visibility": "public"}
	scopedRepo := maps.Clone(repo)
	scopedRepo["owner"] = maps.Clone(owner)
	return appFixture{
		repo: repo,
		installation: map[string]any{"id": pin.InstallationID, "app_id": pin.AppID, "account": owner,
			"target_id": pin.AccountID, "target_type": "Organization", "repository_selection": "selected", "suspended_at": nil,
			"permissions": map[string]string{"metadata": "read", "contents": "write", "pull_requests": "write"}},
		mint: map[string]any{"token": testAppToken, "expires_at": observedTime.Add(time.Hour),
			"permissions": map[string]string{"metadata": "read", effectPermission: "write"}, "repositories": []any{repo}},
		inventory:  map[string]any{"total_count": 1, "repositories": []any{scopedRepo}},
		mintStatus: http.StatusCreated, revokeStatus: http.StatusNoContent,
	}
}

func testApplicationJWT(t *testing.T, key *rsa.PrivateKey, issuer uint64) string {
	t.Helper()
	encoding := base64.RawURLEncoding
	header := encoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iss": fmt.Sprint(issuer), "iat": observedTime.Add(-time.Minute).Unix(), "exp": observedTime.Add(time.Minute).Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	input := header + "." + encoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(input))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return input + "." + encoding.EncodeToString(signature)
}

func validFixtureJWT(token string, key *rsa.PublicKey, issuer uint64) bool {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	digest := sha256.Sum256([]byte(strings.Join(parts[:2], ".")))
	encoding := base64.RawURLEncoding
	signature, err := encoding.DecodeString(parts[2])
	if err != nil || rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) != nil {
		return false
	}
	claims, err := encoding.DecodeString(parts[1])
	var values struct {
		Issuer string `json:"iss"`
		From   int64  `json:"iat"`
		Until  int64  `json:"exp"`
	}
	return err == nil && json.Unmarshal(claims, &values) == nil &&
		values.Issuer == fmt.Sprint(issuer) && values.From < observedTime.Unix() &&
		values.Until > observedTime.Unix() && values.Until <= observedTime.Add(10*time.Minute).Unix()
}

func simulateAppScope(t *testing.T, key *rsa.PrivateKey, effect, repoName string, repoID uint64,
	change func(*appFixture)) (AppScopeObservation, []string) {
	t.Helper()
	enrollment, target := inputs(t)
	target.Repository, target.RepositoryID, target.HeadRepositoryID = repoName, repoID, repoID
	target.DraftID, target.DraftNumber = 0, 0
	pin := AppInstallationTarget{SchemaVersion: 1, AppID: 77441, InstallationID: 39552, AccountID: 9007199254740995}
	permission := "contents"
	if effect == "draft" {
		permission = "pull_requests"
	}
	fixture := newAppFixture(target, pin, permission)
	var foreignCalls atomic.Int32
	foreign := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		foreignCalls.Add(1)
		http.Error(w, appReplySecret, http.StatusForbidden)
	}))
	t.Cleanup(foreign.Close)
	fixture.foreignURL = foreign.URL
	if change != nil {
		change(&fixture)
	}

	jwt := testApplicationJWT(t, key, pin.AppID)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	repoPath := "/repos/" + target.Owner + "/" + target.Repository
	mintPath := fmt.Sprintf("/app/installations/%d/access_tokens", pin.InstallationID)
	var mu sync.Mutex
	var calls []string
	handler := func(w http.ResponseWriter, r *http.Request) {
		step, method, credential := "", http.MethodGet, ""
		var status = http.StatusOK
		var body any
		switch r.URL.Path {
		case repoPath:
			step, body = appFixtureRepo, fixture.repo
		case repoPath + "/installation":
			step, body, credential = appFixtureInstall, fixture.installation, jwt
		case mintPath:
			step, body, credential, method, status = appFixtureMint, fixture.mint, jwt, http.MethodPost, fixture.mintStatus
		case "/installation/repositories":
			step, body, credential = appFixtureInventory, fixture.inventory, testAppToken
			if r.URL.RawQuery != "per_page=2" {
				t.Error("installation inventory request did not use the expected bounded page")
			}
			if fixture.inventoryHasNext {
				w.Header().Set("Link", "<"+fixture.foreignURL+">; rel=\"next\"")
			}
		case "/installation/token":
			step, credential, method, status = appFixtureRevoke, testAppToken, http.MethodDelete, fixture.revokeStatus
		default:
			t.Errorf("unexpected API path %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		mu.Lock()
		calls = append(calls, step)
		mu.Unlock()
		wantAuth := ""
		if credential != "" {
			wantAuth = "Bearer " + credential
		}
		if r.Method != method || r.Header.Get("Authorization") != wantAuth ||
			r.Header.Get("Cookie") != "" || r.Header.Get("X-GitHub-Api-Version") != apiVersion || r.TLS == nil {
			t.Errorf("wrong method, authentication or transport at %s", step)
		}
		if credential == jwt && !validFixtureJWT(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), &key.PublicKey, pin.AppID) {
			t.Errorf("App JWT signature or claims failed validation at %s", step)
		}
		if step == appFixtureMint {
			var request struct {
				RepositoryIDs []uint64          `json:"repository_ids"`
				Permissions   map[string]string `json:"permissions"`
			}
			decoder := json.NewDecoder(r.Body)
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&request); err != nil ||
				!slices.Equal(request.RepositoryIDs, []uint64{repoID}) ||
				!maps.Equal(request.Permissions, map[string]string{permission: "write"}) {
				t.Errorf("mint request was not restricted to the one enrolled repository and selected effect")
			}
			if fixture.loseMint {
				panic(http.ErrAbortHandler)
			}
		}
		if fixture.redirect == step {
			w.Header().Set("Location", fixture.foreignURL+"/must-not-follow")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		if step == appFixtureInventory && fixture.cancelAtInventory {
			cancel()
			<-r.Context().Done()
			return
		}
		if fixture.rawMint != "" && step == appFixtureMint {
			w.WriteHeader(http.StatusCreated)
			fmt.Fprint(w, fixture.rawMint)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusNoContent {
			return
		}
		if status >= 400 {
			body = map[string]string{"message": appReplySecret}
		}
		if err := json.NewEncoder(w).Encode(body); err != nil {
			t.Errorf("write synthetic %s response: %v", step, err)
		}
	}
	server := httptest.NewTLSServer(http.HandlerFunc(handler))
	t.Cleanup(server.Close)
	client := server.Client()
	client.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	got, verificationErr := verifyAppScope(ctx, enrollment, target, pin, effect, strings.NewReader(jwt+"\n"),
		client, server.URL, apiVersion, func() time.Time { return observedTime })
	if verificationErr != nil {
		t.Error("the valid local input did not produce a verification receipt")
	}
	encoded, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{jwt, testAppToken, appReplySecret, fixture.foreignURL} {
		if strings.Contains(string(encoded), secret) || strings.Contains(fmt.Sprint(got), secret) || strings.Contains(fmt.Sprint(verificationErr), secret) {
			t.Error("scope evidence or error disclosed credential or untrusted response content")
		}
	}
	if foreignCalls.Load() != 0 {
		t.Error("verification reached an off-origin endpoint")
	}
	mu.Lock()
	defer mu.Unlock()
	if got.APIRequests != len(calls) {
		t.Errorf("receipt reported %d requests, stand-in saw %v", got.APIRequests, calls)
	}
	return got, append([]string(nil), calls...)
}

func TestAppScopeBindsTwoRepositoriesAndBothEffects(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		effect, permission, name string
		id                       uint64
	}{
		{"push", "contents:write", "example", 9007199254740993},
		{"draft", "pull_requests:write", "other", 9007199254740997},
	} {
		t.Run(tc.effect, func(t *testing.T) {
			got, calls := simulateAppScope(t, key, tc.effect, tc.name, tc.id, func(f *appFixture) {
				delete(f.mint, "repositories") // Issuance can omit this field. The bearer inventory is still required.
			})
			wantCalls := []string{appFixtureRepo, appFixtureInstall, appFixtureMint, appFixtureInventory, appFixtureRevoke}
			if got.State != "verified" || got.MintStatus != "issued" || got.RevocationStatus != "revoked" ||
				got.Effect != tc.effect || got.Permission != tc.permission || got.Target.RepositoryID != tc.id ||
				got.Target.Repository != tc.name || got.Installation.InstallationID != 39552 ||
				got.ExpiresAt == nil || !got.ExpiresAt.Equal(observedTime.Add(time.Hour)) ||
				!slices.Equal(calls, wantCalls) {
				t.Fatalf("qualification did not prove exact scope and cleanup: %+v, %v", got, calls)
			}
		})
	}
}

func TestAppScopeRefusesWrongInstallationBeforeMint(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(*appFixture)
	}{
		{"wrong owner", func(f *appFixture) {
			f.installation["account"] = map[string]any{"id": 22, "login": "fixture", "type": "Organization"}
		}},
		{"wrong installation", func(f *appFixture) { f.installation["id"] = 88 }},
		{"wrong App", func(f *appFixture) { f.installation["app_id"] = 89 }},
		{"suspended", func(f *appFixture) { f.installation["suspended_at"] = observedTime.Add(-time.Minute) }},
		{"enterprise", func(f *appFixture) { f.installation["target_type"] = "Enterprise" }},
		{"all repositories", func(f *appFixture) { f.installation["repository_selection"] = "all" }},
		{"missing installed permission", func(f *appFixture) { delete(f.installation["permissions"].(map[string]string), "contents") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, calls := simulateAppScope(t, key, "push", "example", 9007199254740993, tc.change)
			if got.State != "blocked" || got.Reason != "installation_not_exact_selected_active" ||
				got.MintStatus != "not_attempted" || got.RevocationStatus != "not_required" ||
				!slices.Equal(calls, []string{appFixtureRepo, appFixtureInstall}) {
				t.Fatalf("unexpected installation refusal: %+v, %v", got, calls)
			}
		})
	}
}

func TestAppScopeRevokesTokenOnFailedScopeProof(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name      string
		inventory bool
		change    func(*appFixture)
	}{
		{"missing requested permission", false, func(f *appFixture) { delete(f.mint["permissions"].(map[string]string), "contents") }},
		{"extra write permission", false, func(f *appFixture) { f.mint["permissions"].(map[string]string)["pull_requests"] = "write" }},
		{"extra read permission", false, func(f *appFixture) { f.mint["permissions"].(map[string]string)["checks"] = "read" }},
		{"different minted repository", false, func(f *appFixture) {
			f.mint["repositories"] = []any{map[string]any{"id": 52, "full_name": "fixture/other"}}
		}},
		{"missing expiration", false, func(f *appFixture) { delete(f.mint, "expires_at") }},
		// encoding/json sorts each invalid metadata key before the known token.
		{"malformed expiration", false, func(f *appFixture) { f.mint["expires_at"] = appReplySecret }},
		{"malformed permissions", false, func(f *appFixture) { f.mint["permissions"] = []any{appReplySecret} }},
		{"malformed repository list", false, func(f *appFixture) { f.mint["repositories"] = []any{appReplySecret} }},
		{"excessive expiration", false, func(f *appFixture) { f.mint["expires_at"] = observedTime.Add(2 * time.Hour) }},
		{"expired token", false, func(f *appFixture) { f.mint["expires_at"] = observedTime.Add(-time.Second) }},
		{"extra granted repository", true, func(f *appFixture) {
			f.inventory["total_count"] = 2
			f.inventory["repositories"] = []any{f.repo, map[string]any{"id": 52, "full_name": "fixture/other"}}
		}},
		{"incomplete inventory", true, func(f *appFixture) { f.inventoryHasNext = true }},
		{"cancelled caller", true, func(f *appFixture) { f.cancelAtInventory = true }},
		{"inventory redirect", true, func(f *appFixture) { f.redirect = appFixtureInventory }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, calls := simulateAppScope(t, key, "push", "example", 9007199254740993, tc.change)
			want := []string{appFixtureRepo, appFixtureInstall, appFixtureMint}
			if tc.inventory {
				want = append(want, appFixtureInventory)
			}
			want = append(want, appFixtureRevoke)
			if got.State == "verified" || got.Reason == "" || got.MintStatus != "issued" ||
				got.RevocationStatus != "revoked" || !slices.Equal(calls, want) {
				t.Fatalf("invalid scope did not produce a conservative receipt and token cleanup: %+v, %v", got, calls)
			}
		})
	}
}

func TestAppScopeReportsUnknownMintAndRevocationWithoutRetry(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name    string
		change  func(*appFixture)
		mint    string
		revoked string
		calls   []string
	}{
		{"lost mint response", func(f *appFixture) { f.loseMint = true }, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"malformed mint response", func(f *appFixture) { f.rawMint = appReplySecret }, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"duplicate token names", func(f *appFixture) {
			f.rawMint = fmt.Sprintf(`{"token":%q,"token":"another_opaque_bearer"}`, testAppToken)
		}, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"trailing data after token", func(f *appFixture) {
			f.rawMint = fmt.Sprintf(`{"token":%q} trailing`, testAppToken)
		}, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"truncated object after token", func(f *appFixture) {
			f.rawMint = fmt.Sprintf(`{"token":%q,"permissions":{`, testAppToken)
		}, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"refused mint", func(f *appFixture) { f.mintStatus = http.StatusUnprocessableEntity }, "refused", "not_required",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"rate-limited mint", func(f *appFixture) { f.mintStatus = http.StatusTooManyRequests }, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"off-origin mint redirect", func(f *appFixture) { f.redirect = appFixtureMint }, "attempted_unknown", "unavailable",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint}},
		{"unavailable revocation", func(f *appFixture) { f.revokeStatus = http.StatusServiceUnavailable }, "issued", "unconfirmed",
			[]string{appFixtureRepo, appFixtureInstall, appFixtureMint, appFixtureInventory, appFixtureRevoke}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, calls := simulateAppScope(t, key, "draft", "other", 9007199254740997, tc.change)
			if got.State != "unconfirmed" || got.MintStatus != tc.mint || got.RevocationStatus != tc.revoked ||
				!slices.Equal(calls, tc.calls) {
				t.Fatalf("unknown outcome was treated as safe or retried: %+v, %v", got, calls)
			}
		})
	}
}

func TestAppScopeRechecksRepositoryStateAfterMint(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name   string
		change func(map[string]any)
	}{
		{"became private", func(repo map[string]any) { repo["private"] = true }},
		{"became internal", func(repo map[string]any) { repo["visibility"] = "internal" }},
		{"was archived", func(repo map[string]any) { repo["archived"] = true }},
		{"was disabled", func(repo map[string]any) { repo["disabled"] = true }},
		{"owner type changed", func(repo map[string]any) { repo["owner"].(map[string]any)["type"] = "User" }},
		{"missing lifecycle flag", func(repo map[string]any) { delete(repo, "archived") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, calls := simulateAppScope(t, key, "push", "example", 9007199254740993, func(f *appFixture) {
				tc.change(f.inventory["repositories"].([]any)[0].(map[string]any))
			})
			want := []string{appFixtureRepo, appFixtureInstall, appFixtureMint, appFixtureInventory, appFixtureRevoke}
			if got.State != "blocked" || got.Reason != "token_repository_inventory_not_exact" ||
				got.MintStatus != "issued" || got.RevocationStatus != "revoked" || !slices.Equal(calls, want) {
				t.Fatalf("changed scoped repository was accepted or cleanup was skipped: %+v, %v", got, calls)
			}
		})
	}
}
