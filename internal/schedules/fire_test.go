// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package schedules

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
	"github.com/azbyluthfan/nbsandbox/internal/store/storetest"
)

// fakeRunner starts runs as rows in the database, once per idempotency
// key, and fails as told.
type fakeRunner struct {
	db *store.DB
	mu sync.Mutex
	// check and submit, if set, are the errors CheckScheduled and
	// Submit/Invoke return.
	check, submit error
	keys          map[string]string // idempotency key → run
	calls         []string          // owner/key of each submission
	n             int
}

func (f *fakeRunner) CheckScheduled(_ context.Context, _, _ string, t runs.ScheduleTarget) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.check != nil {
		return "", f.check
	}
	if len(t.Parameters) == 0 {
		return "{}", nil
	}
	return string(t.Parameters), nil
}

func (f *fakeRunner) start(ctx context.Context, owner, spaceID, key string, fire *runs.Fire) (runs.View, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, owner+" "+key)
	if f.submit != nil {
		return runs.View{}, false, f.submit
	}
	if id, ok := f.keys[key]; ok {
		return runs.View{ID: id}, true, nil
	}
	f.n++
	id := fmt.Sprintf("00000000-0000-4000-9000-%012d", f.n)
	ft := fire.Time
	if _, _, err := f.db.SubmitRun(ctx, store.NewRun{ID: id, SpaceID: spaceID, Owner: owner, Notebook: "nb.ipynb", ParametersJSON: "{}",
		CreatedAt: time.Now(), ReadOnlySpace: true, ScheduleID: fire.ScheduleID, FireTime: &ft}, nil); err != nil {
		return runs.View{}, false, err
	}
	f.keys[key] = id
	return runs.View{ID: id}, false, nil
}

func (f *fakeRunner) Submit(ctx context.Context, owner, spaceID string, req runs.SubmitRequest) (runs.View, bool, error) {
	return f.start(ctx, owner, spaceID, req.IdempotencyKey, req.Fire)
}

func (f *fakeRunner) Invoke(ctx context.Context, owner, spaceID, _ string, req runs.InvokeRequest) (runs.View, bool, error) {
	return f.start(ctx, owner, spaceID, req.IdempotencyKey, req.Fire)
}

func (f *fakeRunner) set(check, submit error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.check, f.submit = check, submit
}

func (f *fakeRunner) submissions() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

// clock is a fake clock.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = t
}

type fireEnv struct {
	db     *store.DB
	svc    *Service
	runner *fakeRunner
	clock  *clock
}

func newFireEnv(t *testing.T) fireEnv {
	t.Helper()
	db := storetest.Open(t)
	c := &clock{t: utc("2027-03-01T07:58:00Z")}
	r := &fakeRunner{db: db, keys: map[string]string{}}
	svc := New(Config{Enabled: true, MinInterval: 5 * time.Minute, Poll: 15 * time.Second}, Deps{DB: db, Runs: r, Now: c.Now})
	return fireEnv{db: db, svc: svc, runner: r, clock: c}
}

