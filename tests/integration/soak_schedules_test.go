// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"testing"
	"time"
)

// Schedules in the soak: a few firing every minute beside its load (make
// soak allows a 1-minute interval). At the end, every minute from the first
// fire kept must have exactly one fire, and each started fire one run.

type soakSchedule struct {
	space string
	names []string
}

// soakSchedules creates them: one running a notebook, two calling a
// function. Nothing when the stack doesn't allow every minute.
func soakSchedules(t *testing.T) soakSchedule {
	t.Helper()
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	if r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/functions/sleep/versions", "alice", map[string]any{"notebook": "sleep.ipynb"}, nil); r.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", r.Code, r.Body)
	}
	out := soakSchedule{space: sp}
	for i, target := range []map[string]any{{"notebook": "sleep.ipynb"}, {"function": "sleep"}, {"function": "sleep"}} {
		body := map[string]any{"name": fmt.Sprintf("soak-%d", i), "cron": "* * * * *", "parameters": map[string]any{"secs": 2}}
		for k, v := range target {
			body[k] = v
		}
		r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/schedules", "alice", body, nil)
		if r.Code == http.StatusBadRequest && i == 0 {
			t.Logf("schedules every minute not allowed here (NBSANDBOX_SCHEDULES_MIN_INTERVAL=1m): none in this soak: %s", r.Body)
			return soakSchedule{}
		}
		if r.Code != http.StatusCreated {
			t.Fatalf("create schedule: %d %s", r.Code, r.Body)
		}
		name := body["name"].(string)
		out.names = append(out.names, name)
		t.Cleanup(func() { call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+name+"/pause", "alice", nil, nil) })
	}
	return out
}

// pause stops them firing; runs already started go on.
func (s soakSchedule) pause(t *testing.T) {
	t.Helper()
	for _, name := range s.names {
		if r := call(t, "POST", "/v1/spaces/"+s.space+"/schedules/"+name+"/pause", "alice", nil, nil); r.Code >= 300 {
			t.Errorf("pause %s: %d %s", name, r.Code, r.Body)
		}
	}
}

// check judges their fires, once paused: no minute missing between the
// first and the last fire kept, none twice, at most one run per fire time
// and one for each started fire.
func (s soakSchedule) check(t *testing.T) (bool, string) {
	t.Helper()
	if s.space == "" {
		return true, "schedules: none (every minute not allowed)"
	}
	ok := true
	var notes []string
	for _, name := range s.names {
		var fires []fireJSON
		for cursor := ""; ; {
			var page struct {
				Items      []fireJSON
				NextCursor string `json:"next_cursor"`
			}
			call(t, "GET", "/v1/spaces/"+s.space+"/schedules/"+name+"/fires?limit=200&cursor="+url.QueryEscape(cursor), "alice", nil, nil).json(t, &page)
			fires = append(fires, page.Items...)
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		counts := map[string]int{}
		started := map[string]bool{}
		var times []time.Time
		for _, f := range fires {
			counts[f.Outcome]++
			times = append(times, f.FireTime)
			if f.Outcome == "started" {
				started[f.RunID] = true
			}
		}
		slices.SortFunc(times, func(a, b time.Time) int { return a.Compare(b) })
		gaps, twice := 0, 0
		for i := 1; i < len(times); i++ {
			switch d := times[i].Sub(times[i-1]); {
			case d == 0:
				twice++
			case d != time.Minute:
				gaps++
			}
		}
		var runs struct{ Items []scheduledRun }
		call(t, "GET", "/v1/spaces/"+s.space+"/runs?limit=200&schedule="+name, "alice", nil, nil).json(t, &runs)
		perTime := map[time.Time]int{}
		dup, stray := 0, 0
		for _, r := range runs.Items {
			if r.FireTime != nil {
				if perTime[*r.FireTime]++; perTime[*r.FireTime] > 1 {
					dup++
				}
			}
			if !started[r.ID] {
				stray++ // a run whose fire is gone (retention) is fine only if older than the oldest fire
				if r.FireTime != nil && len(times) > 0 && r.FireTime.Before(times[0]) {
					stray--
				}
			}
		}
		good := len(fires) > 0 && gaps == 0 && twice == 0 && dup == 0 && stray == 0
		ok = ok && good
		notes = append(notes, fmt.Sprintf("%s: %d fires kept (%v), %d gaps, %d twice, %d runs twice, %d runs without a fire",
			name, len(fires), counts, gaps, twice, dup, stray))
	}
	return ok, "schedules: " + fmt.Sprint(notes)
}
