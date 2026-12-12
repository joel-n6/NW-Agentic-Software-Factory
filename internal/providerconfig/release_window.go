package providerconfig

import (
	"time"

	"github.com/joel-n6/NW-Agentic-Software-Factory/internal/contracts"
)

// ReleaseWindow is a nominal release opportunity in the saved policy. It
// does not record whether an operator actually cut a release at the cutoff.
type ReleaseWindow struct {
	Number int       `json:"number"`
	Cutoff time.Time `json:"cutoff"`
	Pilot  bool      `json:"pilot"`
}

type ReleaseCalendar struct {
	Scope    contracts.Scope `json:"scope"`
	Revision string          `json:"revision"`
	Mode     string          `json:"mode"`
	TimeZone string          `json:"time_zone,omitempty"`
	Latest   *ReleaseWindow  `json:"latest,omitempty"`
	Next     *ReleaseWindow  `json:"next,omitempty"`
}

func (s Snapshot) ReleaseCalendar(scope contracts.Scope, now time.Time) (ReleaseCalendar, error) {
	for _, repo := range s.Config.Repositories {
		if repo.Scope == scope {
			return releaseCalendar(repo, s.Revision, now)
		}
	}
	return ReleaseCalendar{}, ErrDenied
}

func (s Snapshot) ReleaseCalendars(now time.Time) []ReleaseCalendar {
	results := make([]ReleaseCalendar, 0, len(s.Config.Repositories))
	for _, repo := range s.Config.Repositories {
		calendar, err := releaseCalendar(repo, s.Revision, now)
		if err != nil {
			calendar = ReleaseCalendar{Scope: repo.Scope, Revision: s.Revision, Mode: "unconfirmed"}
		}
		results = append(results, calendar)
	}
	return results
}

func releaseCalendar(repo Repository, revision string, now time.Time) (ReleaseCalendar, error) {
	out := ReleaseCalendar{Scope: repo.Scope, Revision: revision, Mode: "unset"}
	if repo.Release == nil {
		return out, nil
	}
	if !repo.Release.valid() {
		return ReleaseCalendar{}, ErrInvalid
	}
	out.Mode = "manual"
	schedule := repo.Release.Schedule
	if schedule == nil {
		return out, nil
	}
	out.Mode, out.TimeZone = "scheduled", schedule.TimeZone
	location, err := time.LoadLocation(schedule.TimeZone)
	if err != nil {
		return ReleaseCalendar{}, err
	}
	first, _ := time.Parse(time.DateOnly, schedule.FirstDate)
	clock, _ := time.Parse("15:04", schedule.Cutoff)
	local := now.In(location)
	if local.Year() < 1 || local.Year() > 9999 {
		return ReleaseCalendar{}, ErrInvalid
	}
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	period := 7 * schedule.EveryWeeks
	// The day index runs in the civil calendar. Sub on time.Time only spans
	// about 292 years, so compare whole UTC days as Unix seconds instead.
	days := (today.Unix() - first.Unix()) / 86400
	index := 0
	if days > 0 {
		index = int(days) / period
	}
	window := func(index int) *ReleaseWindow {
		date := first.AddDate(0, 0, index*period)
		if date.Year() > 9999 {
			return nil
		}
		wall := date.Add(time.Duration(clock.Hour())*time.Hour + time.Duration(clock.Minute())*time.Minute)
		cutoff := resolveCutoff(wall, location)
		if cutoff.IsZero() || cutoff.Year() > 9999 {
			return nil
		}
		return &ReleaseWindow{Number: index + 1, Cutoff: cutoff, Pilot: index < repo.Release.PilotWindows}
	}
	current := window(index)
	if current == nil {
		return ReleaseCalendar{}, ErrInvalid
	}
	if !now.Before(current.Cutoff) {
		out.Latest, out.Next = current, window(index+1)
	} else {
		out.Next = current
		if index > 0 {
			out.Latest = window(index - 1)
		}
	}
	return out, nil
}

// A repeated wall time uses its later occurrence. A skipped wall time uses
// the first real instant after the gap, so the cutoff never opens early.
// ZoneBounds supplies transitions without guessing time.Date's DST choice.
func resolveCutoff(wall time.Time, location *time.Location) time.Time {
	var exact, afterGap time.Time
	end := wall.Add(36 * time.Hour)
	for segment := wall.Add(-36 * time.Hour).In(location); segment.Before(end); {
		start, next := segment.ZoneBounds()
		_, offset := segment.Zone()
		instant := wall.Add(-time.Duration(offset) * time.Second).In(location)
		switch {
		case (start.IsZero() || !instant.Before(start)) && (next.IsZero() || instant.Before(next)):
			if instant.After(exact) {
				exact = instant
			}
		case !start.IsZero() && instant.Before(start) && (afterGap.IsZero() || start.Before(afterGap)):
			afterGap = start
		}
		if next.IsZero() || !next.After(segment) {
			break
		}
		segment = next.In(location)
	}
	if !exact.IsZero() {
		return exact
	}
	return afterGap
}