// schedule adds a schedule to a new space, due at its next time after the
// clock.
func (e fireEnv) schedule(t *testing.T, cron, zone string, function bool) store.Schedule {
	t.Helper()
	ctx := context.Background()
	now := e.clock.Now()
	sp := spaces.NewID()
	if err := e.db.CreateSpace(ctx, store.Space{ID: sp, Owner: "alice", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	spec, err := ParseSpec(cron, zone)
	if err != nil {
		t.Fatal(err)
	}
	s := store.Schedule{ID: spaces.NewID(), SpaceID: sp, Name: "daily", Creator: "alice", Notebook: "nb.ipynb", ParametersJSON: `{"n":1}`,
		Cron: cron, TimeZone: zone, NextFireAt: spec.Next(now), CreatedAt: now, UpdatedAt: now}
	if function {
		s.Notebook, s.Function = "", "fn"
	}
	if err := e.db.CreateSchedule(ctx, s, store.ScheduleLimits{}); err != nil {
		t.Fatal(err)
	}
	return s
}

func (e fireEnv) tickAt(at string) {
	e.clock.Set(utc(at))
	e.svc.Tick(context.Background())
}

func (e fireEnv) fires(t *testing.T, s store.Schedule) []store.Fire {
	t.Helper()
	p, err := e.db.ListFires(context.Background(), s.ID, "", 200)
	if err != nil {
		t.Fatal(err)
	}
	return p.Items
}

func (e fireEnv) finishRuns(t *testing.T) {
	t.Helper()
	e.runner.mu.Lock()
	ids := make([]string, 0, len(e.runner.keys))
	for _, id := range e.runner.keys {
		ids = append(ids, id)
	}
	e.runner.mu.Unlock()
	for _, id := range ids {
		if _, err := e.db.FinishRun(context.Background(), id, store.Outcome{Status: "succeeded", FinishedAt: e.clock.Now()}); err != nil {
			t.Fatal(err)
		}
	}
}

func outcomes(fs []store.Fire) string {
	var b []string
	for _, f := range fs {
		b = append(b, f.FireTime.UTC().Format("15:04")+" "+f.Outcome)
	}
	return strings.Join(b, ", ")
}

// A fire on time starts one run as the creator, with the key
// schedule:<id>:<fire time>; nothing fires before its time, and the next
// fire time moves on.
func TestFireOnTime(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 8 * * *", "UTC", false)
	e.tickAt("2027-03-01T07:59:59Z")
	if len(e.runner.submissions()) != 0 {
		t.Fatal("fired early")
	}
	e.tickAt("2027-03-01T08:00:01Z")
	e.tickAt("2027-03-01T08:00:16Z") // the next poll: nothing more
	want := "alice schedule:" + s.ID + ":2027-03-01T08:00:00.000Z"
	if got := e.runner.submissions(); len(got) != 1 || got[0] != want {
		t.Fatalf("submissions %v, want [%s]", got, want)
	}
	fs := e.fires(t, s)
	if len(fs) != 1 || fs[0].Outcome != store.FireStarted || fs[0].RunID == "" || fs[0].Manual {
		t.Fatalf("fires: %+v", fs)
	}
	got, _ := e.db.ScheduleByID(context.Background(), s.ID)
	if !got.NextFireAt.Equal(utc("2027-03-02T08:00:00Z")) {
		t.Fatalf("next fire %v", got.NextFireAt)
	}
	run, _ := e.db.GetRun(context.Background(), s.SpaceID, fs[0].RunID)
	if run.ScheduleID != s.ID || run.FireTime == nil || !run.FireTime.Equal(fs[0].FireTime) {
		t.Fatalf("run: %+v", run)
	}
}

// The previous run still going: the fire is skipped, saying which.
func TestFireSkipsWhilePreviousRuns(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "*/5 * * * *", "UTC", true)
	e.tickAt("2027-03-01T08:00:01Z")
	e.tickAt("2027-03-01T08:05:01Z") // the 08:00 run is still queued
	fs := e.fires(t, s)
	if outcomes(fs) != "08:05 skipped, 08:00 started" || !strings.Contains(fs[0].Reason, "was still queued") {
		t.Fatalf("fires: %s; %q", outcomes(fs), fs[0].Reason)
	}
	e.finishRuns(t)
	e.tickAt("2027-03-01T08:10:01Z")
	if fs = e.fires(t, s); outcomes(fs) != "08:10 started, 08:05 skipped, 08:00 started" {
		t.Fatalf("fires: %s", outcomes(fs))
	}
}

// A notebook fire waits for the space's write slot, trying again every two
// polls, for a quarter of the interval; then starts, or is skipped.
func TestNotebookFireWaitsForTheSpace(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 * * * *", "UTC", false) // hourly: waits up to 15 minutes
	e.runner.set(nil, runs.ErrSessionWriting)
	e.tickAt("2027-03-01T08:00:01Z")
	fs := e.fires(t, s)
	if len(fs) != 1 || fs[0].Outcome != store.FirePending || !strings.HasPrefix(fs[0].Reason, "waiting: a read-write interactive session") ||
		!fs[0].WaitUntil.Equal(utc("2027-03-01T08:15:00Z")) {
		t.Fatalf("fires: %+v", fs)
	}
	e.tickAt("2027-03-01T08:00:20Z") // before its next attempt: not tried
	if n := len(e.runner.submissions()); n != 1 {
		t.Fatalf("%d attempts", n)
	}
	e.tickAt("2027-03-01T08:00:32Z")
	if n := len(e.runner.submissions()); n != 2 {
		t.Fatalf("%d attempts", n)
	}
	e.runner.set(nil, nil) // the session ended
	e.tickAt("2027-03-01T08:01:03Z")
	if fs = e.fires(t, s); fs[0].Outcome != store.FireStarted {
		t.Fatalf("fire: %+v", fs[0])
	}
	// The next hour, the space stays busy: skipped once the wait is over.
	e.finishRuns(t)
	e.runner.set(nil, runs.ErrSessionWriting)
	for at := utc("2027-03-01T09:00:01Z"); at.Before(utc("2027-03-01T09:16:00Z")); at = at.Add(15 * time.Second) {
		e.tickAt(at.Format(time.RFC3339))
	}
	fs = e.fires(t, s)
	if fs[0].Outcome != store.FireSkipped || !strings.Contains(fs[0].Reason, "the space stayed busy") {
		t.Fatalf("fire: %+v", fs[0])
	}
}

// A function call never waits: a busy function isn't a busy space.
func TestFunctionFireDoesNotWait(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 * * * *", "UTC", true)
	e.runner.set(nil, runs.ErrSpaceBusy)
	e.tickAt("2027-03-01T08:00:01Z")
	if fs := e.fires(t, s); fs[0].Outcome != store.FireSkipped {
		t.Fatalf("fire: %+v", fs[0])
	}
}

// After downtime: one run for the latest missed time if it is recent
// enough, the others recorded as skipped; never a backlog.
func TestMissedFires(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "*/5 * * * *", "UTC", true) // window: a quarter of 5 minutes, 75 s
	e.tickAt("2027-03-01T08:21:00Z")               // down since before 08:00; 08:20 is a minute ago
	fs := e.fires(t, s)
	if outcomes(fs) != "08:20 started, 08:15 skipped, 08:10 skipped, 08:05 skipped, 08:00 skipped" || fs[1].Reason != reasonDown {
		t.Fatalf("fires: %s", outcomes(fs))
	}
	if n := len(e.runner.submissions()); n != 1 {
		t.Fatalf("%d runs", n)
	}
	e.finishRuns(t)
	// Too late for the latest: nothing starts.
	e.tickAt("2027-03-01T08:47:00Z")
	if fs = e.fires(t, s); outcomes(fs)[:31] != "08:45 skipped, 08:40 skipped, 0" {
		t.Fatalf("fires: %s", outcomes(fs))
	}
	if n := len(e.runner.submissions()); n != 1 {
		t.Fatalf("%d runs", n)
	}
	got, _ := e.db.ScheduleByID(context.Background(), s.ID)
	if !got.NextFireAt.Equal(utc("2027-03-01T08:50:00Z")) {
		t.Fatalf("next %v", got.NextFireAt)
	}
}

