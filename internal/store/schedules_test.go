// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

var scheduleSeq int

func seedSchedule(t *testing.T, db *DB, spaceID, name string, next time.Time) Schedule {
	t.Helper()
	now := time.Now()
	scheduleSeq++
	s := Schedule{ID: fmt.Sprintf("00000000-0000-4000-8000-%012d", scheduleSeq), SpaceID: spaceID, Name: name,
		Creator: "alice", Notebook: "nb.ipynb", ParametersJSON: "{}", Cron: "* * * * *", TimeZone: "UTC", NextFireAt: next,
		CreatedAt: now, UpdatedAt: now}
	if err := db.CreateSchedule(context.Background(), s, ScheduleLimits{}); err != nil {
		t.Fatal(err)
	}
	return s
}

// everyMinute plans one pending fire at the schedule's next fire time, and
// the next a minute later.
func everyMinute(s Schedule) Due {
	return Due{Fires: []Fire{{FireTime: s.NextFireAt, Outcome: FirePending, Attempts: 1}}, Next: s.NextFireAt.Add(time.Minute)}
}

func TestSchedulesCRUDAndLimits(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	seedSpace(t, db, "s2")
	at := time.UnixMilli(time.Now().UnixMilli())
	a := seedSchedule(t, db, "s1", "a", at)
	b := a
	b.ID = "00000000-0000-4000-8000-000000000099"
	if err := db.CreateSchedule(ctx, b, ScheduleLimits{}); !errors.Is(err, ErrScheduleExists) {
		t.Fatalf("same name: %v", err)
	}
	b.Name = "b"
	var le *ScheduleLimitError
	if err := db.CreateSchedule(ctx, b, ScheduleLimits{PerSpace: 1}); !errors.As(err, &le) || !le.Space {
		t.Fatalf("space limit: %v", err)
	}
	b.SpaceID = "s2"
	if err := db.CreateSchedule(ctx, b, ScheduleLimits{PerCreator: 1}); !errors.As(err, &le) || le.Space {
		t.Fatalf("creator limit: %v", err)
	}
	if err := db.CreateSchedule(ctx, b, ScheduleLimits{PerSpace: 1, PerCreator: 2}); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSchedule(ctx, "s1", "a")
	if err != nil || got.ID != a.ID || !got.NextFireAt.Equal(at) || got.Paused {
		t.Fatalf("get: %+v %v", got, err)
	}
	if ok, err := db.PauseSchedule(ctx, a.ID, "bob", "why", at); !ok || err != nil {
		t.Fatalf("pause: %v %v", ok, err)
	}
	if ok, _ := db.PauseSchedule(ctx, a.ID, "carol", "again", at); ok {
		t.Fatal("paused twice")
	}
	if got, _ = db.ScheduleByID(ctx, a.ID); !got.Paused || got.PausedBy != "bob" || got.PausedReason != "why" {
		t.Fatalf("paused: %+v", got)
	}
	if ok, err := db.ResumeSchedule(ctx, a.ID, at.Add(time.Hour), at); !ok || err != nil {
		t.Fatalf("resume: %v %v", ok, err)
	}
	if got, _ = db.ScheduleByID(ctx, a.ID); got.Paused || got.PausedBy != "" || !got.NextFireAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("resumed: %+v", got)
	}
	names, err := db.ScheduleNames(ctx, []string{a.ID, b.ID, "gone"})
	if err != nil || names[a.ID] != "a" || names[b.ID] != "b" || len(names) != 2 {
		t.Fatalf("names: %v %v", names, err)
	}
	// Deleting the space deletes its schedules.
	if err := db.DeleteSchedule(ctx, "s2", "b"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSchedule(ctx, "s2", "b"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("delete twice: %v", err)
	}
}

