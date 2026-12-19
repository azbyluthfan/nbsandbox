// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Scheduled runs end to end (docs/use/schedules.md). Minute-level cron
// makes these slow: they run with make test-schedules, which allows a
// schedule every minute (schedules.min_interval 1m) and polls every 2 s.

// sleeper is a notebook that sleeps secs seconds (a parameter).
const sleeper = `{"nbformat": 4, "nbformat_minor": 5, "metadata": {"kernelspec": {"name": "python3", "display_name": "Python 3", "language": "python"}}, "cells": [
  {"cell_type": "code", "metadata": {"tags": ["parameters"]}, "execution_count": null, "outputs": [], "source": "secs = 0"},
  {"cell_type": "code", "metadata": {}, "execution_count": null, "outputs": [], "source": "import time\ntime.sleep(secs)\nprint('slept', secs)"}
]}`

func needSchedules(t *testing.T) {
	t.Helper()
	if os.Getenv("NBSANDBOX_TEST_SCHEDULES") == "" {
		t.Skip("minute-level schedules: make test-schedules")
	}
}

type scheduleJSON struct {
	ID        string      `json:"id"`
	Name      string      `json:"name"`
	State     string      `json:"state"`
	Creator   string      `json:"creator"`
	NextFires []time.Time `json:"next_fires"`
	Paused    *struct {
		By, Reason string
	} `json:"paused"`
}

type fireJSON struct {
	FireTime  time.Time `json:"fire_time"`
	Outcome   string    `json:"outcome"`
	Reason    string    `json:"reason"`
	RunID     string    `json:"run_id"`
	RunStatus string    `json:"run_status"`
}

type scheduledRun struct {
	ID       string     `json:"id"`
	Status   string     `json:"status"`
	Owner    string     `json:"owner"`
	FireTime *time.Time `json:"fire_time"`
	Schedule *struct {
		ID, Name string
	} `json:"schedule"`
	CreatedAt time.Time `json:"created_at"`
}

