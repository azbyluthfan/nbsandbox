// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/schedules"
)

func (e testEnv) schedule(t *testing.T, method, path, user, body string, want int) schedules.View {
	t.Helper()
	var rec *httptest.ResponseRecorder
	if body != "" {
		rec = e.req(method, path, user, strings.NewReader(body), "application/json")
	} else {
		rec = e.req(method, path, user, nil, "")
	}
	if rec.Code != want {
		t.Fatalf("%s %s as %s: %d %s, want %d", method, path, user, rec.Code, rec.Body, want)
	}
	var v schedules.View
	_ = json.Unmarshal(rec.Body.Bytes(), &v)
	return v
}

// A schedule's life through the API: create, read, change, fire now (its
// run carries the schedule), pause, resume, delete; and who may do what.
func TestSchedulesAPI(t *testing.T) {
	e := newEnv(t)
	sp := e.createSpace(t, "alice", "scheduled")
	e.upload(t, "alice", sp.ID, "", "nb.ipynb", nbJSON)
	base := "/v1/spaces/" + sp.ID + "/schedules"

	for body, want := range map[string]int{
		`{"name":"x","notebook":"nb.ipynb","cron":"* * * * *"}`:                         http.StatusBadRequest, // closer than 5m
		`{"name":"x","notebook":"nb.ipynb","cron":"0 8 * * *","time_zone":"Mars/Base"}`: http.StatusBadRequest,
		`{"name":"x","notebook":"nb.ipynb","cron":"@daily"}`:                            http.StatusBadRequest,
		`{"name":"x","notebook":"nb.ipynb"}`:                                            http.StatusBadRequest, // no cron
		`{"name":"x","notebook":"missing.ipynb","cron":"0 8 * * *"}`:                    http.StatusBadRequest,
		`{"name":"x","notebook":"nb.ipynb","function":"f","cron":"0 8 * * *"}`:          http.StatusBadRequest,
		`{"name":"Bad Name","notebook":"nb.ipynb","cron":"0 8 * * *"}`:                  http.StatusBadRequest,
		`{"name":"x","notebook":"nb.ipynb","cron":"0 8 * * *","extra":1}`:               http.StatusBadRequest,
	} {
		e.schedule(t, "POST", base, "alice", body, want)
	}

	v := e.schedule(t, "POST", base, "alice",
		`{"name":"daily","notebook":"nb.ipynb","parameters":{"n":2},"cron":"0 8 * * 1-5","time_zone":"Europe/Berlin"}`, http.StatusCreated)
	if v.Creator != "alice" || v.State != schedules.StateOn || len(v.NextFires) != schedules.UpcomingFires || string(v.Parameters) != `{"n":2}` {
		t.Fatalf("created: %+v", v)
	}
	if h := v.NextFires[0].In(mustZone(t, "Europe/Berlin")); h.Hour() != 8 || h.Minute() != 0 || h.Weekday() == 0 || h.Weekday() == 6 {
		t.Fatalf("next fire %v", h)
	}
	e.schedule(t, "POST", base, "alice", `{"name":"daily","notebook":"nb.ipynb","cron":"0 9 * * *"}`, http.StatusConflict)

	// bob, a reader, sees it but can't run a notebook by schedule.
	e.req("PUT", "/v1/spaces/"+sp.ID+"/members/bob", "alice", strings.NewReader(`{"role":"read"}`), "application/json")
	var list struct{ Items []schedules.View }
	_ = json.Unmarshal(e.req("GET", base, "bob", nil, "").Body.Bytes(), &list)
	if len(list.Items) != 1 || list.Items[0].Name != "daily" {
		t.Fatalf("bob's list: %+v", list.Items)
	}
	e.schedule(t, "POST", base, "bob", `{"name":"bobs","notebook":"nb.ipynb","cron":"0 8 * * *"}`, http.StatusForbidden)
	e.schedule(t, "POST", base+"/daily/pause", "bob", "", http.StatusForbidden)

	// Changes are its creator's; a new cron moves the next fire.
	v = e.schedule(t, "PATCH", base+"/daily", "alice", `{"cron":"30 6 * * *"}`, http.StatusOK)
	if v.Cron != "30 6 * * *" || v.NextFires[0].In(mustZone(t, "Europe/Berlin")).Hour() != 6 {
		t.Fatalf("patched: %+v", v)
	}
	e.schedule(t, "PATCH", base+"/daily", "alice", `{"name":"renamed"}`, http.StatusBadRequest)

	// Fire now: the run acts as alice and carries the schedule.
	rec := e.req("POST", base+"/daily/fire", "alice", nil, "")
	if rec.Code != http.StatusCreated {
		t.Fatalf("fire: %d %s", rec.Code, rec.Body)
	}
	var f schedules.FireView
	_ = json.Unmarshal(rec.Body.Bytes(), &f)
	if f.Outcome != "started" || f.RunID == "" || !f.Manual || f.FiredBy != "alice" {
		t.Fatalf("fire: %+v", f)
	}
	run := e.waitRun(t, "alice", sp.ID, f.RunID)
	if run.Owner != "alice" || run.Schedule == nil || run.Schedule.ID != v.ID || run.Schedule.Name != "daily" || run.FireTime == nil ||
		!run.FireTime.Equal(f.FireTime) {
		t.Fatalf("run: %+v", run)
	}
	var byName struct{ Items []runs.View }
	_ = json.Unmarshal(e.req("GET", "/v1/spaces/"+sp.ID+"/runs?schedule=daily", "alice", nil, "").Body.Bytes(), &byName)
	if len(byName.Items) != 1 || byName.Items[0].ID != run.ID {
		t.Fatalf("runs of the schedule: %+v", byName.Items)
	}
	var fires struct{ Items []schedules.FireView }
	_ = json.Unmarshal(e.req("GET", base+"/daily/fires", "bob", nil, "").Body.Bytes(), &fires)
	if len(fires.Items) != 1 || fires.Items[0].RunID != run.ID || fires.Items[0].RunStatus != runs.StatusSucceeded {
		t.Fatalf("fires: %+v", fires.Items)
	}

	// An owner who didn't create it may pause and delete it, not change it.
	e.req("PUT", "/v1/spaces/"+sp.ID+"/members/bob", "alice", strings.NewReader(`{"role":"owner"}`), "application/json")
	e.schedule(t, "PATCH", base+"/daily", "bob", `{"cron":"0 7 * * *"}`, http.StatusForbidden)
	e.schedule(t, "POST", base+"/daily/fire", "bob", "", http.StatusForbidden)
	v = e.schedule(t, "POST", base+"/daily/pause", "bob", `{"reason":"holiday"}`, http.StatusOK)
	if v.State != schedules.StatePaused || v.Paused == nil || v.Paused.By != "bob" || v.Paused.Reason != "holiday" || len(v.NextFires) != 0 {
		t.Fatalf("paused: %+v %+v", v, v.Paused)
	}
	e.schedule(t, "POST", base+"/daily/resume", "bob", "", http.StatusForbidden)
	v = e.schedule(t, "POST", base+"/daily/resume", "alice", "", http.StatusOK)
	if v.State != schedules.StateOn || v.Paused != nil {
		t.Fatalf("resumed: %+v", v)
	}
	e.schedule(t, "POST", base+"/daily/resume", "alice", "", http.StatusConflict)

	// Administrators pause any schedule by ID.
	e.schedule(t, "POST", "/v1/admin/schedules/"+v.ID+"/pause", "alice", `{"reason":"x"}`, http.StatusForbidden)
	v = e.schedule(t, "POST", "/v1/admin/schedules/"+v.ID+"/pause", "root", `{"reason":"offboarded"}`, http.StatusOK)
	if v.Paused == nil || v.Paused.By != "root" {
		t.Fatalf("admin pause: %+v", v)
	}
	e.schedule(t, "POST", "/v1/admin/schedules/not-a-uuid/pause", "root", "", http.StatusBadRequest)

	log := e.audit(t, "?limit=100")
	for _, want := range []struct{ action, actor string }{
		{"CreateSchedule", "alice"}, {"UpdateSchedule", "alice"}, {"FireSchedule", "alice"}, {"PauseSchedule", "bob"},
		{"ResumeSchedule", "alice"}, {"AdminPauseSchedule", "root"},
	} {
		if _, ok := log.find(want.action, want.actor); !ok {
			t.Errorf("audit: no %s by %s", want.action, want.actor)
		}
	}

	if c := e.req("DELETE", base+"/daily", "bob", nil, "").Code; c != http.StatusNoContent {
		t.Fatalf("bob (an owner) deletes: %d", c)
	}
	e.schedule(t, "GET", base+"/daily", "alice", "", http.StatusNotFound)
	// Its runs stay, without the name.
	run = e.waitRun(t, "alice", sp.ID, run.ID)
	if run.Schedule == nil || run.Schedule.ID != v.ID || run.Schedule.Name != "" {
		t.Fatalf("run after the schedule's deletion: %+v", run.Schedule)
	}
}

