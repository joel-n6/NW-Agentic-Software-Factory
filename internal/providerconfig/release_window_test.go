package providerconfig

import (
	"errors"
	"testing"
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

func TestReleaseCalendarUsesScopeRevisionAndNominalPilotWindows(t *testing.T) {
	a := contracts.Scope{ProjectID: "factory", RepositoryID: "repo-a", SourceID: "native"}
	b := contracts.Scope{ProjectID: "factory", RepositoryID: "repo-b", SourceID: "native"}
	s := Snapshot{Revision: contracts.SHA256([]byte("fixture settings")), Config: Empty()}
	s.Config.Repositories = []Repository{
		{Scope: a, Allowed: []string{}, Release: &ReleasePolicy{
			Branch: "main", Strategy: "squash", PilotWindows: 3,
			Schedule: &PreviewSchedule{EveryWeeks: 2, FirstDate: "2026-12-11", Cutoff: "15:00", TimeZone: "America/Los_Angeles"},
		}},
		{Scope: b, Allowed: []string{}, Release: &ReleasePolicy{Branch: "develop", Strategy: "merge"}},
	}
	at := time.Date(2027, 1, 8, 23, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		now   time.Time
		index int
	}{
		{at.Add(-time.Second), 2},
		{at, 3},
	} {
		got, err := s.ReleaseCalendar(a, tc.now)
		if err != nil || got.Revision != s.Revision || got.Scope != a || got.Mode != "scheduled" ||
			got.Latest == nil || got.Latest.Number != tc.index || !got.Latest.Pilot ||
			got.Next == nil || got.Next.Number != tc.index+1 || got.Next.Pilot != (tc.index == 2) {
			t.Fatalf("unexpected window at %s: %+v, %v", tc.now, got, err)
		}
	}
	before, err := s.ReleaseCalendar(a, time.Date(2026, 11, 27, 23, 0, 0, 0, time.UTC))
	if err != nil || before.Latest != nil || before.Next == nil || before.Next.Number != 1 {
		t.Fatalf("anchor did not set first opportunity: %+v, %v", before, err)
	}
	manual, err := s.ReleaseCalendar(b, at)
	if err != nil || manual.Mode != "manual" || manual.Latest != nil || manual.Next != nil {
		t.Fatalf("foreign repository inherited the schedule: %+v, %v", manual, err)
	}
	b.SourceID = "other"
	if _, err := s.ReleaseCalendar(b, at); !errors.Is(err, ErrDenied) {
		t.Fatalf("foreign source accepted: %v", err)
	}
}

func TestCutoffHandlesTimeZoneTransitions(t *testing.T) {
	for _, tc := range []struct{ zone, wall, expected string }{
		{"America/Los_Angeles", "2026-03-08T02:45:00Z", "2026-03-08T10:00:00Z"},
		{"America/Los_Angeles", "2026-11-01T01:15:00Z", "2026-11-01T09:15:00Z"},
		{"America/Los_Angeles", "2026-11-08T01:15:00Z", "2026-11-08T09:15:00Z"},
		{"Pacific/Apia", "2011-12-30T18:45:00Z", "2011-12-30T10:00:00Z"},
		{"UTC", "2026-11-01T01:15:00Z", "2026-11-01T01:15:00Z"},
	} {
		t.Run(tc.zone+"/"+tc.wall, func(t *testing.T) {
			wall, err := time.Parse(time.RFC3339, tc.wall)
			if err != nil {
				t.Fatal(err)
			}
			loc, err := time.LoadLocation(tc.zone)
			if err != nil {
				t.Fatal(err)
			}
			got := resolveCutoff(wall, loc).UTC().Format(time.RFC3339)
			if got != tc.expected {
				t.Fatalf("resolved to %s, want %s", got, tc.expected)
			}
		})
	}
}
