package lima

import (
	"context"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/broker"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// RevokeCredentialBroker requests closure of the exact launch from the
// installed broker's independent Unix control endpoint.
func (r Runner) RevokeCredentialBroker(ctx context.Context, ref contracts.LaunchRef) error {
	if !r.CredentialBroker {
		return contracts.Reject(contracts.CodeConflict, "worker has no credential broker configured")
	}
	return broker.Revoke(ctx, ref)
}

// CloseUndispatchedBrokerGrant is limited to a controller that has already
// fenced the exact worker launch before its first start.
func (r Runner) CloseUndispatchedBrokerGrant(ctx context.Context, ref contracts.LaunchRef) error {
	if !r.CredentialBroker {
		return contracts.Reject(contracts.CodeConflict, "worker has no credential broker configured")
	}
	return broker.CloseUndispatched(ctx, ref)
}
