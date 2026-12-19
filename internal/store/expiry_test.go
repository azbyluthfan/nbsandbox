// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func seedExpiring(t *testing.T, db *DB, id string, created time.Time, after time.Duration) {
	t.Helper()
	if err := db.CreateSpace(context.Background(), Space{ID: id, Owner: "alice", CreatedAt: created, UpdatedAt: created, ExpiresAfter: after}); err != nil {
		t.Fatal(err)
	}
}

func expiredIDs(t *testing.T, db *DB, now time.Time) map[string]bool {
	t.Helper()
	list, err := db.ExpiredSpaces(context.Background(), now, 100)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]bool{}
	for _, sp := range list {
		out[sp.ID] = true
	}
	return out
}

// A space's expiry is stored with it, read back with every view, and
// changed or removed later.
func TestSpaceExpiryIsStored(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	base := time.UnixMilli(1_800_000_000_000)
	seedExpiring(t, db, "s1", base, 24*time.Hour)
	seedSpace(t, db, "s2")

	sp, err := db.GetSpace(ctx, "alice", "s1")
	if err != nil || sp.ExpiresAfter != 24*time.Hour || !sp.ExpiresAt.Equal(base.Add(24*time.Hour)) {
		t.Fatalf("get %+v %v", sp, err)
	}
	if sp, _ := db.SpaceAccess(ctx, "alice", nil, "s2"); sp.ExpiresAfter != 0 || !sp.ExpiresAt.IsZero() {
		t.Fatalf("no expiry %+v", sp)
	}
	page, err := db.ListSpaces(ctx, "alice", nil, "", "", 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("list %+v %v", page, err)
	}
	for _, sp := range page.Items {
		if (sp.ID == "s1") != (sp.ExpiresAfter > 0) {
			t.Fatalf("listed %+v", sp)
		}
	}
	if err := db.SetSpaceExpiry(ctx, "s2", 2*time.Hour, base); err != nil {
		t.Fatal(err)
	}
	if sp, _ := db.GetSpace(ctx, "alice", "s2"); sp.ExpiresAfter != 2*time.Hour || !sp.ExpiresAt.Equal(base.Add(2*time.Hour)) {
		t.Fatalf("set %+v", sp)
	}
	if err := db.SetSpaceExpiry(ctx, "s2", 0, base); err != nil {
		t.Fatal(err)
	}
	if sp, _ := db.GetSpace(ctx, "alice", "s2"); sp.ExpiresAfter != 0 || !sp.ExpiresAt.IsZero() {
		t.Fatalf("removed %+v", sp)
	}
	if err := db.SetSpaceExpiry(ctx, "nope", time.Hour, base); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing space: %v", err)
	}
}

// Activity moves the expiry forward, but seldom: not by less than a
// minute (or 1% of a long expiry). A space without one is untouched.
func TestTouchSpace(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	base := time.UnixMilli(1_800_000_000_000)
	seedExpiring(t, db, "s1", base, time.Hour)
	seedExpiring(t, db, "long", base, 1000*time.Hour) // 1%: 10h
	seedSpace(t, db, "plain")

	if moved, err := db.TouchSpace(ctx, "s1", base.Add(30*time.Second)); err != nil || moved {
		t.Fatalf("30 s later: moved %v %v", moved, err)
	}
	if moved, err := db.TouchSpace(ctx, "s1", base.Add(2*time.Minute)); err != nil || !moved {
		t.Fatalf("2 min later: moved %v %v", moved, err)
	}
	if sp, _ := db.GetSpace(ctx, "alice", "s1"); !sp.ExpiresAt.Equal(base.Add(2*time.Minute + time.Hour)) {
		t.Fatalf("expires at %v", sp.ExpiresAt)
	}
	if moved, _ := db.TouchSpace(ctx, "long", base.Add(5*time.Hour)); moved {
		t.Fatal("a 1000h expiry moved by 5h (under 1%)")
	}
	if moved, _ := db.TouchSpace(ctx, "long", base.Add(11*time.Hour)); !moved {
		t.Fatal("a 1000h expiry not moved by 11h")
	}
	if moved, err := db.TouchSpace(ctx, "plain", base.Add(time.Hour)); err != nil || moved {
		t.Fatalf("no expiry: moved %v %v", moved, err)
	}
	if sp, _ := db.GetSpace(ctx, "alice", "plain"); !sp.ExpiresAt.IsZero() {
		t.Fatalf("no expiry got one: %v", sp.ExpiresAt)
	}
	if moved, err := db.TouchSpace(ctx, "nope", base); err != nil || moved {
		t.Fatalf("missing space: %v %v", moved, err)
	}
	// A short (test) expiry moves by a tenth of it.
	seedExpiring(t, db, "short", base, 10*time.Second)
	if moved, _ := db.TouchSpace(ctx, "short", base.Add(2*time.Second)); !moved {
		t.Fatal("a 10 s expiry not moved by 2 s")
	}
}