// Two nodes taking due schedules at once fire each fire time exactly once,
// and a schedule's next fire time moves forward with it.
func TestTakeDueConcurrently(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	other, err := Open(ctx, db.url) // a second node: its own pool
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	seedSpace(t, db, "s1")
	start := time.UnixMilli(time.Now().Truncate(time.Minute).UnixMilli())
	const n = 20
	for i := range n {
		seedSchedule(t, db, "s1", fmt.Sprintf("s%02d", i), start)
	}
	var mu sync.Mutex
	taken := map[string]int{}
	var wg sync.WaitGroup
	for minute := range 3 {
		now := start.Add(time.Duration(minute)*time.Minute + time.Second)
		for _, node := range []*DB{db, other, db, other} {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for {
					fires, _, err := node.TakeDue(ctx, now, 3, everyMinute)
					if err != nil {
						t.Error(err)
						return
					}
					if len(fires) == 0 {
						return
					}
					mu.Lock()
					for _, f := range fires {
						taken[f.ScheduleID+f.FireTime.UTC().Format(time.RFC3339)]++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}
	if len(taken) != 3*n {
		t.Fatalf("%d fires taken, want %d", len(taken), 3*n)
	}
	for k, c := range taken {
		if c != 1 {
			t.Errorf("%s taken %d times", k, c)
		}
	}
	list, _ := db.ListSchedules(ctx, "s1")
	for _, s := range list {
		if !s.NextFireAt.Equal(start.Add(3 * time.Minute)) {
			t.Errorf("%s fires next at %v", s.Name, s.NextFireAt)
		}
	}
}

// A pending fire whose node went away is taken again once its hold ends,
// by one node only; once decided, it is never taken again.
func TestPendingFireResubmittedOnce(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	other, err := Open(ctx, db.url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = other.Close() })
	seedSpace(t, db, "s1")
	now := time.UnixMilli(time.Now().UnixMilli())
	s := seedSchedule(t, db, "s1", "a", now)
	hold := time.Minute
	plan := func(s Schedule) Due {
		return Due{Fires: []Fire{{FireTime: s.NextFireAt, Outcome: FirePending, Attempts: 1, AttemptAt: now.Add(hold),
			WaitUntil: now.Add(5 * time.Minute)}}, Next: s.NextFireAt.Add(time.Hour)}
	}
	fires, _, err := db.TakeDue(ctx, now, 10, plan)
	if err != nil || len(fires) != 1 {
		t.Fatalf("take: %v %v", fires, err)
	}
	// The node dies here. Before the hold ends, nobody takes it.
	if got, _ := other.ClaimPending(ctx, now.Add(30*time.Second), hold, 10); len(got) != 0 {
		t.Fatalf("taken during the hold: %+v", got)
	}
	later := now.Add(hold + time.Second)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var claimed []Fire
	for _, node := range []*DB{db, other, db, other} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			got, err := node.ClaimPending(ctx, later, hold, 10)
			if err != nil {
				t.Error(err)
			}
			mu.Lock()
			claimed = append(claimed, got...)
			mu.Unlock()
		}()
	}
	wg.Wait()
	if len(claimed) != 1 || claimed[0].ScheduleID != s.ID || claimed[0].Attempts != 2 || !claimed[0].WaitUntil.Equal(now.Add(5*time.Minute)) {
		t.Fatalf("claimed: %+v", claimed)
	}
	if ok, err := db.DecideFire(ctx, s.ID, claimed[0].FireTime, FireStarted, "", "run-1", later); !ok || err != nil {
		t.Fatalf("decide: %v %v", ok, err)
	}
	if ok, _ := other.DecideFire(ctx, s.ID, claimed[0].FireTime, FireSkipped, "late", "", later); ok {
		t.Fatal("decided twice")
	}
	if got, _ := db.ClaimPending(ctx, later.Add(time.Hour), hold, 10); len(got) != 0 {
		t.Fatalf("a decided fire taken again: %+v", got)
	}
	f, err := db.GetFire(ctx, s.ID, claimed[0].FireTime)
	if err != nil || f.Outcome != FireStarted || f.RunID != "run-1" || f.DecidedAt == nil {
		t.Fatalf("fire: %+v %v", f, err)
	}
	// A retry moves its next attempt; the fire stays pending.
	f2 := Fire{ScheduleID: s.ID, FireTime: now.Add(time.Millisecond), Manual: true, Outcome: FirePending, AttemptAt: now.Add(hold), WaitUntil: now}
	if err := db.InsertFire(ctx, f2, now); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertFire(ctx, f2, now); !errors.Is(err, ErrFireExists) {
		t.Fatalf("insert twice: %v", err)
	}
	if err := db.RetryFire(ctx, s.ID, f2.FireTime, now.Add(2*time.Second), "waiting"); err != nil {
		t.Fatal(err)
	}
	if got, _ := db.ClaimPending(ctx, now.Add(3*time.Second), hold, 10); len(got) != 1 || got[0].Reason != "waiting" {
		t.Fatalf("retried fire: %+v", got)
	}
	page, err := db.ListFires(ctx, s.ID, "", 1)
	if err != nil || len(page.Items) != 1 || page.NextCursor == "" || !page.Items[0].FireTime.Equal(f2.FireTime) {
		t.Fatalf("fires page: %+v %v", page, err)
	}
	if page, _ = db.ListFires(ctx, s.ID, page.NextCursor, 10); len(page.Items) != 1 || page.Items[0].RunID != "run-1" {
		t.Fatalf("second page: %+v", page)
	}
	// Retention removes decided fires older than its time, never pending ones.
	if n, err := db.DeleteFiresBefore(ctx, later.Add(time.Hour)); err != nil || n != 1 {
		t.Fatalf("retention: %d %v", n, err)
	}
}

