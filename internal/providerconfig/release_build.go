package providerconfig

import (
	"context"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ObserveSelectedBuild reads one eligible attempt without dispatching new work.
func ObserveSelectedBuild(ctx context.Context, path string, scope contracts.Scope, revision string, run, attempt uint64) (github.ReleaseBuild, error) {
	return observeSelectedBuild(ctx, path, scope, revision, run, attempt, time.Now, github.ObserveReleaseBuild)
}

func observeSelectedBuild(ctx context.Context, path string, scope contracts.Scope, revision string, run, attempt uint64,
	now func() time.Time, observe func(context.Context, github.ReleaseBuildTarget) (github.ReleaseBuild, error),
) (github.ReleaseBuild, error) {
	receipt, err := ReadCurrentCandidateSelection(path, scope, revision, now())
	if err != nil {
		return github.ReleaseBuild{}, err
	}
	if receipt == nil || receipt.RecordedAt.IsZero() {
		return github.ReleaseBuild{}, ErrConflict
	}
	p := receipt.Selection.Proposal
	reserved, err := readBuildReservation(path, receipt)
	if err != nil {
		return github.ReleaseBuild{}, err
	}
	var intent string
	var dispatchedAt time.Time
	if reserved != nil {
		intent, err = reserved.Plan.Intent()
		if err != nil {
			return github.ReleaseBuild{}, err
		}
		dispatchedAt = reserved.At
	}
	report, err := observe(ctx, github.ReleaseBuildTarget{Repository: p.Repository, Branch: p.Branch,
		Revision: p.Revision, SelectedAt: receipt.RecordedAt, DispatchReservedAt: dispatchedAt,
		RunID: run, Attempt: attempt, Intent: intent})
	if err != nil {
		return github.ReleaseBuild{}, err
	}
	current, err := ReadCurrentCandidateSelection(path, scope, revision, now())
	if err != nil || current == nil || *current != *receipt {
		return github.ReleaseBuild{}, ErrConflict
	}
	latest, err := readBuildReservation(path, current)
	if err != nil || (latest == nil) != (reserved == nil) || latest != nil && *latest != *reserved {
		return github.ReleaseBuild{}, ErrConflict
	}
	return report, nil
}
