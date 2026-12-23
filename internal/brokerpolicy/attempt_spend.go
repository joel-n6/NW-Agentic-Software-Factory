package brokerpolicy

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/spend"
)

// AttemptSpending takes one checkpointed snapshot for the page. Unmatched
// launches have no entry. Never create an approval or reserve on a read.
func (p *Policy) AttemptSpending(ctx context.Context, uid uint32, pins []string) ([]contracts.AttemptSpend, error) {
	if !p.controllerAllowed(uid) || !contracts.ValidSpendQuery(pins) {
		return nil, ErrDenied
	}
	rows := []contracts.AttemptSpend{}
	err := p.withApprovals(ctx, func(a *guard, grants []Grant) error {
		charges, err := spend.BrokerCharges(ctx, p.path, p.config.Pool, p.config.stateDirectory(), a.state.LedgerSHA256)
		if err != nil {
			return errCheckpoint
		}
		now := time.Now().UTC()
		cap := p.config.Pool.LimitMicroUSD
		active := a.state.Budget
		report, err := budgetUsage(active, cap, grants, charges, nil, 0, now)
		if err != nil {
			return err
		}
		type task struct {
			scope contracts.Scope
			run   contracts.RunRef
		}
		byPin := make(map[string]*Grant, len(grants))
		for i := range grants {
			g := &grants[i]
			pin, err := contracts.Digest(g.Launch)
			if err != nil {
				return errCheckpoint
			}
			if _, exists := byPin[pin]; exists {
				return errCheckpoint
			}
			byPin[pin] = g
		}
		held := map[string]int64{}
		totals := map[task]int64{}
		for _, c := range charges {
			ref := byPin[c.LaunchSHA256].Launch
			held[c.LaunchSHA256] = c.Amount
			totals[task{ref.Scope, ref.Run}] += c.Amount
		}
		for _, pin := range pins {
			g, found := byPin[pin]
			if !found || g.WorkerUID != uid {
				continue
			}
			_, ceiling, err := g.validate(cap)
			if err != nil {
				return errCheckpoint
			}
			ref := g.Launch
			left := report.Lifetime - report.Reserved
			if active != nil {
				used := totals[task{ref.Scope, ref.Run}]
				apply := func(l contracts.BudgetLimits, u contracts.BudgetUsage) {
					left = min(left, l.Monthly*10000-u.Month, l.Daily*10000-u.Day, l.Task*10000-used)
				}
				policy := active.Policy
				apply(policy.Installation, report.Installation)
				if l, ok := policy.Providers["openai"]; ok {
					apply(l, report.Installation)
				}
				for _, r := range policy.Repositories {
					if r.Scope != ref.Scope {
						continue
					}
					var usage contracts.BudgetUsage
					for _, u := range report.Repositories {
						if u.Scope == r.Scope {
							usage = u.Usage
							break
						}
					}
					apply(r.Limits, usage)
				}
			}
			row := contracts.AttemptSpend{LaunchSHA256: pin, ObservedAt: now.Format(time.RFC3339Nano), Ceiling: ceiling, Reserved: held[pin], Remaining: max(0, left)}
			if !row.Matches(pin) {
				return errCheckpoint
			}
			rows = append(rows, row)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}
