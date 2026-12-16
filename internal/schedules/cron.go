// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package schedules

import (
	"fmt"
	"strings"
	"time"
	_ "time/tzdata" // built in: a schedule's zone reads the same on any host or image

	"github.com/robfig/cron/v3"
)

// Spec is a schedule's "when": a five-field cron expression (minute, hour,
// day of month, month, day of week) read in an IANA time zone.
//
// The expression is matched against the zone's wall clock, so 08:00 stays
// 08:00 through daylight saving changes. When the clocks go back, a wall
// clock time that happens twice fires once, the first time; when they go
// forward, the times they skip fire once, as the skip ends (02:30 on the
// day New York jumps from 02:00 to 03:00 fires at 03:00).
type Spec struct {
	expr  string
	sched *cron.SpecSchedule // matched against wall clock times, written as UTC
	loc   *time.Location
}

// parser reads the five standard fields, with names (JAN, MON), ranges,
// lists and steps; not descriptors such as @daily.
var parser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)

// ParseSpec reads a cron expression and a time zone ("": UTC).
func ParseSpec(expr, zone string) (Spec, error) {
	expr = strings.TrimSpace(expr)
	if zone == "" {
		zone = "UTC"
	}
	if zone == "Local" || strings.ContainsAny(zone, " \t") {
		return Spec{}, fmt.Errorf("time_zone must be an IANA time zone such as UTC or Asia/Jakarta, got %q", zone)
	}
	loc, err := time.LoadLocation(zone)
	if err != nil {
		return Spec{}, fmt.Errorf("time_zone must be an IANA time zone such as UTC or Asia/Jakarta, got %q", zone)
	}
	if n := len(strings.Fields(expr)); n != 5 || strings.ContainsAny(expr, "@=") {
		return Spec{}, fmt.Errorf("cron must have five fields (minute, hour, day of month, month, day of week), such as \"0 8 * * *\"; got %q", expr)
	}
	s, err := parser.Parse(expr)
	if err != nil {
		return Spec{}, fmt.Errorf("cron %q: %w", expr, err)
	}
	sched, ok := s.(*cron.SpecSchedule)
	if !ok {
		return Spec{}, fmt.Errorf("cron %q: not a five-field expression", expr)
	}
	sched.Location = time.UTC
	return Spec{expr: expr, sched: sched, loc: loc}, nil
}

// Location is the spec's time zone.
func (s Spec) Location() *time.Location { return s.loc }

// Next is the first fire time strictly after after; zero if there is none
// within five years (a 30 February).
func (s Spec) Next(after time.Time) time.Time {
	w := wallClock(after.In(s.loc))
	// A wall clock time may map to an instant not after after: one the
	// clocks skipped (it fires as the skip ends, with the others skipped),
	// or the second showing of a repeated one (it fired the first time).
	// Keep going: a zone change skips or repeats at most a few hours, so a
	// few hundred matches at most.
	for range 1000 {
		w = s.sched.Next(w)
		if w.IsZero() {
			return time.Time{}
		}
		if t := instant(w, s.loc); t.After(after) {
			return t
		}
	}
	return time.Time{}
}

// Upcoming lists the next n fire times from (and including) first.
func (s Spec) Upcoming(first time.Time, n int) []time.Time {
	out := make([]time.Time, 0, n)
	for t := first; !t.IsZero() && len(out) < n; t = s.Next(t) {
		out = append(out, t)
	}
	return out
}

// MinInterval is the shortest time between two consecutive fires, on the
// wall clock, over the year from from. It stops early at a gap under
// floor, which is then the answer. Zero if the spec never fires.
func (s Spec) MinInterval(from time.Time, floor time.Duration) time.Duration {
	w := s.sched.Next(wallClock(from.In(s.loc)))
	if w.IsZero() {
		return 0
	}
	end := w.AddDate(1, 0, 1)
	shortest := time.Duration(0)
	// A year of fires every minute is 527,040; every five 105,408: few
	// enough to walk (a schedule is checked once, when it is saved).
	for range 600_000 {
		n := s.sched.Next(w)
		if n.IsZero() || n.After(end) {
			break
		}
		if gap := n.Sub(w); shortest == 0 || gap < shortest {
			shortest = gap
			if shortest < floor || shortest <= time.Minute { // cron can't fire closer than a minute
				break
			}
		}
		w = n
	}
	if shortest == 0 { // fires once a year or less: the year is the interval
		shortest = end.Sub(w)
	}
	return shortest
}

// wallClock is t's wall clock time, written as UTC (no daylight saving).
func wallClock(t time.Time) time.Time {
	y, mo, d := t.Date()
	h, mi, sec := t.Clock()
	return time.Date(y, mo, d, h, mi, sec, t.Nanosecond(), time.UTC)
}

// instant is the moment the wall clock w (written as UTC) shows in loc:
// the first, when the clocks go back and it shows twice; the moment the
// skip ends, when they go forward past it.
func instant(w time.Time, loc *time.Location) time.Time {
	var first time.Time
	// The offsets in effect around w: one of them is w's (or both, when
	// it shows twice). Zone changes are months apart.
	for _, probe := range []time.Duration{-26 * time.Hour, 0, 26 * time.Hour} {
		_, off := w.Add(probe).In(loc).Zone()
		t := w.Add(-time.Duration(off) * time.Second)
		if wallClock(t.In(loc)).Equal(w) && (first.IsZero() || t.Before(first)) {
			first = t
		}
	}
	if !first.IsZero() {
		return first.In(loc)
	}
	// Skipped: read with the offset before the skip, w is past it; the
	// zone in effect there started when the skip ended.
	_, before := w.Add(-26 * time.Hour).In(loc).Zone()
	start, _ := w.Add(-time.Duration(before) * time.Second).In(loc).ZoneBounds()
	return start.In(loc)
}