// createSchedule creates a schedule as user and pauses it when the test
// ends (before its space is deleted, so no fire races the cleanup).
func createSchedule(t *testing.T, user, sp string, body map[string]any) scheduleJSON {
	t.Helper()
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/schedules", user, body, nil)
	if r.Code != http.StatusCreated {
		t.Fatalf("create schedule: %d %s", r.Code, r.Body)
	}
	var s scheduleJSON
	r.json(t, &s)
	t.Cleanup(func() { call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/pause", user, nil, nil) })
	return s
}

func scheduleFires(t *testing.T, user, sp, name string) []fireJSON {
	t.Helper()
	var page struct{ Items []fireJSON }
	r := call(t, "GET", "/v1/spaces/"+sp+"/schedules/"+name+"/fires?limit=200", user, nil, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("fires: %d %s", r.Code, r.Body)
	}
	r.json(t, &page)
	return page.Items
}

// waitFires waits until the schedule has decided n fires (newest first).
func waitFires(t *testing.T, user, sp, name string, n int, timeout time.Duration) []fireJSON {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for {
		fs := scheduleFires(t, user, sp, name)
		decided := 0
		for _, f := range fs {
			if f.Outcome != "pending" {
				decided++
			}
		}
		if decided >= n {
			return fs
		}
		if time.Now().After(deadline) {
			t.Fatalf("%d of %d fires decided after %s: %+v", decided, n, timeout, fs)
		}
		time.Sleep(time.Second)
	}
}

// onTheMinute: a cron fire time is a whole minute.
func onTheMinute(ts time.Time) bool { return ts.Equal(ts.Truncate(time.Minute)) }

// A schedule every minute fires once per minute, as its creator: each run
// carries the schedule and its fire time, and the fires list them.
func TestSchedulesFireEveryMinute(t *testing.T) {
	needSchedules(t)
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	s := createSchedule(t, "alice", sp, map[string]any{"name": "every-minute", "notebook": "sleep.ipynb", "cron": "* * * * *",
		"parameters": map[string]any{"secs": 1}})
	if s.State != "on" || len(s.NextFires) != 5 || !onTheMinute(s.NextFires[0]) || s.NextFires[1].Sub(s.NextFires[0]) != time.Minute {
		t.Fatalf("schedule: %+v", s)
	}
	fires := waitFires(t, "alice", sp, s.Name, 2, 3*time.Minute)
	call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/pause", "alice", nil, nil)

	var runs struct{ Items []scheduledRun }
	call(t, "GET", "/v1/spaces/"+sp+"/runs?schedule="+s.Name, "alice", nil, nil).json(t, &runs)
	byID := map[string]scheduledRun{}
	for _, r := range runs.Items {
		byID[r.ID] = r
	}
	seen := map[time.Time]bool{}
	started := 0
	for _, f := range fires {
		if seen[f.FireTime] {
			t.Errorf("two fires at %s", f.FireTime)
		}
		seen[f.FireTime] = true
		if !onTheMinute(f.FireTime) {
			t.Errorf("fire time %s is not a whole minute", f.FireTime)
		}
		if f.Outcome != "started" {
			continue
		}
		started++
		r, ok := byID[f.RunID]
		if !ok || r.Owner != "alice" || r.Schedule == nil || r.Schedule.ID != s.ID || r.Schedule.Name != s.Name ||
			r.FireTime == nil || !r.FireTime.Equal(f.FireTime) {
			t.Errorf("fire %+v: run %+v", f, r)
		}
		if r.Status != "succeeded" && r.Status != "running" && r.Status != "queued" {
			t.Errorf("run of %s: %s", f.FireTime, r.Status)
		}
		// It starts within a few seconds of its time.
		if late := r.CreatedAt.Sub(f.FireTime); late < 0 || late > 10*time.Second {
			t.Errorf("run of %s created %s after it", f.FireTime, late)
		}
	}
	if started < 2 || len(runs.Items) != started {
		t.Fatalf("%d fires started, %d runs: %+v", started, len(runs.Items), fires)
	}
	finding(t, "schedule-every-minute", "a schedule fires every minute", "one run per fire time, carrying the schedule and the fire time",
		fmt.Sprintf("%d fires, %d runs", len(fires), started), true)
}

// A run still going when the next fire time comes: that fire is skipped,
// never a second run at once.
func TestSchedulesSkipWhileRunning(t *testing.T) {
	needSchedules(t)
	if runTimeout < 2*time.Minute {
		t.Skip("needs a run time limit over 100 s (make test-schedules sets 150s)")
	}
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	s := createSchedule(t, "alice", sp, map[string]any{"name": "slow", "notebook": "sleep.ipynb", "cron": "* * * * *",
		"parameters": map[string]any{"secs": 100}})
	fires := waitFires(t, "alice", sp, s.Name, 2, 3*time.Minute)
	call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/pause", "alice", nil, nil)
	last, first := fires[0], fires[len(fires)-1]
	ok := first.Outcome == "started" && last.Outcome == "skipped" && strings.Contains(last.Reason, "was still") &&
		last.FireTime.Sub(first.FireTime) == time.Minute
	finding(t, "schedule-skip-while-running", "a fire comes while the previous run is still going", "the fire is skipped, saying which run",
		fmt.Sprintf("%s %s, then %s %s (%s)", first.FireTime.Format("15:04"), first.Outcome, last.FireTime.Format("15:04"), last.Outcome, last.Reason), ok)
	if !ok {
		t.Fatalf("fires: %+v", fires)
	}
}

// A read-write session holds the space's write slot: a notebook fire waits
// (pending, "waiting: ..."), then starts once the session ends.
func TestSchedulesWaitForSession(t *testing.T) {
	needSchedules(t)
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	// Every two minutes: a fire may wait 30 s.
	s := createSchedule(t, "alice", sp, map[string]any{"name": "waits", "notebook": "sleep.ipynb", "cron": "*/2 * * * *"})
	// Open the session shortly before the fire time.
	until := time.Until(s.NextFires[0]) - 20*time.Second
	if until < 0 {
		until += 2 * time.Minute
		s.NextFires = s.NextFires[1:]
	}
	time.Sleep(until)
	sess := openSession(t, "alice", sp, "sleep.ipynb", "read-write")
	var waiting fireJSON
	deadline := s.NextFires[0].Add(20 * time.Second)
	for time.Now().Before(deadline) && waiting.Outcome == "" {
		for _, f := range scheduleFires(t, "alice", sp, s.Name) {
			if f.FireTime.Equal(s.NextFires[0]) && f.Outcome == "pending" && strings.HasPrefix(f.Reason, "waiting:") {
				waiting = f
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if waiting.Outcome == "" {
		t.Fatalf("no waiting fire at %s: %+v", s.NextFires[0], scheduleFires(t, "alice", sp, s.Name))
	}
	ended := time.Now()
	if r := call(t, "DELETE", "/v1/spaces/"+sp+"/sessions/"+sess.ID, "alice", nil, nil); r.Code != http.StatusOK && r.Code != http.StatusNoContent {
		t.Fatalf("end session: %d %s", r.Code, r.Body)
	}
	fires := waitFires(t, "alice", sp, s.Name, 1, time.Minute)
	f := fires[0]
	var run scheduledRun
	if f.RunID != "" {
		call(t, "GET", "/v1/spaces/"+sp+"/runs/"+f.RunID, "alice", nil, nil).json(t, &run)
	}
	ok := f.FireTime.Equal(s.NextFires[0]) && f.Outcome == "started" && run.CreatedAt.After(ended.Add(-time.Second))
	finding(t, "schedule-wait-for-session", "a notebook fire comes while a read-write session is open",
		"the fire waits, then starts when the session ends", fmt.Sprintf("%s: %s %s, run created %s after the session ended",
			f.FireTime.Format("15:04"), f.Outcome, f.Reason, run.CreatedAt.Sub(ended).Round(time.Second)), ok)
	if !ok {
		t.Fatalf("fire %+v run %+v", f, run)
	}
}

// Removing the creator from the space pauses their schedule at its next
// fire, saying why; the space's owner sees it paused.
func TestSchedulesPauseWhenCreatorRemoved(t *testing.T) {
	needSchedules(t)
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	if r := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/members/bob", "alice", map[string]string{"role": "write"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", r.Code, r.Body)
	}
	s := createSchedule(t, "bob", sp, map[string]any{"name": "bobs", "notebook": "sleep.ipynb", "cron": "* * * * *"})
	if r := call(t, "DELETE", "/v1/spaces/"+sp+"/members/bob", "alice", nil, nil); r.Code != http.StatusNoContent {
		t.Fatalf("remove bob: %d %s", r.Code, r.Body)
	}
	fires := waitFires(t, "alice", sp, s.Name, 1, 2*time.Minute)
	var got scheduleJSON
	call(t, "GET", "/v1/spaces/"+sp+"/schedules/"+s.Name, "alice", nil, nil).json(t, &got)
	f := fires[0]
	ok := f.Outcome == "refused" && f.Reason == "bob is no longer a member of the space" && got.State == "paused" && got.Paused != nil &&
		got.Paused.By == "nbsandbox" && got.Paused.Reason == f.Reason && len(got.NextFires) == 0
	finding(t, "schedule-creator-removed", "the creator of a schedule is removed from the space", "the next fire is refused and pauses it",
		fmt.Sprintf("fire %s (%s); schedule %s", f.Outcome, f.Reason, got.State), ok)
	if !ok {
		t.Fatalf("fire %+v schedule %+v", f, got)
	}
	// No run, and none later.
	var runs struct{ Items []scheduledRun }
	call(t, "GET", "/v1/spaces/"+sp+"/runs?schedule="+s.Name, "alice", nil, nil).json(t, &runs)
	if len(runs.Items) != 0 {
		t.Fatalf("runs: %+v", runs.Items)
	}
}

// A schedule whose creator has write only through a group (users.yaml):
// it fires while their groups are fresh, and pauses once they haven't sent a
// request for longer than auth.groups_max_age (make test-schedules sets 30s),
// saying why (docs/auth/groups.md#without-a-request).
func TestSchedulesPauseWhenGroupsLapse(t *testing.T) {
	needSchedules(t)
	maxAge, err := time.ParseDuration(os.Getenv("NBSANDBOX_AUTH_GROUPS_MAX_AGE"))
	if err != nil || maxAge > 40*time.Second {
		t.Skip("needs auth.groups_max_age of at most 40s (make test-schedules sets NBSANDBOX_AUTH_GROUPS_MAX_AGE=30s)")
	}
	withGroups(t, map[string][]string{"bob": {"analysts"}})
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	if r := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/members/group:basic:analysts", "alice", map[string]string{"role": "write"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant the group: %d %s", r.Code, r.Body)
	}
	s := createSchedule(t, "bob", sp, map[string]any{"name": "through-group", "notebook": "sleep.ipynb", "cron": "* * * * *"})
	// bob keeps sending requests (his groups stay fresh) until a fire.
	deadline := time.Now().Add(2 * time.Minute)
	var first []fireJSON
	for len(first) == 0 || first[0].Outcome == "pending" {
		if time.Now().After(deadline) {
			t.Fatalf("no fire decided within 2 minutes: %+v", first)
		}
		time.Sleep(3 * time.Second)
		first = scheduleFires(t, "bob", sp, s.Name)
	}
	if first[0].Outcome != "started" {
		t.Fatalf("the fire while bob's groups were fresh: %+v", first[0])
	}
	// Then bob sends nothing: the next fire, a minute later, finds his groups
	// older than the maximum age.
	fires := waitFires(t, "alice", sp, s.Name, 2, 2*time.Minute)
	var got scheduleJSON
	call(t, "GET", "/v1/spaces/"+sp+"/schedules/"+s.Name, "alice", nil, nil).json(t, &got)
	f := fires[0] // newest first
	ok := f.Outcome == "refused" && strings.Contains(f.Reason, "bob is no longer a member of the space") &&
		strings.Contains(f.Reason, "auth.groups_max_age") && got.State == "paused" && got.Paused != nil && got.Paused.By == "nbsandbox"
	finding(t, "schedule-groups-lapsed", "the creator of a schedule, a member through a group, sends no request for longer than auth.groups_max_age",
		"the next fire is refused and pauses it, saying their groups are too old", fmt.Sprintf("fire %s (%s); schedule %s", f.Outcome, f.Reason, got.State), ok)
	if !ok {
		t.Fatalf("fires %+v schedule %+v", fires, got)
	}
	// bob's next request counts again: he resumes it.
	if r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/resume", "bob", map[string]string{}, nil); r.Code != http.StatusOK {
		t.Fatalf("bob resumes: %d %s", r.Code, r.Body)
	}
}