// The grace after a fire time: a quarter of the interval, at most an hour,
// at least two polls.
func TestWindow(t *testing.T) {
	svc := New(Config{Poll: 15 * time.Second}, Deps{})
	base := utc("2027-03-01T08:00:00Z")
	for next, want := range map[time.Duration]time.Duration{
		time.Minute:        30 * time.Second, // two polls
		5 * time.Minute:    75 * time.Second,
		time.Hour:          15 * time.Minute,
		24 * time.Hour:     time.Hour,
		7 * 24 * time.Hour: time.Hour,
	} {
		if got := svc.window(base, base.Add(next)); got != want {
			t.Errorf("interval %v: window %v, want %v", next, got, want)
		}
	}
}

// A failed access check pauses the schedule with the reason and refuses
// the fire; a refused run (a run limit) leaves it on.
func TestFireAccessAndRefusals(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 * * * *", "UTC", false)
	e.runner.set(&runs.LimitError{Msg: "alice has 10 runs queued or running"}, nil)
	e.tickAt("2027-03-01T08:00:01Z")
	fs := e.fires(t, s)
	got, _ := e.db.ScheduleByID(context.Background(), s.ID)
	if fs[0].Outcome != store.FireRefused || !strings.Contains(fs[0].Reason, "10 runs") || got.Paused {
		t.Fatalf("limit: %+v %+v", fs[0], got)
	}
	for _, c := range []struct {
		err    error
		reason string
	}{
		{&runs.AccessError{Reason: "alice is no longer a member of the space"}, "alice is no longer a member of the space"},
		{&spaces.ForbiddenError{Need: spaces.RoleWrite, Msg: "needs write"}, "needs write"},
	} {
		if _, err := e.db.ResumeSchedule(context.Background(), s.ID, e.clock.Now(), e.clock.Now()); err != nil {
			t.Fatal(err)
		}
		e.runner.set(c.err, nil)
		e.clock.Set(e.clock.Now().Add(time.Hour))
		e.svc.Tick(context.Background())
		fs = e.fires(t, s)
		got, _ = e.db.ScheduleByID(context.Background(), s.ID)
		if fs[0].Outcome != store.FireRefused || fs[0].Reason != c.reason || !got.Paused || got.PausedBy != store.PausedBySystem ||
			got.PausedReason != c.reason {
			t.Fatalf("%v: fire %+v schedule %+v", c.err, fs[0], got)
		}
	}
	// Paused: nothing fires.
	e.runner.set(nil, nil)
	e.clock.Set(e.clock.Now().Add(3 * time.Hour))
	e.svc.Tick(context.Background())
	if n := len(e.runner.submissions()); n != 0 {
		t.Fatalf("%d submissions", n)
	}
}