// Opening and ending a session is activity.
func TestSessionsTouchTheSpace(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	base := time.Now().Add(-2 * time.Hour)
	seedExpiring(t, db, "s1", base, time.Hour) // expired an hour ago
	s := newSession("x1", "s1", "a.ipynb", SessionReadWrite)
	if _, _, err := db.OpenSession(ctx, s, 0); err != nil {
		t.Fatal(err)
	}
	sp, _ := db.GetSpace(ctx, "alice", "s1")
	if !sp.ExpiresAt.Equal(time.UnixMilli(s.CreatedAt.Add(time.Hour).UnixMilli())) {
		t.Fatalf("after opening: expires at %v", sp.ExpiresAt)
	}
	end := s.CreatedAt.Add(10 * time.Minute)
	if ended, err := db.EndSession(ctx, "x1", "done", "alice", end); err != nil || !ended {
		t.Fatalf("end %v %v", ended, err)
	}
	if sp, _ := db.GetSpace(ctx, "alice", "s1"); !sp.ExpiresAt.Equal(time.UnixMilli(end.Add(time.Hour).UnixMilli())) {
		t.Fatalf("after ending: expires at %v", sp.ExpiresAt)
	}
	if ended, err := db.EndSession(ctx, "x1", "again", "alice", end); err != nil || ended {
		t.Fatalf("ended twice: %v %v", ended, err)
	}
}

// The cleanup finds the spaces past their expiry, skips those in use (a
// queued or running run, an open session) and those kept (a schedule that
// is on, a published function), and deletes the rest.
func TestExpiredSpaces(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	base := time.Now().Add(-3 * time.Hour)
	now := time.Now()
	for _, id := range []string{"idle", "running", "session", "scheduled", "paused", "function", "later"} {
		after := time.Hour
		if id == "later" {
			after = 10 * time.Hour
		}
		seedExpiring(t, db, id, base, after)
	}
	seedSpace(t, db, "never")

	if err := db.InsertRun(ctx, NewRun{ID: "r1", SpaceID: "running", Owner: "alice", Notebook: "a.ipynb", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.OpenSession(ctx, Session{ID: "k1", SpaceID: "session", Owner: "alice", Notebook: "a.ipynb",
		Mode: SessionReadOnly, CreatedAt: base}, 0); err != nil {
		t.Fatal(err)
	}
	seedSchedule(t, db, "scheduled", "nightly", now.Add(time.Hour))
	ps := seedSchedule(t, db, "paused", "nightly", now.Add(time.Hour))
	if _, err := db.PauseSchedule(ctx, ps.ID, "alice", "", base); err != nil {
		t.Fatal(err)
	}
	if err := db.AddFunctionVersion(ctx, FunctionVersion{SpaceID: "function", Function: "fn", Version: 1, Notebook: "nb.ipynb",
		FilesJSON: "[]", NotebookSHA256: "x", CreatedBy: "alice", CreatedAt: base}); err != nil {
		t.Fatal(err)
	}

	got := expiredIDs(t, db, now)
	if len(got) != 2 || !got["idle"] || !got["paused"] {
		t.Fatalf("expired %v, want idle and paused", got)
	}
	// Each delete checks again: a space used since it was listed stays.
	if err := db.InsertRun(ctx, NewRun{ID: "r2", SpaceID: "paused", Owner: "alice", Notebook: "a.ipynb", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if gone, err := db.DeleteExpiredSpace(ctx, "paused", now); err != nil || gone {
		t.Fatalf("a space with a queued run deleted: %v %v", gone, err)
	}
	if gone, err := db.DeleteExpiredSpace(ctx, "idle", now); err != nil || !gone {
		t.Fatalf("delete idle: %v %v", gone, err)
	}
	if _, err := db.GetSpace(ctx, "alice", "idle"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("idle still there: %v", err)
	}
	if gone, _ := db.DeleteExpiredSpace(ctx, "later", now); gone {
		t.Fatal("a space not yet expired deleted")
	}
	if gone, _ := db.DeleteExpiredSpace(ctx, "never", now); gone {
		t.Fatal("a space without an expiry deleted")
	}

	// Once the run and the session have ended, they expire too (from the
	// session's end: it is use).
	if _, err := db.FinishRun(ctx, "r1", Outcome{Status: "succeeded", FinishedAt: base}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.EndSession(ctx, "k1", "done", "", base.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	got = expiredIDs(t, db, now)
	if !got["running"] || !got["session"] || got["scheduled"] || got["function"] || got["later"] || got["never"] {
		t.Fatalf("expired %v", got)
	}
}
