package brokerpolicy

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

type installedBudget struct {
	Revision string                 `json:"revision"`
	Policy   contracts.BudgetPolicy `json:"policy"`
}

func (b *installedBudget) valid() bool {
	return b == nil || contracts.IsDigest(b.Revision) && b.Policy.Valid()
}

// Budget is restricted to the enrolled controller. Editing these secondary
// limits cannot initialize a pool, change its balance or approve a launch.
func (p *Policy) Budget(ctx context.Context, uid uint32, change *contracts.BudgetChange) (contracts.BudgetReport, error) {
	var out contracts.BudgetReport
	if !p.controllerAllowed(uid) {
		return out, ErrDenied
	}
	err := p.withApprovals(ctx, func(a *guard, grants []Grant) error {
		report, err := p.usage(ctx, a, grants, nil, 0, time.Now().UTC())
		if err != nil {
			return err
		}
		active := a.state.Budget
		if change != nil {
			if !change.Policy.Valid() || change.Revision != report.Revision {
				return ErrDenied
			}
			var nonce [32]byte
			if _, err := rand.Read(nonce[:]); err != nil {
				return err
			}
			active = &installedBudget{hex.EncodeToString(nonce[:]), change.Policy}
			next := a.state
			next.Budget = active
			if err := publish(a.root, guardName, next, false); err != nil {
				return err
			}
			report.Revision = active.Revision
			report.PolicySHA256, err = contracts.Digest(active.Policy)
		}
		out = report
		return err
	})
	return out, err
}

func (p *Policy) usage(ctx context.Context, a *guard, grants []Grant, next *Grant, amount int64, now time.Time) (contracts.BudgetReport, error) {
	charges, err := spend.BrokerCharges(ctx, p.path, p.config.Pool, p.config.stateDirectory(), a.state.LedgerSHA256)
	if err != nil {
		return contracts.BudgetReport{}, errCheckpoint
	}
	return budgetUsage(a.state.Budget, p.config.Pool.LimitMicroUSD, grants, charges, next, amount, now)
}

func budgetUsage(active *installedBudget, cap int64, grants []Grant, charges []spend.BrokerCharge, next *Grant, amount int64, now time.Time) (contracts.BudgetReport, error) {
	report := contracts.BudgetReport{Lifetime: cap}
	if active != nil {
		report.Revision = active.Revision
		var err error
		report.PolicySHA256, err = contracts.Digest(active.Policy)
		if err != nil {
			return report, err
		}
	}
	refs := map[string]contracts.LaunchRef{}
	for _, g := range grants {
		pin, err := contracts.Digest(g.Launch)
		if err != nil {
			return report, err
		}
		refs[pin] = g.Launch
	}
	scopes := map[contracts.Scope]contracts.BudgetUsage{}
	var task int64
	var attempts int
	for _, c := range charges {
		ref, ok := refs[c.LaunchSHA256]
		if !ok || c.At.After(now) || c.Amount <= 0 || c.Amount > cap-report.Reserved {
			return report, errCheckpoint
		}
		report.Reserved += c.Amount
		u := scopes[ref.Scope]
		t := c.At.UTC()
		if t.Year() == now.Year() && t.Month() == now.Month() {
			u.Month += c.Amount
			report.Installation.Month += c.Amount
			if t.Day() == now.Day() {
				u.Day += c.Amount
				report.Installation.Day += c.Amount
			}
		}
		scopes[ref.Scope] = u
		if next != nil && ref.Scope == next.Launch.Scope && ref.Run == next.Launch.Run {
			task += c.Amount
			attempts++
		}
	}
	for scope, u := range scopes {
		report.Repositories = append(report.Repositories, contracts.RepositoryUsage{Scope: scope, Usage: u})
	}
	if next == nil || active == nil {
		return report, nil
	}
	fits := func(l contracts.BudgetLimits, u contracts.BudgetUsage) bool {
		return amount > 0 && attempts <= l.Repairs && amount <= l.Monthly*10000-u.Month && amount <= l.Daily*10000-u.Day && amount <= l.Task*10000-task
	}
	// The dedicated broker currently dispatches OpenAI only. All its
	// connections share that provider's allowance across repositories.
	b := active.Policy
	if !fits(b.Installation, report.Installation) {
		return report, spend.ErrExhausted
	}
	if l, ok := b.Providers["openai"]; ok && !fits(l, report.Installation) {
		return report, spend.ErrExhausted
	}
	for _, r := range b.Repositories {
		if r.Scope == next.Launch.Scope && !fits(r.Limits, scopes[r.Scope]) {
			return report, spend.ErrExhausted
		}
	}
	return report, nil
}
