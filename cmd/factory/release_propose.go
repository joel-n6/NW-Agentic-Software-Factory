package main

import (
	"context"
	"flag"
	"io"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

type releaseProposal struct {
	SchemaVersion int                            `json:"schema_version"`
	Calendar      providerconfig.ReleaseCalendar `json:"calendar"`
	State         string                         `json:"state"`
	Reason        string                         `json:"reason,omitempty"`
	Source        *github.ReleaseSource          `json:"source,omitempty"`
}

func releasePropose(ctx context.Context, args []string, help io.Writer) (releaseProposal, error) {
	flags := flag.NewFlagSet("release propose", flag.ContinueOnError)
	flags.SetOutput(help)
	settings := flags.String("settings", "", "Absolute owner-only factory settings directory")
	revision := flags.String("revision", "", "Expected settings revision from release window")
	window := flags.Int("window", 0, "Expected latest cutoff number from release window")
	scope := releaseScopeFlags(flags)
	if err := flags.Parse(args); err != nil {
		return releaseProposal{}, err
	}
	if flags.NArg() != 0 || *settings == "" || !contracts.IsDigest(*revision) || *window < 1 || scope.Validate() != nil {
		return releaseProposal{}, contracts.Reject(contracts.CodeInvalid, "supply the settings directory, scope, expected revision and window number")
	}
	return proposeReleaseSource(ctx, *settings, *revision, *window, *scope, time.Now, github.ObserveReleaseSource)
}

func proposeReleaseSource(ctx context.Context, settings, revision string, window int, scope contracts.Scope, now func() time.Time,
	observe func(context.Context, contracts.PublicGitHubRepository, string, string) (github.ReleaseSource, error)) (releaseProposal, error) {
	snapshot, err := providerconfig.Load(settings)
	if err != nil {
		return releaseProposal{}, err
	}
	if snapshot.Revision != revision {
		return releaseProposal{}, providerconfig.ErrConflict
	}
	calendar, err := snapshot.ReleaseCalendar(scope, now())
	if err != nil {
		return releaseProposal{}, err
	}
	out := releaseProposal{SchemaVersion: contracts.Version, Calendar: calendar, State: "hold"}
	if calendar.Mode != "scheduled" || calendar.Latest == nil || calendar.Latest.Number != window {
		out.Reason = "expected_window_inactive"
		return out, nil
	}
	policy, err := snapshot.ReleasePolicy(scope)
	if err != nil {
		return releaseProposal{}, err
	}
	if policy.GitHub == nil {
		out.Reason = "repository_source_unconfigured"
		return out, nil
	}
	source, err := observe(ctx, *policy.GitHub, policy.Branch, policy.Strategy)
	if err != nil {
		return releaseProposal{}, err
	}
	current, err := providerconfig.Load(settings)
	if err != nil {
		return releaseProposal{}, err
	}
	if current.Revision != revision {
		out.Reason = "settings_changed_during_observation"
		return out, nil
	}
	if calendar.Next != nil && !now().Before(calendar.Next.Cutoff) {
		out.Reason = "release_window_changed_during_observation"
		return out, nil
	}
	out.Source = &source
	if source.State != "source_observed" {
		out.Reason = source.Reason
		return out, nil
	}
	if source.MergedAt == nil || source.MergedAt.After(calendar.Latest.Cutoff) {
		out.Reason = "protected_tip_merged_after_cutoff"
		return out, nil
	}
	out.State = "proposed_for_review"
	return out, nil
}
