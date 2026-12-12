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

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/lima"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

const (
	version             = 1
	workerReserveWindow = 4 * time.Second
)

// WorkerAuthorityControllerJournal delegates liveness evidence to the exact
// controller UID and worker journal named in an operator-approved grant.
const WorkerAuthorityControllerJournal = "controller-journal"

var ErrDenied = errors.New("no current broker approval matches this credential and request")

// Grant carries exact per-launch approval. The reusable provider key never
// appears here. The only credential input is the digest of a one-use bearer.
type Grant struct {
	SchemaVersion           int                        `json:"schema_version"`
	Launch                  contracts.LaunchRef        `json:"launch"`
	Worker                  worker.DispatchBinding     `json:"worker"`
	WorkerUID               uint32                     `json:"worker_uid"`
	WorkerLivenessAuthority string                     `json:"worker_liveness_authority"`
	WorkerProfileSHA256     string                     `json:"worker_profile_sha256"`
	CredentialSHA256        string                     `json:"credential_sha256"`
	ConnectionSHA256        string                     `json:"connection_sha256"`
	PublicTask              *contracts.PublicTaskInput `json:"public_task,omitempty"`
	Quote                   spend.ReviewedQuote        `json:"reviewed_quote"`
	NotBefore               time.Time                  `json:"not_before"`
	ObservedModel           string                     `json:"observed_model"`
	PeerIPv4                string                     `json:"peer_ipv4"`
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
		g.Worker.Validate() != nil || g.WorkerUID == 0 || g.WorkerLivenessAuthority != WorkerAuthorityControllerJournal ||
		err != nil || !PublicIPv4(ip) || ip.String() != g.PeerIPv4 ||
		g.Quote.HostRouteSHA256 != RouteSHA256(g.PeerIPv4) || g.Quote.TLSPeerPolicySHA256 != TLSPolicySHA256() ||
		g.NotBefore.IsZero() || g.NotBefore.Location() != time.UTC || !g.NotBefore.Before(g.Quote.ExpiresAt) ||
		g.Quote.ExpiresAt.Sub(g.NotBefore) > contracts.MaxLaunchWindow || !approvedModel(g.Quote.Model, g.ObservedModel) {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	if !g.reviewedProfile() {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	projection, amount, err := spend.NewBrokerProjection(g.PublicTask, g.Quote)
	if err != nil || amount < 1 || amount > limit {
		return spend.BrokerProjection{}, 0, ErrDenied
	}
	return projection, amount, nil
}

func (g Grant) reviewedProfile() bool {
	if g.PublicTask == nil {
		return g.WorkerProfileSHA256 == lima.ReviewedNativeProfileSHA256()
	}
	return g.PublicTask.FundedPublicTask && g.PublicTask.Model == contracts.PublicTaskLunaModel &&
		g.WorkerProfileSHA256 == lima.FundedPublicTaskNativeProfileSHA256() &&
		g.Launch.StepID == "builder" && g.Launch.AttemptID == "one" && g.Launch.LaunchID == "public-file"
}

func approvedModel(model, observed string) bool {
	if !contracts.MatchesProviderModel(model, observed) {
		return false
	}
	if observed == model {
		return true
	}
	_, err := time.Parse(time.DateOnly, strings.TrimPrefix(observed, model+"-"))
	return err == nil
}

// Authorize binds the kernel-verified controller UID to the launch bearer
// before consulting that controller's journal or spending its authorization.
func (p *Policy) Authorize(ctx context.Context, peerUID uint32, bearer string, body []byte) (Permit, error) {
	if !p.controllerAllowed(peerUID) || len(bearer) != 43 || len(body) == 0 || len(body) > contracts.MaxReviewedGatewayRequestBytes {
		return Permit{}, ErrDenied
	}
	digest, err := base64.RawURLEncoding.Strict().DecodeString(bearer)
	if err != nil || len(digest) != 32 {
		return Permit{}, ErrDenied
	}
	clear(digest)
	credentialSHA := contracts.SHA256([]byte(bearer))
	var approved Grant
	// Verify the approval before consulting its journal. Release installation
	// locks before waiting for that individual worker.
	if err := p.withApprovedGrant(ctx, peerUID, credentialSHA, func(_ *guard, selected Grant, _ []Grant) error {
		approved = selected
		return nil
	}); err != nil {
		return Permit{}, err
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
	var task *contracts.PublicTaskBinding
	if approved.PublicTask != nil {
		binding, err := approved.PublicTask.Binding()
		if err != nil {
			return Permit{}, ErrDenied
		}
		task = &binding
	}
	ctx, cancel := context.WithTimeout(ctx, workerReserveWindow)
	defer cancel()
	var dispatch string
	err = approved.Worker.WithBrokerDispatch(ctx, approved.WorkerUID, grant.Launch, approved.WorkerProfileSHA256, grant.ExpiresAt, task, p.inspectWorkerACL, func() error {
		// All paths acquire the installation guard before its local state locks.
		// Only dispatch also holds the exact worker step lock.
		return p.withApprovedGrant(ctx, peerUID, credentialSHA, func(anchor *guard, current Grant, grants []Grant) error {
			currentPin, err := contracts.Digest(current)
			if err != nil || currentPin != pin {
				return ErrDenied
			}
			if anchor.state.Budget != nil {
				if _, err := p.usage(ctx, anchor, grants, &current, amount, time.Now().UTC()); err != nil {
					return err
				}
			}
			dispatch, err = spend.ReserveBrokerDispatch(ctx, p.path, p.config.stateDirectory(), grant, anchor.advanceLedger)
			return err
		})
	})
	if err != nil {
		if !errors.Is(err, spend.ErrConsumed) && !errors.Is(err, spend.ErrExhausted) &&
			!errors.Is(err, spend.ErrUnavailable) && !errors.Is(err, errCheckpoint) && !errors.Is(err, ErrRevoked) {
			return Permit{}, ErrDenied
		}
		return Permit{}, err
	}
	return Permit{
		DispatchID: dispatch, ExpiresAt: grant.ExpiresAt, Body: outbound,
		Model: grant.Model, ObservedModel: approved.ObservedModel, PeerIPv4: approved.PeerIPv4,
		ConnectionSHA256: approved.ConnectionSHA256,
		MaxInputTokens:   approved.Quote.MaxInputTokens, MaxOutputTokens: approved.Quote.MaxOutputTokens,
	}, nil
}

func (p *Policy) withApprovedGrant(ctx context.Context, peerUID uint32, credentialSHA string, use func(*guard, Grant, []Grant) error) error {
	return p.withApprovals(ctx, func(anchor *guard, approved []Grant) error {
		for _, candidate := range approved {
			if candidate.WorkerUID == peerUID && subtle.ConstantTimeCompare([]byte(candidate.CredentialSHA256), []byte(credentialSHA)) == 1 {
				if err := anchor.rejectRevoked(candidate.Launch); err != nil {
					return err
				}
				if err := anchor.rejectClosedBeforeApproval(peerUID, candidate.Launch); err != nil {
					return err
				}
				return use(anchor, candidate, approved)
			}
		}
		return ErrDenied
	})
}

func (p *Policy) withApprovals(ctx context.Context, use func(*guard, []Grant) error) error {
	root, err := p.open()
	if err != nil {
		return err
	}
	defer root.Close()
	anchor, err := openGuard(ctx, p.guardPath, p.config, p.inspectClosedLaunchACL)
	if err != nil {
		return err
	}
	defer anchor.close()
	lock, err := lockFile(ctx, root, approvalLockName)
	if err != nil {
		return err
	}
	approved, err := loadApprovals(root)
	// Confirm local directory durability after a publisher may have lost its reply.
	if err := errors.Join(err, syncDirectory(root), lock.Close()); err != nil {
		return spend.ErrUnavailable
	}
	if err := anchor.verifyApprovals(approved); err != nil {
		return err
	}
	return use(anchor, approved)
}
