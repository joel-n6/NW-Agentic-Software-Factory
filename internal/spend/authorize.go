package spend

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

const (
	route              = "/v1/responses"
	callback           = "/permit" + route
	maxRequest         = contracts.MaxReviewedGatewayRequestBytes
	reservationTimeout = time.Second
)

// Grant carries one operator-reviewed exact request and an independently
// assessed worst-case cost. It contains the digest of a launch bearer,
// never a provider key or a request body.
type Grant struct {
	SchemaVersion      int                 `json:"schema_version"`
	Pool               Pool                `json:"pool"`
	Launch             contracts.LaunchRef `json:"launch"`
	Route              string              `json:"route"`
	Model              string              `json:"model"`
	CredentialSHA256   string              `json:"credential_sha256"`
	RequestSHA256      string              `json:"request_sha256"`
	RequestBytes       int                 `json:"request_bytes"`
	PricingBasisSHA256 string              `json:"pricing_basis_sha256"`
	WorstCaseMicroUSD  int64               `json:"worst_case_micro_usd"`
	NotBefore          time.Time           `json:"not_before"`
	ExpiresAt          time.Time           `json:"expires_at"`
}

func (g Grant) validate() error {
	if err := g.validateTerms(); err != nil {
		return err
	}
	if !contracts.IsDigest(g.RequestSHA256) || g.RequestBytes < 1 || g.RequestBytes > maxRequest {
		return errors.New("invalid reviewed request fingerprint")
	}
	return nil
}

func (g Grant) validateTerms() error {
	if g.SchemaVersion != version || !g.Pool.valid() || g.Launch.Validate() != nil || g.Route != route ||
		!validModel(g.Model) || !contracts.IsDigest(g.CredentialSHA256) || !contracts.IsDigest(g.PricingBasisSHA256) ||
		g.WorstCaseMicroUSD < 1 || g.WorstCaseMicroUSD > g.Pool.LimitMicroUSD ||
		g.NotBefore.Location() != time.UTC || g.ExpiresAt.Location() != time.UTC || g.NotBefore.IsZero() ||
		!g.NotBefore.Before(g.ExpiresAt) || g.ExpiresAt.Sub(g.NotBefore) > contracts.MaxLaunchWindow {
		return errors.New("invalid reviewed local spend grant")
	}
	return nil
}

func validModel(s string) bool {
	if s == "" || len(s) > 64 {
		return false
	}
	for _, ch := range s {
		if !((ch >= 'a' && ch <= 'z') || (ch >= '0' && ch <= '9') || ch == '.' || ch == '-' || ch == '_') {
			return false
		}
	}
	return true
}

func LoadGrant(path string) (Grant, error) {
	var grant Grant
	if err := loadPrivate(path, &grant); err != nil {
		return Grant{}, err
	}
	return grant, grant.validate()
}

func loadPrivate(path string, value any) error {
	return loadPrivatePinned(path, "", value)
}

func loadPrivatePinned(path, sha256 string, value any) error {
	file, err := openPricingFile(path)
	if err != nil {
		return fmt.Errorf("cannot open reviewed spend configuration: %w", err)
	}
	defer file.Close()
	if err := decodePrivatePinned(file, sha256, value); err != nil {
		if PricingEvidenceUnavailable(err) {
			return fmt.Errorf("cannot read reviewed spend configuration: %w", err)
		}
		var coded *contracts.Error
		if errors.As(err, &coded) && coded.Code == contracts.CodeConflict {
			return err
		}
		return errors.New("reviewed spend configuration must be private and valid")
	}
	return nil
}