// A schedule whose cron can no longer be read is paused, not fired.
func TestUnreadableCronPauses(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 8 * * *", "UTC", false)
	s.TimeZone = "Nowhere/Gone" // say, removed from a newer tz database
	if err := e.db.UpdateSchedule(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	e.tickAt("2027-03-01T08:00:01Z")
	got, _ := e.db.ScheduleByID(context.Background(), s.ID)
	if !got.Paused || !strings.Contains(got.PausedReason, "can no longer be read") {
		t.Fatalf("schedule: %+v", got)
	}
}

// A pending fire left by a node that died is submitted again once its
// hold ends, with the same key: one run.
func TestPendingFireTakenOver(t *testing.T) {
	e := newFireEnv(t)
	s := e.schedule(t, "0 * * * *", "UTC", false)
	now := utc("2027-03-01T08:00:01Z")
	e.clock.Set(now)
	// A node takes it and dies before submitting.
	pending, _, err := e.db.TakeDue(context.Background(), now, 10, func(sc store.Schedule) store.Due { return e.svc.plan(sc, now) })
	if err != nil || len(pending) != 1 {
		t.Fatalf("take: %v %v", pending, err)
	}
	e.tickAt("2027-03-01T08:00:30Z") // still held
	if n := len(e.runner.submissions()); n != 0 {
		t.Fatalf("%d submissions during the hold", n)
	}
	e.tickAt("2027-03-01T08:01:02Z")
	e.tickAt("2027-03-01T08:02:03Z")
	if got := e.runner.submissions(); len(got) != 1 {
		t.Fatalf("submissions %v", got)
	}
	if fs := e.fires(t, s); fs[0].Outcome != store.FireStarted || fs[0].Attempts != 2 {
		t.Fatalf("fire: %+v", fs[0])
	}
}

// A fire's key never changes with the node or the attempt.
func TestIdempotencyKey(t *testing.T) {
	ft := time.Date(2027, 3, 1, 9, 0, 0, 0, time.FixedZone("WIB", 7*3600))
	if k := IdempotencyKey("abc", ft); k != "schedule:abc:2027-03-01T02:00:00.000Z" {
		t.Fatal(k)
	}
}

func TestClassify(t *testing.T) {
	for err, want := range map[error]errKind{
		runs.ErrSpaceBusy:                            busy,
		runs.ErrSessionWriting:                       busy,
		runs.ErrDockerUnavailable:                    unavailable,
		&runs.AccessError{Reason: "x"}:               lostAccess,
		spaces.ErrNotFound:                           lostAccess,
		&runs.LimitError{Msg: "x"}:                   refused,
		&spaces.InvalidError{Msg: "x"}:               refused,
		runs.ErrPackagesBuilding:                     refused,
		errors.New("connection reset"):               unexpected,
		fmt.Errorf("wrapped: %w", runs.ErrSpaceBusy): busy,
		// The target's image (docs/use/images.md): being pulled waits; a
		// retired image, a missing scope or a requirements.txt is refused.
		&images.UnavailableError{Name: "docs"}:       unavailable,
		&images.RetiredError{Name: "docs"}:           refused,
		&images.ScopeError{Name: "docs", Scope: "x"}: refused,
		&images.RequirementsError{Name: "docs"}:      refused,
	} {
		if got := classify(err); got != want {
			t.Errorf("%v: %v, want %v", err, got, want)
		}
	}
}
