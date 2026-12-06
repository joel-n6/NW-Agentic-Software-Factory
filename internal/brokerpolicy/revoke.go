package brokerpolicy

import (
	"context"
	"errors"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

var ErrRevoked = errors.New("broker approval has been revoked for this launch")

type revocation struct {
	LaunchSHA256 string `json:"launch_sha256"`
	GrantSHA256  string `json:"grant_sha256"`
	WorkerUID    uint32 `json:"worker_uid"`
}

func validRevocations(records []revocation) bool {
	if records == nil || len(records) > maxApprovals {
		return false
	}
	seen := make(map[string]bool, len(records))
	for _, record := range records {
		if !contracts.IsDigest(record.LaunchSHA256) || !contracts.IsDigest(record.GrantSHA256) ||
			record.WorkerUID == 0 || seen[record.LaunchSHA256] {
			return false
		}
		seen[record.LaunchSHA256] = true
	}
	return true
}

func (g *guard) rejectRevoked(ref contracts.LaunchRef) error {
	if len(g.state.Revoked) == 0 {
		return nil
	}
	launchSHA, err := contracts.Digest(ref)
	if err != nil {
		return ErrDenied
	}
	for _, record := range g.state.Revoked {
		if record.LaunchSHA256 == launchSHA {
			return ErrRevoked
		}
	}
	return nil
}

// Revoke permanently closes an existing approval. Only the broker
// administrator command may call this unscoped method.
func (p *Policy) Revoke(ctx context.Context, ref contracts.LaunchRef) error {
	return p.revoke(ctx, ref, 0, false)
}

// RevokeForController permanently closes an existing approval for the
// controller authenticated by the listener's kernel peer credentials.
func (p *Policy) RevokeForController(ctx context.Context, peerUID uint32, ref contracts.LaunchRef) error {
	return p.revokeForController(ctx, peerUID, ref, false)
}

// CloseUndispatchedForController fences an existing approval owned by the
// authenticated controller. It also succeeds when that controller has no
// matching approval at the instant of the check, leaving no revocation record.
func (p *Policy) CloseUndispatchedForController(ctx context.Context, peerUID uint32, ref contracts.LaunchRef) error {
	return p.revokeForController(ctx, peerUID, ref, true)
}

func (p *Policy) revokeForController(ctx context.Context, peerUID uint32, ref contracts.LaunchRef, allowMissing bool) error {
	if !p.controllerAllowed(peerUID) {
		return ErrDenied
	}
	return p.revoke(ctx, ref, peerUID, allowMissing)
}

func (p *Policy) revoke(ctx context.Context, ref contracts.LaunchRef, peerUID uint32, allowMissing bool) error {
	if ref.Validate() != nil {
		return ErrDenied
	}
	return p.withApprovals(ctx, func(anchor *guard, approved []Grant) error {
		if ctx.Err() != nil {
			return spend.ErrUnavailable
		}
		for _, candidate := range approved {
			if candidate.Launch == ref && (peerUID == 0 || candidate.WorkerUID == peerUID) {
				return anchor.recordRevocation(candidate)
			}
		}
		if allowMissing {
			return nil
		}
		return ErrDenied
	})
}

func (g *guard) recordRevocation(approved Grant) error {
	launchSHA, err := contracts.Digest(approved.Launch)
	if err != nil {
		return spend.ErrUnavailable
	}
	grantSHA, err := contracts.Digest(approved)
	if err != nil {
		return spend.ErrUnavailable
	}
	record := revocation{LaunchSHA256: launchSHA, GrantSHA256: grantSHA, WorkerUID: approved.WorkerUID}
	state := g.state
	for _, existing := range state.Revoked {
		if existing.LaunchSHA256 == launchSHA {
			if existing != record {
				return errCheckpoint
			}
			return nil
		}
	}
	if len(state.Revoked) >= maxApprovals {
		return spend.ErrExhausted
	}
	state.Revoked = append(state.Revoked, record)
	return publish(g.root, guardName, state, false)
}
