package github

import (
	"context"
	"fmt"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// A single bounded inventory for the four CI rows. Keep this separate from
// review dispositions and the delegated controller's own merge-time checks.
func observeFactoryCI(ctx context.Context, p *probe, root string, t ReviewGateTarget, now func() time.Time) []ReviewGateResult {
	pins := delegatedChecks(contracts.ReviewProfiles{Solo: t.Solo, Code: t.Code, Security: t.Security})
	rows := make([]ReviewGateResult, 4)
	for i := range rows {
		rows[i] = ReviewGateResult{Expected: pins[i], State: "unconfirmed", Reason: "ci_inventory_unconfirmed"}
	}
	path := root + "/commits/" + t.Pull.HeadSHA
	var suites struct {
		Total *int `json:"total_count"`
	}
	if _, why := p.get(ctx, path+"/check-suites?per_page=1", &suites); why != "" || suites.Total == nil || *suites.Total < 0 || *suites.Total >= maxSuites {
		return rows
	}
	var inventory struct {
		Count *int       `json:"total_count"`
		Runs  []checkRun `json:"check_runs"`
	}
	h, why := p.get(ctx, path+"/check-runs?filter=all&per_page=100", &inventory)
	if why != "" || len(h.Values("Link")) != 0 || inventory.Count == nil || inventory.Runs == nil || *inventory.Count != len(inventory.Runs) || len(inventory.Runs) >= 100 {
		return rows
	}
	seen := map[uint64]bool{}
	byName := map[string][]checkRun{}
	for _, run := range inventory.Runs {
		if run.ID == 0 || seen[run.ID] {
			return rows
		}
		seen[run.ID] = true
		byName[run.Name] = append(byName[run.Name], run)
	}
	observed := now()
	for i := range rows {
		row := &rows[i]
		matches := byName[row.Expected.Name]
		switch {
		case len(matches) == 0:
			row.State, row.Reason = "missing", "ci_check_missing"
		case len(matches) != 1 || matches[0].App.ID != row.Expected.AppID:
			row.State, row.Reason = "unconfirmed", "ci_producer_or_run_ambiguous"
		default:
			row.Check, row.State, row.Reason = evaluateCheck(t.Pull, matches[0], observed)
		}
		if row.Check != nil {
			row.Evidence = fmt.Sprintf("https://github.com/%s/%s/runs/%d", t.Pull.Owner, t.Pull.Repository, row.Check.ID)
		}
	}
	return rows
}