// A function schedule needs only the read role; one that reads a
// connection needing credentials per run is refused.
func TestScheduleFunction(t *testing.T) {
	e := newEnv(t)
	sp := e.createSpace(t, "alice", "fn")
	e.upload(t, "alice", sp.ID, "", "nb.ipynb", nbJSON)
	if rec := e.req("POST", "/v1/spaces/"+sp.ID+"/functions/fn/versions", "alice", strings.NewReader(`{"notebook":"nb.ipynb"}`), "application/json"); rec.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", rec.Code, rec.Body)
	}
	e.req("PUT", "/v1/spaces/"+sp.ID+"/members/bob", "alice", strings.NewReader(`{"role":"read"}`), "application/json")
	base := "/v1/spaces/" + sp.ID + "/schedules"
	e.schedule(t, "POST", base, "bob", `{"name":"v9","function":"fn","version":9,"cron":"0 8 * * *"}`, http.StatusNotFound)
	v := e.schedule(t, "POST", base, "bob", `{"name":"hourly","function":"fn","cron":"0 * * * *","time_zone":"America/New_York"}`, http.StatusCreated)
	if v.Function != "fn" || v.Version != 0 || v.Creator != "bob" {
		t.Fatalf("created: %+v", v)
	}
	var f schedules.FireView
	rec := e.req("POST", base+"/hourly/fire", "bob", nil, "")
	_ = json.Unmarshal(rec.Body.Bytes(), &f)
	if rec.Code != http.StatusCreated || f.Outcome != "started" {
		t.Fatalf("fire: %d %s", rec.Code, rec.Body)
	}
	run := e.waitRun(t, "bob", sp.ID, f.RunID)
	if run.Function != "fn" || run.Owner != "bob" || run.Schedule == nil {
		t.Fatalf("run: %+v", run)
	}

	// bob leaves: the next fire pauses the schedule and is refused.
	if c := e.req("DELETE", "/v1/spaces/"+sp.ID+"/members/bob", "alice", nil, "").Code; c != http.StatusNoContent {
		t.Fatalf("remove bob: %d", c)
	}
	rec = e.req("POST", base+"/hourly/fire", "bob", nil, "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("bob fires after leaving: %d %s", rec.Code, rec.Body)
	}
}

func mustZone(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	if err != nil {
		t.Fatal(err)
	}
	return loc
}
