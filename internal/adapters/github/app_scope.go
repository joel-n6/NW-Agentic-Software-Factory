package github

import (
	"context"
	"encoding/base64"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const maxAppBearer = 8 << 10
const appCleanupTimeout = 5 * time.Second

// AppInstallationTarget identifies a specific repository-level installation.
// The numeric App ID is distinct from the App bot's user ID.
type AppInstallationTarget struct {
	SchemaVersion  int    `json:"schema_version"`
	AppID          uint64 `json:"app_id,string"`
	InstallationID uint64 `json:"installation_id,string"`
	AccountID      uint64 `json:"account_id,string"`
}

type AppScopeObservation struct {
	SchemaVersion    int                   `json:"schema_version"`
	Target           Target                `json:"target"`
	Installation     AppInstallationTarget `json:"installation"`
	Effect           string                `json:"effect"`
	Permission       string                `json:"permission"`
	State            string                `json:"state"`
	Reason           string                `json:"reason"`
	ObservedAt       time.Time             `json:"observed_at"`
	APIRequests      int                   `json:"api_requests"`
	MintStatus       string                `json:"mint_status"`
	RevocationStatus string                `json:"revocation_status"`
	ExpiresAt        *time.Time            `json:"expires_at,omitempty"`
	RetryAt          time.Time             `json:"retry_at,omitzero"`
}

type appAccount struct {
	ID    uint64 `json:"id"`
	Login string `json:"login"`
	Type  string `json:"type"`
}

type appRepository struct {
	repository
	Owner      appAccount `json:"owner"`
	Private    *bool      `json:"private"`
	Archived   *bool      `json:"archived"`
	Disabled   *bool      `json:"disabled"`
	Visibility string     `json:"visibility"`
}

type installationForRepo struct {
	ID                  uint64            `json:"id"`
	AppID               uint64            `json:"app_id"`
	TargetID            uint64            `json:"target_id"`
	TargetType          string            `json:"target_type"`
	Account             appAccount        `json:"account"`
	RepositorySelection string            `json:"repository_selection"`
	SuspendedAt         jsontext.Value    `json:"suspended_at"`
	Permissions         map[string]string `json:"permissions"`
}

type mintedAppToken struct {
	Token string `json:"token"`
	// Decode these after arming cleanup. A malformed scope or expiry
	// must not prevent recovery of a token issued in the same response.
	ExpiresAt           jsontext.Value `json:"expires_at"`
	Permissions         jsontext.Value `json:"permissions"`
	Repositories        jsontext.Value `json:"repositories"`
	RepositorySelection jsontext.Value `json:"repository_selection"`
}

type scopedAppRepositories struct {
	Total        *int            `json:"total_count"`
	Repositories []appRepository `json:"repositories"`
}

// VerifyAppScope checks one effect's repository and permission scope, then
// revokes the installation token. It never attempts that repository effect.
func VerifyAppScope(ctx context.Context, e contracts.Enrollment, t Target, p AppInstallationTarget, effect string, jwt io.Reader) (AppScopeObservation, error) {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return verifyAppScope(ctx, e, t, p, effect, jwt, client, apiOrigin, apiVersion, time.Now)
}

func verifyAppScope(ctx context.Context, e contracts.Enrollment, t Target, p AppInstallationTarget, effect string, jwt io.Reader,
	client *http.Client, origin, version string, now func() time.Time) (AppScopeObservation, error) {
	return withAppScope(ctx, e, t, p, effect, jwt, client, origin, version, now, 0, nil)
}

// Keep the token and its cleanup within the fixed-origin adapter. The optional
// effect receives it only after the installation, permissions and repository
// inventory have been verified.
func withAppScope(ctx context.Context, e contracts.Enrollment, t Target, p AppInstallationTarget, effect string, jwt io.Reader,
	client *http.Client, origin, version string, now func() time.Time, botID uint64,
	execute func(context.Context, *appScopeHTTP, string, time.Time) error) (out AppScopeObservation, err error) {
	started := now()
	if err := e.Validate(started); err != nil {
		return out, err
	}
	if err := t.validateTarget(e); err != nil {
		return out, err
	}
	if t.Deadline.After(e.ExpiresAt) || !started.Before(t.Deadline) {
		return out, contracts.Reject(contracts.CodeExpired, "App scope verification requires a current deadline inside the enrollment epoch")
	}
	if t.RepositoryID != t.HeadRepositoryID {
		return out, contracts.Reject(contracts.CodeInvalid, "App scope verification requires exact App, installation, account and same-repository identities")
	}
	var permission string
	switch effect {
	case "push":
		permission = "contents"
	case "draft":
		permission = "pull_requests"
	default:
		return out, contracts.Reject(contracts.CodeInvalid, "App scope verification requires a push or draft effect")
	}
	return withVerifiedRepositoryApp(ctx, t, p, effect, permission, jwt, client, origin, version, now, botID, execute)
}

func withVerifiedRepositoryApp(ctx context.Context, t Target, p AppInstallationTarget, effect, permission string,
	jwt io.Reader, client *http.Client, origin, version string, now func() time.Time, botID uint64,
	execute func(context.Context, *appScopeHTTP, string, time.Time) error) (out AppScopeObservation, err error) {
	if p.SchemaVersion != contracts.Version || p.AppID == 0 || p.InstallationID == 0 || p.AccountID == 0 {
		return out, contracts.Reject(contracts.CodeInvalid, "App scope verification requires exact App, installation and account identities")
	}
	appJWT, err := readAppJWT(jwt)
	if err != nil {
		return out, err
	}

	remaining := t.Deadline.Sub(now())
	if remaining <= 0 {
		return out, contracts.Reject(contracts.CodeExpired, "App scope verification deadline expired while reading credentials")
	}
	dispatchContext := ctx
	ctx, cancel := context.WithTimeout(ctx, min(timeout, remaining))
	defer cancel()
	requests := appScopeHTTP{client: client, origin: origin, version: version, now: now}
	out = AppScopeObservation{SchemaVersion: contracts.Version, Target: t, Installation: p, Effect: effect,
		Permission: permission + ":write", MintStatus: "not_attempted", RevocationStatus: "not_required"}
	defer func() {
		out.ObservedAt, out.APIRequests = now().UTC(), requests.count
		if requests.rateLimitAt.After(out.ObservedAt) {
			out.RetryAt = requests.rateLimitAt
		}
	}()
	result := func(state, reason string) (AppScopeObservation, error) {
		out.State, out.Reason = state, reason
		return out, nil
	}

	fullName := t.Owner + "/" + t.Repository
	repoPath := "/repos/" + fullName
	var repo appRepository
	if _, _, reason := requests.request(ctx, http.MethodGet, repoPath, "", "", http.StatusOK, &repo); reason != "" {
		return result("unconfirmed", reason)
	}
	if !exactPublicActiveAppRepository(repo, t, p) || (repo.Owner.Type != "User" && repo.Owner.Type != "Organization") {
		return result("blocked", "repository_not_exact_public_active")
	}
	var installed installationForRepo
	if _, _, reason := requests.request(ctx, http.MethodGet, repoPath+"/installation", appJWT, "", http.StatusOK, &installed); reason != "" {
		return result("unconfirmed", reason)
	}
	if !installed.matches(p, t.Owner, repo.Owner.Type) || installed.Permissions[permission] != "write" {
		return result("blocked", "installation_not_exact_selected_active")
	}
	if (permission == "checks" || permission == "actions" || effect == "release-draft" || effect == "release-asset" || effect == "release-promote") &&
		!exactAppPermissions(installed.Permissions, permission) {
		if permission == "checks" {
			return result("blocked", "review_installation_permissions_changed")
		}
		return result("blocked", "dedicated_installation_permissions_changed")
	}
	if botID != 0 {
		// The staged publisher is approved for a dedicated App. Downscoping
		// a single token would otherwise hide a change to the App's grant.
		for name, access := range installed.Permissions {
			if name == "contents" && (access == "read" || access == "write") ||
				name == "pull_requests" && access == "write" || name == "metadata" && access == "read" {
				continue
			}
			return result("blocked", "publisher_installation_permissions_changed")
		}
		var app struct {
			ID   uint64 `json:"id"`
			Slug string `json:"slug"`
		}
		if _, _, reason := requests.request(ctx, http.MethodGet, "/app", appJWT, "", http.StatusOK, &app); reason != "" {
			return result("unconfirmed", "app_identity_"+reason)
		}
		if app.ID != p.AppID || !repositoryName.MatchString(app.Slug) {
			return result("blocked", "app_identity_not_exact")
		}
		botLogin := app.Slug + "[bot]"
		var bot appAccount
		var botReason string
		botPath := "/users/" + url.PathEscape(botLogin)
		if r, ok := ctx.Value(reviewReadKey{}).(reviewReader); ok {
			if r.root != repoPath || origin != apiOrigin {
				return result("blocked", "bot_repository_mismatch")
			}
			if r.service != nil {
				_, botReason = r.get(ctx, botPath, &bot)
			} else {
				_, botReason = reviewOutput(ctx, r.api(ctx, "--hostname", "github.com", "--method", "GET", "--include", botPath), &bot)
			}
		} else {
			_, _, botReason = requests.request(ctx, http.MethodGet, botPath, "", "", http.StatusOK, &bot)
		}
		if reason := botReason; reason != "" {
			return result("unconfirmed", "app_bot_identity_"+reason)
		}
		if bot.ID != botID || bot.Type != "Bot" || !strings.EqualFold(bot.Login, botLogin) {
			return result("blocked", "app_bot_identity_not_exact")
		}
	}
	mintedAt := now()
	if !mintedAt.Before(t.Deadline) || ctx.Err() != nil {
		return result("unconfirmed", "verification_window_ended")
	}
	mintPath := "/app/installations/" + strconv.FormatUint(p.InstallationID, 10) + "/access_tokens"
	payload := `{"repository_ids":[` + strconv.FormatUint(t.RepositoryID, 10) + `],"permissions":{"` + permission + `":"write"}}`
	var minted mintedAppToken
	_, status, why := requests.request(ctx, http.MethodPost, mintPath, appJWT, payload, http.StatusCreated, &minted)
	if status != http.StatusCreated {
		switch status {
		case http.StatusBadRequest, http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusUnprocessableEntity:
			out.MintStatus = "refused"
		default:
			out.MintStatus, out.RevocationStatus = "attempted_unknown", "unavailable"
		}
		return result("unconfirmed", why)
	}
	// A decoder can populate Token before rejecting a repeated name or
	// trailing data. Only a fully decoded response identifies the token.
	if why != "" {
		out.MintStatus, out.RevocationStatus = "attempted_unknown", "unavailable"
		return result("unconfirmed", why)
	}
	if !validAppBearer(minted.Token) {
		out.MintStatus, out.RevocationStatus = "attempted_unknown", "unavailable"
		return result("unconfirmed", "mint_token_unconfirmed")
	}

	out.MintStatus = "issued"
	// Revoke even when scope validation fails or the request context expires.
	// Only a positive revocation acknowledgment can make the observation green.
	defer func() {
		cleanup, stop := context.WithTimeout(context.WithoutCancel(ctx), appCleanupTimeout)
		defer stop()
		_, _, why := requests.request(cleanup, http.MethodDelete, "/installation/token", minted.Token, "", http.StatusNoContent, nil)
		if why != "" {
			out.RevocationStatus = "unconfirmed"
			out.State, out.Reason = "unconfirmed", "token_revocation_unconfirmed"
			return
		}
		out.RevocationStatus = "revoked"
		if out.State == "verified" && !now().Before(t.Deadline) {
			out.State, out.Reason = "unconfirmed", "verification_window_ended"
		}
	}()
	var expiry time.Time
	if json.Unmarshal(minted.ExpiresAt, &expiry) != nil {
		return result("unconfirmed", "response_unconfirmed")
	}
	if !expiry.After(now()) || expiry.After(mintedAt.Add(time.Hour+time.Minute)) {
		return result("blocked", "token_expiry_not_exact")
	}
	expiry = expiry.UTC()
	out.ExpiresAt = &expiry
	var permissions map[string]string
	if json.Unmarshal(minted.Permissions, &permissions) != nil {
		return result("unconfirmed", "response_unconfirmed")
	}
	if !exactAppPermissions(permissions, permission) || !optionalMintScopeMatches(minted, t) {
		return result("blocked", "token_scope_not_exact")
	}

	var scope scopedAppRepositories
	headers, _, why := requests.request(ctx, http.MethodGet, "/installation/repositories?per_page=2", minted.Token, "", http.StatusOK, &scope)
	if why != "" {
		return result("unconfirmed", why)
	}
	if scope.Total == nil || *scope.Total != 1 || len(scope.Repositories) != 1 ||
		nextLink.MatchString(strings.Join(headers.Values("Link"), ",")) ||
		!exactPublicActiveAppRepository(scope.Repositories[0], t, p) || scope.Repositories[0].Owner.Type != repo.Owner.Type {
		return result("blocked", "token_repository_inventory_not_exact")
	}
	out.State, out.Reason = "verified", "app_scope_verified_and_revoked"
	if execute != nil {
		effectContext := ctx
		switch effect {
		case "push", "merge", "candidate-build", "review-check", "release-draft", "release-asset", "release-promote":
			// Scope verification has its own deadline. These effects use
			// the remaining effect window, bounded by the token's expiry.
			checkedAt := now()
			var stop context.CancelFunc
			effectContext, stop = context.WithTimeout(dispatchContext, min(t.Deadline.Sub(checkedAt), expiry.Sub(checkedAt)))
			defer stop()
		}
		if err := execute(effectContext, &requests, minted.Token, expiry); err != nil {
			return out, err
		}
	}
	return out, nil
}

func appFalse(value *bool) bool {
	return value != nil && !*value
}

func exactPublicActiveAppRepository(repo appRepository, t Target, p AppInstallationTarget) bool {
	return repo.ID == t.RepositoryID && strings.EqualFold(repo.FullName, t.Owner+"/"+t.Repository) &&
		repo.Owner.ID == p.AccountID && strings.EqualFold(repo.Owner.Login, t.Owner) &&
		appFalse(repo.Private) && appFalse(repo.Archived) && appFalse(repo.Disabled) &&
		(repo.Visibility == "" || repo.Visibility == "public")
}

func optionalMintScopeMatches(minted mintedAppToken, t Target) bool {
	if minted.RepositorySelection != nil && string(minted.RepositorySelection) != `"selected"` {
		return false
	}
	if minted.Repositories == nil {
		return true
	}
	var repos []repository
	return json.Unmarshal(minted.Repositories, &repos) == nil && len(repos) == 1 &&
		repos[0].ID == t.RepositoryID && strings.EqualFold(repos[0].FullName, t.Owner+"/"+t.Repository)
}

func (i installationForRepo) matches(p AppInstallationTarget, owner, kind string) bool {
	return i.ID == p.InstallationID && i.AppID == p.AppID && i.TargetID == p.AccountID &&
		i.TargetType == kind && i.Account.Type == kind && i.Account.ID == p.AccountID &&
		strings.EqualFold(i.Account.Login, owner) && i.RepositorySelection == "selected" && string(i.SuspendedAt) == "null"
}

// CheckReviewerInstallation verifies GitHub still accepts the enrolled App
// before admission. The independent reader checks the numeric repository ID.
// This GET neither requests a Checks token nor replaces per-write verification.
func CheckReviewerInstallation(ctx context.Context, repo contracts.PublicGitHubRepository, pin AppInstallationTarget, jwt io.Reader) error {
	client := anonymousClient()
	defer client.CloseIdleConnections()
	return checkReviewerInstallation(ctx, repo, pin, jwt, &appScopeHTTP{client: client, origin: apiOrigin, version: apiVersion, now: time.Now})
}

func checkReviewerInstallation(ctx context.Context, repo contracts.PublicGitHubRepository, pin AppInstallationTarget, jwt io.Reader, api *appScopeHTTP) error {
	if ctx.Err() != nil || repo.Validate() != nil || pin.SchemaVersion != contracts.Version || pin.AccountID == 0 || pin.AppID == 0 || pin.InstallationID == 0 {
		return hostedHold("invalid review installation")
	}
	auth, err := readAppJWT(jwt)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var installed installationForRepo
	path := "/repos/" + repo.Owner + "/" + repo.Name + "/installation"
	if _, _, why := api.request(ctx, http.MethodGet, path, auth, "", http.StatusOK, &installed); why != "" ||
		!installed.matches(pin, repo.Owner, "User") || !exactAppPermissions(installed.Permissions, "checks") {
		return hostedHold("review installation unavailable")
	}
	return ctx.Err()
}

func exactAppPermissions(permissions map[string]string, selected string) bool {
	if permissions[selected] != "write" {
		return false
	}
	for name, scope := range permissions {
		if name != selected && (name != "metadata" || scope != "read") {
			return false
		}
	}
	return true
}

// The API verifies the signer and claims. The local parser only accepts
// bounded compact RS256 JWT input and prevents unsafe header characters.
func readAppJWT(input io.Reader) (string, error) {
	badJWT := contracts.Reject(contracts.CodeInvalid, "provide a bounded compact RS256 App JWT on standard input")
	if input == nil {
		return "", badJWT
	}
	raw, err := io.ReadAll(io.LimitReader(input, maxAppBearer+3))
	if err != nil || len(raw) > maxAppBearer+2 {
		return "", badJWT
	}
	jwt := strings.TrimSuffix(strings.TrimSuffix(string(raw), "\n"), "\r")
	parts := strings.Split(jwt, ".")
	if !validAppBearer(jwt) || len(parts) != 3 {
		return "", badJWT
	}
	var alg struct {
		Name string `json:"alg"`
	}
	for i, part := range parts {
		decoded, err := base64.RawURLEncoding.Strict().DecodeString(part)
		if len(decoded) == 0 || err != nil {
			return "", badJWT
		}
		if i == 0 && (json.Unmarshal(decoded, &alg) != nil || alg.Name != "RS256") {
			return "", badJWT
		}
	}
	return jwt, nil
}

func validAppBearer(s string) bool {
	if len(s) == 0 || len(s) > maxAppBearer {
		return false
	}
	for i := range len(s) {
		if s[i] < '!' || s[i] > '~' {
			return false
		}
	}
	return true
}