// NewAuthorizer checks the existing pool before listening. Every subsequent
// allow rechecks and durably reserves against the same pinned pool.
func NewAuthorizer(ctx context.Context, path string, grant Grant) (http.Handler, error) {
	if err := grant.validate(); err != nil {
		return nil, err
	}
	launchDigest, err := contracts.Digest(grant.Launch)
	if err != nil {
		return nil, err
	}
	grantDigest, err := contracts.Digest(grant)
	if err != nil {
		return nil, err
	}
	ctx, stop := context.WithTimeout(ctx, reservationTimeout)
	defer stop()
	if err := withLedger(ctx, path, grant.Pool, func(*os.Root, ledger, int64) error { return nil }); err != nil {
		return nil, err
	}
	return &authorizer{path: path, grant: grant, launchDigest: launchDigest, grantDigest: grantDigest}, nil
}

type authorizer struct {
	path                      string
	grant                     Grant
	launchDigest, grantDigest string
}

func (a *authorizer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	grant := a.grant
	if !validCallback(r, grant.CredentialSHA256) ||
		(r.ContentLength >= 0 && r.ContentLength != int64(grant.RequestBytes)) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	body, err := io.ReadAll(io.LimitReader(r.Body, int64(grant.RequestBytes)+1))
	if err != nil || len(body) != grant.RequestBytes || contracts.SHA256(body) != grant.RequestSHA256 || !matchesModel(body, grant.Model) {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, stop := context.WithTimeout(r.Context(), reservationTimeout)
	defer stop()
	err = grant.reserve(ctx, a.path, time.Now, a.launchDigest, a.grantDigest, nil)
	writeDecision(w, ctx, err, "")
}

func writeDecision(w http.ResponseWriter, ctx context.Context, err error, dispatchID string) {
	switch {
	case errors.Is(err, ErrExhausted):
		w.WriteHeader(http.StatusTooManyRequests)
	case errors.Is(err, ErrConsumed):
		w.WriteHeader(http.StatusConflict)
	case err != nil || ctx.Err() != nil:
		w.WriteHeader(http.StatusServiceUnavailable)
	default:
		if dispatchID != "" {
			w.Header().Set("X-Factory-Dispatch-Id", dispatchID)
		}
		w.WriteHeader(http.StatusNoContent)
	}
}

// A reviewed byte digest and a pricing label must describe the same model.
// Decode only the top-level selector. Other provider fields keep their native
// spelling and remain bound by the digest of the complete request.
func matchesModel(body []byte, model string) bool {
	dec := json.NewDecoder(bytes.NewReader(body))
	start, err := dec.Token()
	if err != nil || start != json.Delim('{') {
		return false
	}
	found := false
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return false
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil {
			return false
		}
		if key == "model" {
			var selected string
			if found || json.Unmarshal(value, &selected) != nil || selected != model {
				return false
			}
			found = true
		}
	}
	end, err := dec.Token()
	if err != nil || end != json.Delim('}') {
		return false
	}
	_, err = dec.Token()
	return found && errors.Is(err, io.EOF)
}

func validCallback(r *http.Request, credential string) bool {
	return r.Method == http.MethodPost && r.RequestURI == callback && r.URL.Path == callback &&
		len(r.Header.Values("X-Client-Request-Id")) == 0 && len(r.Header.Values("X-Factory-Dispatch-Id")) == 0 &&
		validContentHeaders(r) && matchesCredential(r.Header.Values("Authorization"), credential)
}

func validContentHeaders(r *http.Request) bool {
	kinds, encodings := r.Header.Values("Content-Type"), r.Header.Values("Content-Encoding")
	if len(kinds) != 1 || len(encodings) > 1 || (len(encodings) == 1 && encodings[0] != "identity") {
		return false
	}
	media, _, err := mime.ParseMediaType(kinds[0])
	return err == nil && media == "application/json"
}

func matchesCredential(values []string, digest string) bool {
	if len(values) != 1 {
		return false
	}
	encoded, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || len(encoded) != 43 {
		return false
	}
	raw, err := base64.RawURLEncoding.Strict().DecodeString(encoded)
	if err != nil || len(raw) != 32 {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(contracts.SHA256([]byte(encoded))), []byte(digest)) == 1
}
