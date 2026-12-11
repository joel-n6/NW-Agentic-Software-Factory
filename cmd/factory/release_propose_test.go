package main

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestReleaseProposalBindsSettingsWindowAndCutoff(t *testing.T) {
	for _, tc := range []struct {
		name, reason string
		window       int
	}{
		{"candidate source", "", 1},
		{"wrong window", "expected_window_inactive", 2},
		{"settings changed", "settings_changed_during_observation", 1},
		{"window rolled", "release_window_changed_during_observation", 1},
		{"merged after cutoff", "protected_tip_merged_after_cutoff", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
			config := providerconfig.Empty()
			scope := contracts.Scope{ProjectID: "fixture", RepositoryID: "repo", SourceID: "native"}
			repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 9007199254740993}
			config.Repositories = []providerconfig.Repository{{Scope: scope, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{
				Branch: "main", Strategy: "squash", PilotWindows: 3, GitHub: &repo,
				Schedule: &providerconfig.PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "UTC"},
			}}}
			saved, err := providerconfig.Save(t.Context(), dir, "", config)
			if err != nil {
				t.Fatal(err)
			}
			cutoff := time.Date(2026, 12, 4, 17, 0, 0, 0, time.UTC)
			clock := cutoff.Add(time.Hour)
			observed := false
			out, err := proposeReleaseSource(t.Context(), dir, saved.Revision, tc.window, scope,
				func() time.Time { return clock },
				func(ctx context.Context, got contracts.PublicGitHubRepository, branch, strategy string) (github.ReleaseSource, error) {
					observed = true
					if got != repo || branch != "main" || strategy != "squash" {
						t.Fatal("proposal accessed a source outside the saved policy")
					}
					merged := cutoff
					switch tc.reason {
					case "settings_changed_during_observation":
						config.Repositories[0].Release.PilotWindows = 2
						if _, err := providerconfig.Save(ctx, dir, saved.Revision, config); err != nil {
							t.Fatal(err)
						}
					case "release_window_changed_during_observation":
						clock = cutoff.AddDate(0, 0, 7)
					case "protected_tip_merged_after_cutoff":
						merged = cutoff.Add(time.Second)
					}
					return github.ReleaseSource{State: "source_observed", MergedAt: &merged}, nil
				})
			if err != nil || out.Reason != tc.reason || out.Calendar.Scope != scope || out.Calendar.Revision != saved.Revision {
				t.Fatalf("unexpected proposal: %+v, %v", out, err)
			}
			if tc.window != 1 && observed {
				t.Fatal("inactive window contacted the repository")
			}
			if (out.State == "proposed_for_review") != (tc.reason == "") {
				t.Fatalf("unexpected proposal state: %+v", out)
			}
		})
	}
}
