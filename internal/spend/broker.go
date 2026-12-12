package spend

import (
	"bytes"
	"context"
	"encoding/json/jsontext"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend/apfs"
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

// BrokerDirectory selects exactly one identity format. A stable pin must
// never be retried as a device/inode pin if volume inspection fails.
type BrokerDirectory struct {
	SHA256 string
	APFS   bool
}

func BrokerDirectoryDigest(root *os.Root, stable bool) (string, error) {
	if stable {
		pin, err := apfs.Digest(root)
		if err != nil {
			return "", ErrUnavailable
		}
		return pin, nil
	}
	return fundingDirectory(root)
}

// BrokerLedgerDigest verifies an existing pool and fingerprints its exact
// reservations. The external broker guard compares this pin before provisioning
// or starting an installation.
func BrokerLedgerDigest(ctx context.Context, path string, pool Pool, identity BrokerDirectory) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	var digest string
	err := withLedger(ctx, path, pool, func(root *os.Root, current ledger, _ int64) error {
		actual, err := BrokerDirectoryDigest(root, identity.APFS)
		if err != nil || actual != identity.SHA256 {
			return ErrUnavailable
		}
		digest, err = contracts.Digest(current)
		return err
	})
	return digest, err
}

// ReserveBrokerDispatch atomically consumes both the launch and its bearer
// against the pinned broker pool. The caller verifies the current ledger
// against the external checkpoint and durably advances it to the next digest
// while this function still holds the ledger lock. No failed checkpoint can
// authorize a dispatch or publish the new local ledger.
func ReserveBrokerDispatch(ctx context.Context, path string, identity BrokerDirectory, grant Grant, checkpoint func(current, next string) error) (string, error) {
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
		actual, err := BrokerDirectoryDigest(root, identity.APFS)
		now := time.Now().UTC()
		if err != nil || actual != identity.SHA256 || now.Before(grant.NotBefore) || !now.Before(grant.ExpiresAt) {
			return ErrUnavailable
		}
		before, err := contracts.Digest(current)
		if err != nil || checkpoint == nil {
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
		if grant.WorstCaseMicroUSD > left || len(current.Reservations) == maxReservations {
			return ErrExhausted
		}
		current.Reservations = append(current.Reservations, reservation{
			LaunchSHA256: launch, CredentialSHA256: grant.CredentialSHA256, GrantSHA256: approved,
			AmountMicroUSD: grant.WorstCaseMicroUSD, ReservedAt: now,
		})
		next, err := encodeLedger(current)
		if err != nil || ctx.Err() != nil {
			return ErrUnavailable
		}
		if err := checkpoint(before, contracts.SHA256(next)); err != nil {
			return err
		}
		if err := publishLedgerBytes(root, next, false); err != nil {
			return ErrUnavailable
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

// BrokerCharge contains only the reservation fields needed to evaluate limits.
type BrokerCharge struct {
	LaunchSHA256 string
	Amount       int64
	At           time.Time
}

// BrokerCharges reads the same ledger as dispatch, under the independent
// checkpoint held by the caller. Never infer an empty ledger from an error.
func BrokerCharges(ctx context.Context, path string, pool Pool, identity BrokerDirectory, pin string) ([]BrokerCharge, error) {
	ctx, cancel := context.WithTimeout(ctx, reservationTimeout)
	defer cancel()
	var out []BrokerCharge
	err := withLedger(ctx, path, pool, func(root *os.Root, current ledger, _ int64) error {
		actual, err := BrokerDirectoryDigest(root, identity.APFS)
		if err != nil || actual != identity.SHA256 || len(current.Pending) != 0 {
			return ErrUnavailable
		}
		digest, err := contracts.Digest(current)
		if err != nil || digest != pin {
			return ErrUnavailable
		}
		for _, r := range current.Reservations {
			out = append(out, BrokerCharge{r.LaunchSHA256, r.AmountMicroUSD, r.ReservedAt})
		}
		return nil
	})
	return out, err
}