// nbsandboxd down across fire times: when it is back, the missed times are
// recorded as skipped and at most one run starts for them, never a backlog.
func TestSchedulesRestartAcrossFire(t *testing.T) {
	needSchedules(t)
	needCompose(t)
	if clustered {
		t.Skip("restarts the single nbsandboxd")
	}
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	s := createSchedule(t, "alice", sp, map[string]any{"name": "restart", "notebook": "sleep.ipynb", "cron": "* * * * *"})
	first := waitFires(t, "alice", sp, s.Name, 1, 2*time.Minute)[0]
	// Down for the next two fire times.
	compose(t, "stop", "nbsandboxd")
	time.Sleep(time.Until(first.FireTime.Add(2*time.Minute + 3*time.Second)))
	compose(t, "start", "nbsandboxd")
	if err := waitReady(90 * time.Second); err != nil {
		t.Fatal(err)
	}
	back := time.Now()
	missed := []time.Time{first.FireTime.Add(time.Minute), first.FireTime.Add(2 * time.Minute)}
	// Once it fired again on time after the restart.
	next := back.UTC().Truncate(time.Minute).Add(time.Minute) // UTC: a map key, as the fires' times are
	var fires []fireJSON
	for deadline := next.Add(30 * time.Second); time.Now().Before(deadline); time.Sleep(time.Second) {
		fires = scheduleFires(t, "alice", sp, s.Name)
		if len(fires) > 0 && !fires[0].FireTime.Before(next) && fires[0].Outcome != "pending" {
			break
		}
	}
	call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/pause", "alice", nil, nil)
	byTime := map[time.Time][]fireJSON{}
	for _, f := range fires {
		byTime[f.FireTime] = append(byTime[f.FireTime], f)
	}
	ranMissed := 0
	ok := true
	var desc []string
	for at := first.FireTime; !at.After(next); at = at.Add(time.Minute) {
		fs := byTime[at]
		if len(fs) != 1 {
			ok = false
			desc = append(desc, fmt.Sprintf("%s: %d fires", at.Format("15:04"), len(fs)))
			continue
		}
		desc = append(desc, at.Format("15:04")+" "+fs[0].Outcome)
		for _, m := range missed {
			if at.Equal(m) && fs[0].Outcome == "started" {
				ranMissed++
			}
		}
	}
	ok = ok && ranMissed <= 1 && byTime[missed[0]][0].Outcome == "skipped" && strings.Contains(byTime[missed[0]][0].Reason, "down") &&
		byTime[next] != nil && byTime[next][0].Outcome == "started"
	finding(t, "schedule-restart-missed", "nbsandboxd is down across two fire times", "the missed times recorded; at most one run for them",
		strings.Join(desc, ", "), ok)
	if !ok {
		t.Fatalf("fires: %+v", fires)
	}
}

