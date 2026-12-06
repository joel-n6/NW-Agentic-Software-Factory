package spend

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// BrokerProjection is the single tool-free request that an approved broker
// operation can send. A native harness envelope never becomes the outbound body.
type BrokerProjection struct {
	body       []byte
	promptSHA  string
	model      string
	publicTask bool
}

// BrokerInputTokenLimit budgets the entire published context window for both
// supported models. Unattended approvals cannot reserve against a lower
// claimed token count.
const BrokerInputTokenLimit = fundedLunaFullContext

// NewBrokerProjection checks the quote against the exact supported task and
// reuses the reviewed gateway's pricing and projection rules.
func NewBrokerProjection(task *contracts.PublicTaskInput, quote ReviewedQuote) (BrokerProjection, int64, error) {
	projection := BrokerProjection{
		model: contracts.CodexSmokeModel, promptSHA: contracts.SHA256([]byte(contracts.ReviewedClampPrompt)),
	}
	var err error
	if task == nil {
		projection.body, err = textProjectionBody(projection.model, taskMessages(contracts.ReviewedClampPrompt))
	} else {
		if task.Repair != nil {
			return BrokerProjection{}, 0, errors.New("broker approval requires an initial public task")
		}
		var reviewed PublicTaskProjection
		reviewed, projection.body, _, err = ReviewPublicTaskBodies(*task)
		projection.model, projection.promptSHA, projection.publicTask = reviewed.Binding.EffectiveModel(), reviewed.Binding.PromptSHA256, true
	}
	if err != nil || len(projection.body) > maxRequest || contracts.SHA256(projection.body) != quote.ProjectedRequestSHA256 {
		return BrokerProjection{}, 0, errors.New("broker quote differs from the exact public request")
	}
	if quote.MaxInputTokens != BrokerInputTokenLimit || quote.CacheWriteMicroUSDPerMillion < quote.InputMicroUSDPerMillion ||
		projection.model == contracts.PublicTaskLunaModel && !task.FundedPublicTask {
		return BrokerProjection{}, 0, errors.New("broker quote requires the independently reviewed full-context bound")
	}
	amount, err := quote.worstCaseFor(projection.model)
	return projection, amount, err
}

// Match accepts the exact canonical projection or a valid native envelope that
// projects to those bytes. The caller receives a fresh copy of the approved
// body regardless of the order or representation of native fields.
func (p BrokerProjection) Match(raw []byte) []byte {
	if len(p.body) == 0 || len(raw) == 0 || len(raw) > maxRequest {
		return nil
	}
	if !bytes.Equal(p.body, raw) {
		if !jsontext.Value(raw).IsValid() || !matchesModel(raw, p.model) {
			return nil
		}
		digest, err := projectedRequestDigestFor(raw, p.model, p.promptSHA, p.publicTask)
		if err != nil || digest != contracts.SHA256(p.body) {
			return nil
		}
	}
	return bytes.Clone(p.body)
}

// BrokerLedgerIdentity binds a broker configuration to a real private
// directory. Copying that configuration to a new state directory fails closed.
func BrokerLedgerIdentity(path string) (string, error) {
	root, err := privateRoot(path)
	if err != nil {
		return "", err
	}
	defer root.Close()
	return fundingDirectory(root)
}

// VerifyBrokerLedger opens an existing aggregate pool without initializing or
// resetting it.
func VerifyBrokerLedger(ctx context.Context, path string, pool Pool, identity string) error {
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	return withLedger(ctx, path, pool, func(root *os.Root, _ ledger, _ int64) error {
		actual, err := fundingDirectory(root)
		if err != nil || actual != identity {
			return ErrUnavailable
		}
		return nil
	})
}

// ReserveBrokerDispatch atomically consumes both the launch and its bearer
// against the pinned broker pool, using the same ledger as other spend gates.
func ReserveBrokerDispatch(ctx context.Context, path, identity string, grant Grant) (string, error) {
	if err := grant.validate(); err != nil {
		return "", err
	}
	launch, err := contracts.Digest(grant.Launch)
	if err != nil {
		return "", err
	}
	approved, err := contracts.Digest(grant)
	if err != nil {
		return "", err
	}
	dispatch := contracts.SHA256([]byte("factory-broker-dispatch-v1/" + approved))
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	err = withLedger(ctx, path, grant.Pool, func(root *os.Root, current ledger, left int64) error {
		actual, err := fundingDirectory(root)
		now := time.Now().UTC()
		if err != nil || actual != identity || now.Before(grant.NotBefore) || !now.Before(grant.ExpiresAt) {
			return ErrUnavailable
		}
		for _, old := range current.Reservations {
			if old.LaunchSHA256 == launch || old.CredentialSHA256 == grant.CredentialSHA256 {
				return ErrConsumed
			}
		}
		for _, old := range current.Pending {
			if old.LaunchSHA256 == launch || old.CredentialSHA256 == grant.CredentialSHA256 {
				return ErrConsumed
			}
		}
		if err := appendReservation(root, current, left, reservation{
			LaunchSHA256: launch, CredentialSHA256: grant.CredentialSHA256, GrantSHA256: approved,
			AmountMicroUSD: grant.WorstCaseMicroUSD, ReservedAt: now,
		}); err != nil {
			return err
		}
		if observed := time.Now().UTC(); ctx.Err() != nil || observed.Before(grant.NotBefore) || !observed.Before(grant.ExpiresAt) {
			return ErrUnavailable
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return dispatch, nil
}