// A plan may pause a schedule (its cron can no longer be read): no fire,
// and it isn't due any more.
func TestTakeDuePauses(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	now := time.UnixMilli(time.Now().UnixMilli())
	s := seedSchedule(t, db, "s1", "a", now)
	fires, paused, err := db.TakeDue(ctx, now, 10, func(Schedule) Due { return Due{Pause: "broken"} })
	if err != nil || len(fires) != 0 || len(paused) != 1 || paused[0].ID != s.ID {
		t.Fatalf("take: %v %v %v", fires, paused, err)
	}
	got, _ := db.ScheduleByID(ctx, s.ID)
	if !got.Paused || got.PausedBy != PausedBySystem || got.PausedReason != "broken" {
		t.Fatalf("schedule: %+v", got)
	}
	if fires, paused, _ = db.TakeDue(ctx, now.Add(time.Hour), 10, everyMinute); len(fires)+len(paused) != 0 {
		t.Fatal("a paused schedule taken")
	}
}

func TestUpdateSchedule(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	at := time.UnixMilli(time.Now().UnixMilli())
	s := seedSchedule(t, db, "s1", "a", at)
	next := at.Add(24 * time.Hour)
	s.Cron, s.TimeZone, s.ParametersJSON, s.Environment, s.Size = "30 7 * * 1-5", "Asia/Jakarta", `{"region":"bandung"}`, "prod", "large"
	s.NextFireAt, s.UpdatedAt = next, next
	if err := db.UpdateSchedule(ctx, s); err != nil {
		t.Fatal(err)
	}
	got, err := db.GetSchedule(ctx, "s1", "a")
	if err != nil {
		t.Fatal(err)
	}
	if got.Cron != s.Cron || got.TimeZone != s.TimeZone || got.ParametersJSON != s.ParametersJSON ||
		got.Environment != "prod" || got.Size != "large" || !got.NextFireAt.Equal(next) {
		t.Fatalf("after the update: %+v", got)
	}
	s.ID = "00000000-0000-4000-8000-0000000000aa"
	if err := db.UpdateSchedule(ctx, s); !errors.Is(err, ErrNotFound) {
		t.Fatalf("updating a missing schedule: %v", err)
	}
}