// Several schedules due at the same minute, on every API node (make
// test-cluster-schedules has two): each fire time has exactly one fire, and
// each started fire exactly one run.
func TestSchedulesManyOnceEach(t *testing.T) {
	needSchedules(t)
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sleep.ipynb": sleeper})
	if r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/functions/sleep/versions", "alice", map[string]any{"notebook": "sleep.ipynb"}, nil); r.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", r.Code, r.Body)
	}
	const n = 4
	for i := range n {
		createSchedule(t, "alice", sp, map[string]any{"name": fmt.Sprintf("call-%d", i), "function": "sleep", "cron": "* * * * *"})
	}
	var runs struct{ Items []scheduledRun }
	total, problems := 0, []string{}
	for i := range n {
		name := fmt.Sprintf("call-%d", i)
		fires := waitFires(t, "alice", sp, name, 3, 4*time.Minute)
		call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+name+"/pause", "alice", nil, nil)
		seen := map[time.Time]int{}
		started := map[string]bool{}
		for _, f := range fires {
			seen[f.FireTime]++
			if f.Outcome == "started" {
				started[f.RunID] = true
			}
		}
		for at, c := range seen {
			if c != 1 {
				problems = append(problems, fmt.Sprintf("%s: %d fires at %s", name, c, at.Format("15:04")))
			}
		}
		call(t, "GET", "/v1/spaces/"+sp+"/runs?schedule="+name, "alice", nil, nil).json(t, &runs)
		perTime := map[time.Time]int{}
		for _, r := range runs.Items {
			if r.FireTime != nil {
				perTime[*r.FireTime]++
			}
			if !started[r.ID] {
				problems = append(problems, fmt.Sprintf("%s: run %s has no started fire", name, r.ID))
			}
		}
		for at, c := range perTime {
			if c != 1 {
				problems = append(problems, fmt.Sprintf("%s: %d runs for %s", name, c, at.Format("15:04")))
			}
		}
		total += len(fires)
	}
	finding(t, "schedule-once-each", fmt.Sprintf("%d schedules fire every minute on every API node", n),
		"each fire time has one fire and at most one run", fmt.Sprintf("%d fires; problems: %v", total, problems), len(problems) == 0)
	if len(problems) > 0 {
		t.Fatal(problems)
	}
}
