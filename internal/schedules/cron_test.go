// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package schedules

import (
	"testing"
	"time"
)

func utc(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func TestParseSpec(t *testing.T) {
	for _, ok := range []struct{ expr, zone string }{
		{"0 8 * * 1-5", "Europe/Berlin"}, {"*/15 * * * *", ""}, {"0 8 1,15 JAN-MAR MON", "UTC"}, {" 30 6 * * * ", "Asia/Jakarta"},
		{"0 0 * * 0", "America/New_York"},
	} {
		if _, err := ParseSpec(ok.expr, ok.zone); err != nil {
			t.Errorf("%q %q: %v", ok.expr, ok.zone, err)
		}
	}
	for _, bad := range []struct{ expr, zone string }{
		{"@daily", "UTC"}, {"@every 5m", "UTC"}, {"* * * *", "UTC"}, {"0 * * * * *", "UTC"}, {"61 * * * *", "UTC"},
		{"0 25 * * *", "UTC"}, {"0 8 * * *", "Mars/Base"}, {"0 8 * * *", "Local"}, {"", "UTC"}, {"TZ=UTC 0 8 * * *", "UTC"},
		{"0 8 * * *", "Europe/Berlin "}, {"0 8 32 * *", "UTC"},
	} {
		if _, err := ParseSpec(bad.expr, bad.zone); err == nil {
			t.Errorf("%q %q: accepted", bad.expr, bad.zone)
		}
	}
	if s, _ := ParseSpec("0 8 * * *", ""); s.Location() != time.UTC {
		t.Errorf("default zone %v", s.Location())
	}
}

// next fire times, from from: each wall clock time fires once, daylight
// saving or not.
func TestNextAcrossDaylightSaving(t *testing.T) {
	for _, c := range []struct {
		name, expr, zone, from string
		want                   []string
	}{
		{"every day at 08:00 UTC", "0 8 * * *", "UTC", "2027-03-13T12:00:00Z",
			[]string{"2027-03-14T08:00:00Z", "2027-03-15T08:00:00Z"}},
		// New York springs forward on 14 March 2027, 02:00 EST → 03:00 EDT.
		{"New York 08:00 stays 08:00", "0 8 * * *", "America/New_York", "2027-03-13T00:00:00Z",
			[]string{"2027-03-13T13:00:00Z", "2027-03-14T12:00:00Z", "2027-03-15T12:00:00Z"}},
		{"New York 02:30, skipped, fires as the skip ends", "30 2 * * *", "America/New_York", "2027-03-13T00:00:00Z",
			[]string{"2027-03-13T07:30:00Z", "2027-03-14T07:00:00Z", "2027-03-15T06:30:00Z"}},
		{"New York every 15 minutes in the skipped hour: once", "*/15 2 * * *", "America/New_York", "2027-03-14T06:50:00Z",
			[]string{"2027-03-14T07:00:00Z", "2027-03-15T06:00:00Z"}},
		// New York falls back on 7 November 2027, 02:00 EDT → 01:00 EST.
		{"New York 01:30, twice on the clock, fires once", "30 1 * * *", "America/New_York", "2027-11-06T12:00:00Z",
			[]string{"2027-11-07T05:30:00Z", "2027-11-08T06:30:00Z"}},
		{"New York every 15 minutes through the repeated hour", "*/15 * * * *", "America/New_York", "2027-11-07T05:40:00Z",
			[]string{"2027-11-07T05:45:00Z", "2027-11-07T07:00:00Z", "2027-11-07T07:15:00Z"}},
		// Berlin springs forward on 28 March 2027 (02:00 CET → 03:00 CEST)
		// and falls back on 31 October 2027 (03:00 CEST → 02:00 CET).
		{"Berlin 08:00 stays 08:00", "0 8 * * *", "Europe/Berlin", "2027-03-27T00:00:00Z",
			[]string{"2027-03-27T07:00:00Z", "2027-03-28T06:00:00Z"}},
		{"Berlin 02:30, skipped", "30 2 * * *", "Europe/Berlin", "2027-03-27T12:00:00Z",
			[]string{"2027-03-28T01:00:00Z", "2027-03-29T00:30:00Z"}},
		{"Berlin 02:30, twice on the clock", "30 2 * * *", "Europe/Berlin", "2027-10-30T12:00:00Z",
			[]string{"2027-10-31T00:30:00Z", "2027-11-01T01:30:00Z"}},
		{"Berlin weekdays at 07:00 across the change", "0 7 * * 1-5", "Europe/Berlin", "2027-10-29T12:00:00Z",
			[]string{"2027-11-01T06:00:00Z", "2027-11-02T06:00:00Z"}},
		{"Jakarta has no daylight saving", "0 0 1 * *", "Asia/Jakarta", "2027-01-15T00:00:00Z",
			[]string{"2027-01-31T17:00:00Z", "2027-02-28T17:00:00Z"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			s, err := ParseSpec(c.expr, c.zone)
			if err != nil {
				t.Fatal(err)
			}
			at := utc(c.from)
			for _, w := range c.want {
				at = s.Next(at)
				if !at.Equal(utc(w)) {
					t.Fatalf("next = %s, want %s", at.UTC().Format(time.RFC3339), w)
				}
			}
			if up := s.Upcoming(utc(c.want[0]), len(c.want)); len(up) != len(c.want) || !up[len(up)-1].Equal(utc(c.want[len(c.want)-1])) {
				t.Fatalf("upcoming %v", up)
			}
		})
	}
}

func TestNeverFires(t *testing.T) {
	s, err := ParseSpec("0 0 30 2 *", "UTC")
	if err != nil {
		t.Fatal(err)
	}
	if n := s.Next(utc("2027-01-01T00:00:00Z")); !n.IsZero() {
		t.Fatalf("30 February fires at %v", n)
	}
	if g := s.MinInterval(utc("2027-01-01T00:00:00Z"), 5*time.Minute); g != 0 {
		t.Fatalf("interval %v", g)
	}
}

func TestMinInterval(t *testing.T) {
	from := utc("2027-01-01T00:00:00Z")
	for expr, want := range map[string]time.Duration{
		"* * * * *":       time.Minute,
		"*/5 * * * *":     5 * time.Minute,
		"0,2 * * * *":     2 * time.Minute,
		"0 * * * *":       time.Hour,
		"0 8 * * *":       24 * time.Hour,
		"0 8,9 * * 1-5":   time.Hour,
		"0 8 * * 1":       7 * 24 * time.Hour,
		"0,30 9 * * *":    30 * time.Minute,
		"58,59 * * * MON": time.Minute,
	} {
		s, err := ParseSpec(expr, "Europe/Berlin")
		if err != nil {
			t.Fatal(err)
		}
		if got := s.MinInterval(from, time.Minute); got != want {
			t.Errorf("%s: %v, want %v", expr, got, want)
		}
	}
	// Once a year or less: at least the year.
	for _, expr := range []string{"0 0 1 1 *", "59 23 31 12 *"} {
		s, _ := ParseSpec(expr, "UTC")
		if got := s.MinInterval(from, time.Minute); got < 365*24*time.Hour {
			t.Errorf("%s: %v", expr, got)
		}
	}
	// It stops at the first gap under the floor.
	s, _ := ParseSpec("0,1 * * * *", "UTC")
	if got := s.MinInterval(from, 5*time.Minute); got != time.Minute {
		t.Errorf("under the floor: %v", got)
	}
}

// Whatever the input, parsing never panics, and a spec's next fire time is
// after the time asked about.
func FuzzParseSpec(f *testing.F) {
	for _, s := range []string{"0 8 * * *", "*/5 * * * 1-5", "30 2 * * *", "0 0 30 2 *", "@daily", "* * * *", "0-59/7 1,2 L * ?"} {
		f.Add(s, "America/New_York")
	}
	f.Fuzz(func(t *testing.T, expr, zone string) {
		s, err := ParseSpec(expr, zone)
		if err != nil {
			return
		}
		from := utc("2027-11-07T05:00:00Z")
		if n := s.Next(from); !n.IsZero() && !n.After(from) {
			t.Fatalf("%q in %q: next %v not after %v", expr, zone, n, from)
		}
	})
}
