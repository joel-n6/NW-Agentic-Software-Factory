package spend

import (
	"context"
	"errors"
	"os"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/worker"
)

// The funded Luna profile books its whole context window. A short prompt or
// provider count does not reduce the reviewed upper bound.
const fundedLunaFullContext = 1_050_000

// FundedPublicTask selects one independently priced launch. The exact task
// projection must also match the operator-approved worker binding.
type FundedPublicTask struct {
	Projection PublicTaskProjection       `json:"projection"`
	PriceBasis FundedPublicTaskPriceBasis `json:"price_basis"`
}

// FundedPublicTaskPriceBasis retains externally attested full-context rates.
// The operator must include the applicable regional and cache-write costs.
type FundedPublicTaskPriceBasis struct {
	SchemaVersion                int       `json:"schema_version"`
	Model                        string    `json:"model"`
	ServiceTier                  string    `json:"service_tier"`
	Region                       string    `json:"region"`
	ContextBand                  string    `json:"context_band"`
	MaxInputTokens               int64     `json:"max_input_tokens"`
	InputMicroUSDPerMillion      int64     `json:"input_micro_usd_per_million"`
	CacheWriteMicroUSDPerMillion int64     `json:"cache_write_micro_usd_per_million"`
	OutputMicroUSDPerMillion     int64     `json:"output_micro_usd_per_million"`
	SourceEvidenceSHA256         string    `json:"source_evidence_sha256"`
	ExpiresAt                    time.Time `json:"expires_at"`
}

func (task FundedPublicTask) matches(q *ReviewedQuote, terms Grant) error {
	p, b := task.Projection, task.PriceBasis
	digest, err := contracts.Digest(b)
	if q == nil || err != nil || !p.Binding.FundedPublicTask || p.Binding.Model != contracts.PublicTaskLunaModel ||
		!contracts.IsDigest(p.Binding.TaskSHA256) || !contracts.IsDigest(p.Binding.PromptSHA256) ||
		p.RequestSHA256 != q.ProjectedRequestSHA256 || b.SchemaVersion != version ||
		b.Model != p.Binding.Model || q.Model != b.Model || b.ServiceTier != "default" ||
		b.Region != "global-or-regional-upper" || b.ContextBand != "full-context" ||
		b.MaxInputTokens != fundedLunaFullContext || q.MaxInputTokens != b.MaxInputTokens ||
		b.InputMicroUSDPerMillion < 1 || b.CacheWriteMicroUSDPerMillion < b.InputMicroUSDPerMillion || b.OutputMicroUSDPerMillion < 1 ||
		q.InputMicroUSDPerMillion != b.InputMicroUSDPerMillion || q.CacheWriteMicroUSDPerMillion != b.CacheWriteMicroUSDPerMillion ||
		q.OutputMicroUSDPerMillion != b.OutputMicroUSDPerMillion || !contracts.IsDigest(b.SourceEvidenceSHA256) ||
		b.ExpiresAt.IsZero() || b.ExpiresAt.Location() != time.UTC || b.ExpiresAt.Before(q.ExpiresAt) ||
		digest != q.PricingEvidenceSHA256 || !q.ExpiresAt.Equal(terms.ExpiresAt) {
		return errors.New("funded public task requires its exact Luna projection and independently reviewed full-context quote")
	}
	if terms.Launch.StepID != "builder" || terms.Launch.AttemptID != "one" || terms.Launch.LaunchID != "public-file" {
		return errors.New("funded public task requires the scheduled initial builder launch")
	}
	if terms.Pool.LimitMicroUSD != terms.WorstCaseMicroUSD {
		return errors.New("funded public task requires an exact one-dispatch child pool")
	}
	return nil
}

// CheckFundedActivation verifies the independently named journal and virgin
// child pool before the gateway custodian opens its upstream credential.
// Checking the pool does not reserve funds or issue a dispatch permit.
func CheckFundedActivation(ctx context.Context, path string, e PendingEnrollment) error {
	if e.FundedPublicTask == nil {
		return errors.New("activation requires a funded public task enrollment")
	}
	if err := e.validate(); err != nil {
		return err
	}
	if id, err := worker.JournalID(e.Worker.StateRoot); err != nil || id != e.Worker.JournalSHA256 {
		return errors.New("cannot verify the approved funded worker journal")
	}
	ctx, stop := context.WithTimeout(ctx, reservationTimeout)
	defer stop()
	return e.checkPool(ctx, path)
}

func (e PendingEnrollment) checkPool(ctx context.Context, path string) error {
	return withLedger(ctx, path, e.Terms.Pool, func(_ *os.Root, state ledger, left int64) error {
		if e.FundedPublicTask != nil {
			if !e.quoteCurrent() {
				return errors.New("funded public task quote is expired or its sealed route changed")
			}
			if len(state.Reservations) != 0 || len(state.Pending) != 0 || left != e.Terms.WorstCaseMicroUSD {
				return errors.New("funded public task child pool is no longer fresh and exactly funded")
			}
		}
		return nil
	})
}
