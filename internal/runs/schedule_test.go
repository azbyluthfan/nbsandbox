// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// The checks a schedule's fire makes, from nbsandbox's own records: each
// failure that pauses a schedule says why.
func TestCheckScheduled(t *testing.T) {
	ctx := context.Background()
	data := &fakeData{}
	e := newEnvWith(t, func(d *Deps, _ *store.DB, _ string) { d.Data = data })
	sid := e.space(t, "alice")
	if _, err := e.m.Publish(ctx, "alice", sid, "fn", PublishRequest{Notebook: "nb.ipynb"}); err != nil {
		t.Fatal(err)
	}
	nbT := ScheduleTarget{Notebook: "nb.ipynb", Parameters: json.RawMessage(`{"n": 1}`)}
	fnT := ScheduleTarget{Function: "fn", Environment: "prod"}

	if p, err := e.m.CheckScheduled(ctx, "alice", sid, nbT); err != nil || p != `{"n":1}` {
		t.Fatalf("notebook: %q %v", p, err)
	}
	if _, err := e.m.CheckScheduled(ctx, "alice", sid, fnT); err != nil {
		t.Fatalf("function: %v", err)
	}
	reason := func(owner string, target ScheduleTarget) string {
		t.Helper()
		_, err := e.m.CheckScheduled(ctx, owner, sid, target)
		var ae *AccessError
		if !errors.As(err, &ae) {
			t.Fatalf("%s %+v: %v, want an access error", owner, target, err)
		}
		return ae.Reason
	}

	// Roles: read calls functions, not notebooks.
	if _, err := e.sp.PutMember(ctx, "alice", sid, "bob", spaces.RoleRead); err != nil {
		t.Fatal(err)
	}
	if _, err := e.m.CheckScheduled(ctx, "bob", sid, fnT); err != nil {
		t.Fatalf("bob calls the function: %v", err)
	}
	if r := reason("bob", nbT); r != "bob no longer has the write role in the space, which they need to run notebooks" {
		t.Errorf("read role: %q", r)
	}
	if err := e.sp.RemoveMember(ctx, "alice", sid, "bob"); err != nil {
		t.Fatal(err)
	}
	if r := reason("bob", fnT); r != "bob is no longer a member of the space" {
		t.Errorf("removed: %q", r)
	}

	// The target is gone.
	if r := reason("alice", ScheduleTarget{Notebook: "gone.ipynb"}); r != "the notebook gone.ipynb no longer exists" {
		t.Errorf("notebook gone: %q", r)
	}
	if r := reason("alice", ScheduleTarget{Function: "other"}); r != "the function other no longer exists" {
		t.Errorf("function gone: %q", r)
	}
	if r := reason("alice", ScheduleTarget{Function: "fn", Version: 7}); r != "version 7 of the function fn no longer exists" {
		t.Errorf("version gone: %q", r)
	}
	// The environment, and a connection needing a credential per run.
	if r := reason("alice", ScheduleTarget{Notebook: "nb.ipynb", Environment: "staging"}); r != "no such environment" {
		t.Errorf("environment: %q", r)
	}
	data.perRun = true
	if r := reason("alice", fnT); !strings.Contains(r, "credential: per_run") || !strings.Contains(r, "crm") {
		t.Errorf("per run: %q", r)
	}
	data.perRun = false

	// Not access: the caller's own mistakes, answered as such.
	var ie *spaces.InvalidError
	if _, err := e.m.CheckScheduled(ctx, "alice", sid, ScheduleTarget{Notebook: "nb.ipynb", Parameters: json.RawMessage(`[1]`)}); !errors.As(err, &ie) {
		t.Errorf("parameters: %v", err)
	}
	if _, err := e.m.CheckScheduled(ctx, "alice", sid, ScheduleTarget{Notebook: "nb.ipynb", Function: "fn"}); !errors.As(err, &ie) {
		t.Errorf("both targets: %v", err)
	}

	// The space is gone.
	if err := e.sp.Delete(ctx, "alice", sid); err != nil {
		t.Fatal(err)
	}
	if r := reason("alice", fnT); r != "the space no longer exists" {
		t.Errorf("space gone: %q", r)
	}
}

// A run a schedule starts carries the schedule and the fire time, and
// lists by schedule.
func TestScheduledRunCarriesItsFire(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	sid := e.space(t, "alice")
	ft := e.m.d.Now()
	v, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "nb.ipynb", Fire: &Fire{ScheduleID: "00000000-0000-4000-8000-000000000001", Time: ft}})
	if err != nil {
		t.Fatal(err)
	}
	if v.Schedule == nil || v.Schedule.ID != "00000000-0000-4000-8000-000000000001" || v.FireTime == nil || !v.FireTime.Equal(ft.UTC()) {
		t.Fatalf("view: %+v", v)
	}
	e.wait(t, "alice", sid, v.ID, true)
	e.submit(t, "alice", sid, "")
	list, _, err := e.m.List(ctx, "alice", sid, ListFilter{ScheduleID: "00000000-0000-4000-8000-000000000001"}, "", 10)
	if err != nil || len(list) != 1 || list[0].ID != v.ID {
		t.Fatalf("list: %+v %v", list, err)
	}
}
