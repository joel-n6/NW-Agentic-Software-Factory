package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

// Readback is scoped to one configured repository per watcher process.
// Leave time for several bounded anonymous API calls within the retry interval.
const releaseWatchRetry = 15 * time.Minute

type releaseWatchStatus struct {
	Calendar providerconfig.ReleaseCalendar    `json:"calendar"`
	State    string                            `json:"state"`
	Reason   string                            `json:"reason,omitempty"`
	Proposal *providerconfig.ScheduledProposal `json:"proposal,omitempty"`
}

func releaseWatch(ctx context.Context, args []string, output io.Writer) error {
	flags := flag.NewFlagSet("release watch", flag.ContinueOnError)
	flags.SetOutput(output)
	settings := flags.String("settings", "", "Absolute owner-only factory settings directory")
	once := flags.Bool("once", false, "Check the current release window once")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *settings == "" || scope.Validate() != nil {
		return contracts.Reject(contracts.CodeInvalid, "supply the settings directory and exact repository scope")
	}
	encoder := json.NewEncoder(output)
	for ctx.Err() == nil {
		out, err := checkScheduledRelease(ctx, *settings, *scope, time.Now, github.ObserveReleaseSource)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return err
		}
		if err := encoder.Encode(out); err != nil {
			return err
		}
		if *once {
			return nil
		}
		delay := releaseWatchRetry
		if out.Calendar.Next != nil {
			delay = min(delay, max(time.Second, time.Until(out.Calendar.Next.Cutoff)))
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
	return nil
}

func checkScheduledRelease(ctx context.Context, settings string, scope contracts.Scope, now func() time.Time,
	observe func(context.Context, contracts.PublicGitHubRepository, string, string) (github.ReleaseSource, error)) (releaseWatchStatus, error) {
	snapshot, err := providerconfig.Load(settings)
	if err != nil {
		return releaseWatchStatus{}, err
	}
	calendar, err := snapshot.ReleaseCalendar(scope, now())
	if err != nil {
		return releaseWatchStatus{}, err
	}
	out := releaseWatchStatus{State: "waiting", Calendar: calendar}
	if calendar.Latest == nil {
		out.Reason = "no_current_scheduled_window"
		return out, nil
	}
	previous, err := providerconfig.ReadProposal(settings, scope, calendar.Latest.Cutoff)
	if err != nil {
		return out, err
	}
	if previous != nil {
		return retainedRelease(out, previous, false), nil
	}
	current, err := proposeReleaseSource(ctx, settings, snapshot.Revision, calendar.Latest.Number, scope, now, observe)
	if errors.Is(err, providerconfig.ErrConflict) {
		out.Reason = "settings_changed"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	if current.State != "proposed_for_review" {
		out.State, out.Reason = "hold", current.Reason
		return out, nil
	}
	s := current.Source
	saved, created, err := providerconfig.RecordProposal(ctx, settings, providerconfig.ScheduledProposal{
		SchemaVersion: contracts.Version, Scope: scope, Settings: current.Calendar.Revision, Window: *current.Calendar.Latest,
		Repository: s.Repository, Revision: s.Revision, Branch: s.Branch, PullID: s.PullID,
		PullNumber: s.PullNumber, PullHead: s.PullHead, MergedAt: *s.MergedAt, ObservedAt: s.ObservedAt,
	}, now)
	if errors.Is(err, providerconfig.ErrConflict) {
		out.Reason = "settings_or_window_changed"
		return out, nil
	}
	if err != nil {
		return out, err
	}
	out.Calendar = current.Calendar
	return retainedRelease(out, &saved, created), nil
}

func retainedRelease(out releaseWatchStatus, record *providerconfig.ScheduledProposal, created bool) releaseWatchStatus {
	out.State, out.Proposal = "retained", record
	if created {
		out.State = "proposed_for_review"
	} else if record.Settings != out.Calendar.Revision {
		out.State, out.Reason = "hold", "proposal_uses_earlier_settings"
	}
	return out
}
