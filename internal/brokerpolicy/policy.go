// Package brokerpolicy loads operator-approved requests and reserves the
// broker's aggregate budget before the transport can open a provider key.
package brokerpolicy

import (
	"context"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/netip"
	"strings"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

const version = 1

var ErrDenied = errors.New("no current broker approval matches this credential and request")

// Grant carries exact per-launch approval. The reusable provider key never
// appears here. The only credential input is the digest of a one-use bearer.
type Grant struct {
	SchemaVersion    int                        `json:"schema_version"`
	Launch           contracts.LaunchRef        `json:"launch"`
	CredentialSHA256 string                     `json:"credential_sha256"`
	ConnectionSHA256 string                     `json:"connection_sha256"`
	PublicTask       *contracts.PublicTaskInput `json:"public_task,omitempty"`
	Quote            spend.ReviewedQuote        `json:"reviewed_quote"`
	NotBefore        time.Time                  `json:"not_before"`
	ObservedModel    string                     `json:"observed_model"`
	PeerIPv4         string                     `json:"peer_ipv4"`
}

// Permit carries the canonical provider body and the bounds of one already
// reserved dispatch.
type Permit struct {
	DispatchID       string
	ExpiresAt        time.Time
	Body             []byte
	Model            string
	ObservedModel    string
	PeerIPv4         string
	ConnectionSHA256 string
	MaxInputTokens   int64
	MaxOutputTokens  int64
}

// RouteSHA256 identifies the broker's fixed Responses route to one approved
// address. It is also supplied in the operator's independent reviewed quote.
func RouteSHA256(peerIPv4 string) string {
	return contracts.SHA256([]byte("factory-broker-openai-route-v1\nPOST https://api.openai.com/v1/responses\n" + peerIPv4 + ":443\n"))
}

// TLSPolicySHA256 identifies hostname verified TLS, system roots and a single
// pinned upstream peer. Its version changes when those transport rules change.
func TLSPolicySHA256() string {
	return contracts.SHA256([]byte("factory-broker-openai-tls-v1\napi.openai.com\nminimum=1.2\ntrust=system\nproxy=disabled\nredirect=disabled\ndns=disabled\n"))
}

func (g Grant) validate(limit int64) (spend.BrokerProjection, int64, error) {
	ip, err := netip.ParseAddr(g.PeerIPv4)
	if g.SchemaVersion != version || g.Launch.Validate() != nil || !contracts.IsDigest(g.CredentialSHA256) || !contracts.IsDigest(g.ConnectionSHA256) ||
		err != nil || !PublicIPv4(ip) || ip.String() != g.PeerIPv4 ||
		g.Quote.HostRouteSHA256 != RouteSHA256(g.PeerIPv4) || g.Quote.TLSPeerPolicySHA256 != TLSPolicySHA256() ||
		g.NotBefore.IsZero() || g.NotBefore.Location() != time.UTC || !g.NotBefore.Before(g.Quote.ExpiresAt) ||
		g.Quote.ExpiresAt.Sub(g.NotBefore) > contracts.MaxLaunchWindow || !approvedModel(g.Quote.Model, g.ObservedModel) {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	if g.PublicTask != nil && (g.Launch.StepID != "builder" || g.Launch.AttemptID != "one" || g.Launch.LaunchID != "public-file") {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	projection, amount, err := spend.NewBrokerProjection(g.PublicTask, g.Quote)
	if err != nil || amount < 1 || amount > limit {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	return projection, amount, nil
}

func approvedModel(model, observed string) bool {
	if model != contracts.CodexSmokeModel && model != contracts.PublicTaskLunaModel {
		return false
	}
	if observed == model {
		return true
	}
	date, ok := strings.CutPrefix(observed, model+"-")
	_, err := time.Parse("2006-01-02", date)
	return ok && len(date) == len("2006-01-02") && err == nil
}

func (p *Policy) Authorize(ctx context.Context, bearer string, body []byte) (Permit, error) {
	if len(bearer) != 43 || len(body) == 0 || len(body) > contracts.MaxReviewedGatewayRequestBytes {
		return Permit{}, ErrDenied
	}
	digest, err := base64.RawURLEncoding.Strict().DecodeString(bearer)
	if err != nil || len(digest) != 32 {
		return Permit{}, ErrDenied
	}
	clear(digest)
	credentialSHA := contracts.SHA256([]byte(bearer))
	root, err := p.open()
	if err != nil {
		return Permit{}, err
	}
	defer root.Close()
	lock, err := lockApprovals(ctx, root)
	if err != nil {
		return Permit{}, err
	}
	approvedGrants, err := loadApprovals(root)
	// Complete directory durability before recognizing a grant, even if its
	// administrator lost the reply from the operation that published it.
	if err := errors.Join(err, syncDirectory(root), lock.Close()); err != nil {
		return Permit{}, spend.ErrUnavailable
	}
	var approved Grant
	for _, candidate := range approvedGrants {
		if subtle.ConstantTimeCompare([]byte(candidate.CredentialSHA256), []byte(credentialSHA)) == 1 {
			approved = candidate
			break
		}
	}
	now := time.Now().UTC()
	if now.Before(approved.NotBefore) || !now.Before(approved.Quote.ExpiresAt) {
		return Permit{}, ErrDenied
	}
	projection, amount, err := approved.validate(p.config.Pool.LimitMicroUSD)
	if err != nil {
		return Permit{}, err
	}
	outbound := projection.Match(body)
	if outbound == nil {
		return Permit{}, ErrDenied
	}
	pin, err := contracts.Digest(approved)
	if err != nil {
		return Permit{}, ErrDenied
	}
	grant := spend.Grant{
		SchemaVersion: version, Pool: p.config.Pool, Launch: approved.Launch,
		Route: "/v1/responses", Model: approved.Quote.Model,
		CredentialSHA256: credentialSHA, RequestSHA256: contracts.SHA256(outbound), RequestBytes: len(outbound),
		PricingBasisSHA256: pin, WorstCaseMicroUSD: amount,
		NotBefore: approved.NotBefore, ExpiresAt: approved.Quote.ExpiresAt,
	}
	dispatch, err := spend.ReserveBrokerDispatch(ctx, p.path, p.config.DirectorySHA256, grant)
	if err != nil {
		return Permit{}, err
	}
	return Permit{
		DispatchID: dispatch, ExpiresAt: grant.ExpiresAt, Body: outbound,
		Model: grant.Model, ObservedModel: approved.ObservedModel, PeerIPv4: approved.PeerIPv4,
		ConnectionSHA256: approved.ConnectionSHA256,
		MaxInputTokens:   approved.Quote.MaxInputTokens, MaxOutputTokens: approved.Quote.MaxOutputTokens,
	}, nil
}
