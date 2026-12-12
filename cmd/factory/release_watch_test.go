package main

import (
	"context"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/adapters/github"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/providerconfig"
)

func TestReleaseWatchKeepsOneScopedProposalAcrossConcurrentRuns(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a := contracts.Scope{ProjectID: "fixture", RepositoryID: "a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "fixture", RepositoryID: "b", SourceID: "native"}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 9007199254740993}
	config := providerconfig.Empty()
	config.Repositories = []providerconfig.Repository{
		{Scope: a, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{
			Branch: "main", Strategy: "squash", GitHub: &repo,
			Reviews: &contracts.ReviewProfiles{
				Code:     contracts.ReviewCheck{Name: "Code review", AppID: 20},
				Security: contracts.ReviewCheck{Name: "Security review", AppID: 21},
			},
			Schedule: &providerconfig.PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "UTC"},
		}},
		{Scope: b, Allowed: []string{}, Release: &providerconfig.ReleasePolicy{Branch: "develop", Strategy: "merge"}},
	}
	saved, err := providerconfig.Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	clock := time.Date(2026, 12, 4, 17, 30, 0, 0, time.UTC)
	now := func() time.Time { return clock }
	ready := make(chan struct{}, 2)
	resume := make(chan struct{})
	var watchers sync.WaitGroup
	outcomes := make(chan releaseWatchStatus, 2)
	for _, sha := range []string{contracts.SHA256([]byte("one")), contracts.SHA256([]byte("two"))} {
		watchers.Go(func() {
			status, err := checkScheduledRelease(t.Context(), dir, a, now,
				func(_ context.Context, pinned contracts.PublicGitHubRepository, branch, _ string) (github.ReleaseSource, error) {
					ready <- struct{}{}
					<-resume
					merged := clock.Add(-time.Hour)
					return github.ReleaseSource{State: "source_observed", Repository: pinned, Branch: branch,
						Revision: sha, PullID: 1, PullNumber: 2, PullHead: sha, MergedAt: &merged, ObservedAt: clock}, nil
				})
			if err != nil {
				t.Error(err)
			}
			outcomes <- status
		})
	}
	for range 2 {
		select {
		case <-ready:
		case <-time.After(3 * time.Second):
			close(resume)
			watchers.Wait()
			t.Fatal("both watchers did not reach source observation")
		}
	}
	close(resume)
	watchers.Wait()
	first, second := <-outcomes, <-outcomes
	if first.Proposal == nil || second.Proposal == nil || first.Proposal.Revision != second.Proposal.Revision ||
		!(first.State == "proposed_for_review" && second.State == "retained" || second.State == "proposed_for_review" && first.State == "retained") {
		t.Fatalf("concurrent watchers did not agree on the record: %+v, %+v", first, second)
	}
	noLookup := func(context.Context, contracts.PublicGitHubRepository, string, string) (github.ReleaseSource, error) {
		t.Fatal("retained or manual release contacted GitHub")
		return github.ReleaseSource{}, nil
	}
	retained, err := checkScheduledRelease(t.Context(), dir, a, now, noLookup)
	if err != nil || retained.State != "retained" || retained.Proposal.Revision != first.Proposal.Revision {
		t.Fatalf("restart did not retain the proposal: %+v, %v", retained, err)
	}
	target, err := providerconfig.ReviewTarget(dir, a, saved.Revision, clock)
	if err != nil || target.Repository != repo || target.HeadSHA != retained.Proposal.PullHead ||
		target.Profiles.Code.AppID != 20 || target.Profiles.Security.AppID != 21 {
		t.Fatalf("review target did not use both saved pins and exact proposal: %+v, %v", target, err)
	}
	manual, err := checkScheduledRelease(t.Context(), dir, b, now, noLookup)
	if err != nil || manual.State != "waiting" || manual.Proposal != nil {
		t.Fatalf("another scope inherited the record: %+v, %v", manual, err)
	}
	if _, err := providerconfig.Save(t.Context(), dir, saved.Revision, config); err != nil {
		t.Fatal(err)
	}
	changed, err := checkScheduledRelease(t.Context(), dir, a, now, noLookup)
	if err != nil || changed.State != "hold" || changed.Reason != "proposal_uses_earlier_settings" {
		t.Fatalf("a saved proposal became actionable under new settings: %+v, %v", changed, err)
	}
}
