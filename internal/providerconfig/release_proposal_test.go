package providerconfig

import (
	"os"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// A schedule with a fractional-hour offset must not make a retained proposal
// compare unequal to itself after a JSON round trip.
func TestRetainedProposalComparesEqualAcrossReadsInOffsetZone(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	kolkata, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Skip("time zone data unavailable:", err)
	}
	repo := contracts.PublicGitHubRepository{Owner: "fixture", Name: "release", ID: 100}
	scope := contracts.Scope{ProjectID: "test", RepositoryID: "a", SourceID: "native"}
	policy := ReleasePolicy{GitHub: &repo, Branch: "main", Strategy: "squash",
		Schedule: &PreviewSchedule{EveryWeeks: 1, FirstDate: "2026-12-04", Cutoff: "17:00", TimeZone: "Asia/Kolkata"}}
	config := Empty()
	config.Repositories = []Repository{{Scope: scope, Allowed: []string{}, Release: &policy}}
	settings, err := Save(t.Context(), dir, "", config)
	if err != nil {
		t.Fatal(err)
	}
	cutoff := time.Date(2026, 12, 4, 17, 0, 0, 0, kolkata)
	clock := cutoff.Add(time.Minute)
	now := func() time.Time { return clock }
	proposal := ScheduledProposal{
		SchemaVersion: contracts.Version, Scope: scope, Settings: settings.Revision,
		Window: ReleaseWindow{Number: 1, Cutoff: cutoff}, Repository: repo, Branch: "main",
		Revision: contracts.SHA256([]byte("integration")), PullID: 22, PullNumber: 23,
		PullHead: contracts.SHA256([]byte("head")), MergedAt: cutoff.Add(-time.Minute), ObservedAt: clock,
	}
	saved, created, err := RecordProposal(t.Context(), dir, proposal, now)
	if err != nil || !created {
		t.Fatalf("record proposal: created=%v err=%v", created, err)
	}
	first, err := ReadProposal(dir, scope, cutoff)
	if err != nil || first == nil {
		t.Fatalf("first read: %v", err)
	}
	second, err := ReadProposal(dir, scope, cutoff)
	if err != nil || second == nil {
		t.Fatalf("second read: %v", err)
	}
	if *first != *second || *first != saved {
		t.Fatalf("the same retained proposal compared unequal:\nsaved  %+v\nfirst  %+v\nsecond %+v", saved, *first, *second)
	}
	if !first.Window.Cutoff.Equal(cutoff) {
		t.Fatalf("cutoff instant changed: got %s, want %s", first.Window.Cutoff, cutoff)
	}
	replay, created, err := RecordProposal(t.Context(), dir, proposal, now)
	if err != nil || created || replay != saved {
		t.Fatalf("replay did not return the retained proposal: created=%v err=%v", created, err)
	}
}
