package github

import (
	"context"
	"encoding/json/v2"
	"io"
	"net/http"
	"strings"
	"time"
)

type appScopeHTTP struct {
	client          *http.Client
	origin, version string
	count           int
	rateLimitAt     time.Time
	now             func() time.Time
}

// Only call with adapter-generated paths and a known TLS origin. Response
// URLs and bodies are never used as destinations or returned as diagnostics.
func (p *appScopeHTTP) request(ctx context.Context, method, path, bearer, body string, expected int, out any) (http.Header, int, string) {
	var input io.Reader
	if body != "" {
		input = strings.NewReader(body)
	}
	contentType := ""
	if input != nil {
		contentType = "application/json"
	}
	return p.requestBody(ctx, method, p.origin, path, bearer, contentType, input, int64(len(body)), expected, out)
}

func (p *appScopeHTTP) requestBody(ctx context.Context, method, origin, path, bearer, contentType string,
	body io.Reader, length int64, expected int, out any,
) (http.Header, int, string) {
	// Use the chosen public reader for the independent repository lookup.
	// Never forward App authentication, payloads or writes to the CLI.
	if reader, ok := ctx.Value(reviewReadKey{}).(reviewReader); ok && bearer == "" {
		if method != http.MethodGet || origin != apiOrigin || path != reader.root || body != nil || length != 0 || expected != http.StatusOK {
			return nil, 0, "review_path_out_of_scope"
		}
		p.count++
		headers, why := reader.get(ctx, path, out)
		if why != "" {
			return nil, 0, why
		}
		return headers, http.StatusOK, ""
	}
	req, err := http.NewRequestWithContext(ctx, method, origin+path, body)
	if err != nil {
		return nil, 0, "request_unavailable"
	}
	// Effect requests must never be replayed by the HTTP transport.
	req.GetBody = nil
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("Cache-Control", "no-cache")
	req.Header.Set("X-GitHub-Api-Version", p.version)
	req.Header.Set("User-Agent", "nw-agentic-factory-app-scope")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if body != nil {
		req.ContentLength = length
		req.Header.Set("Content-Type", contentType)
	}
	p.count++
	res, err := p.client.Do(req)
	if err != nil {
		return nil, 0, "request_unavailable"
	}
	defer res.Body.Close()
	if res.StatusCode != expected {
		if method == http.MethodGet && bearer == "" && isGitHubRateLimit(res.StatusCode, res.Header, nil) {
			when := time.Now()
			if p.now != nil {
				when = p.now()
			}
			if retry := githubRetryAt(res.Header, when); retry.After(p.rateLimitAt) {
				p.rateLimitAt = retry
			}
		}
		switch res.StatusCode {
		case http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests:
			return nil, res.StatusCode, "access_or_rate_limit"
		case http.StatusNotFound:
			return nil, res.StatusCode, "resource_unavailable"
		case http.StatusMovedPermanently, http.StatusFound, http.StatusSeeOther, http.StatusTemporaryRedirect, http.StatusPermanentRedirect:
			return nil, res.StatusCode, "resource_redirected"
		default:
			return nil, res.StatusCode, "unexpected_response"
		}
	}
	if out != nil {
		raw, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
		if err != nil || len(raw) > maxBody || json.Unmarshal(raw, out) != nil {
			return nil, res.StatusCode, "response_unconfirmed"
		}
	}
	return res.Header, res.StatusCode, ""
}
