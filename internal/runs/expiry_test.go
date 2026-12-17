// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// A run is use of its space; the cleanup deletes a space unused past its
// expiry, with an audit row, and leaves one with a queued or running run.
func TestRetentionDeletesExpiredSpaces(t *testing.T) {
	var rec *audit.Recorder
	e := newEnvWith(t, func(d *Deps, db *store.DB, _ string) {
		rec = audit.New(audit.Config{Enabled: true, Retention: time.Hour}, db, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
		d.Audit = rec
	})
	ctx := context.Background()
	sid := e.space(t, "alice")
	long := time.Now().Add(-3 * time.Hour)
	// A run moves the expiry forward (when it starts and when it ends). The
	// space expires only while its run is going: the manager's first
	// retention pass, as it starts, would delete an expired idle space.
	e.be.behave = succeed(time.Second)
	first := e.submit(t, "alice", sid, "")
	e.wait(t, "alice", sid, first.ID, false)
	if err := e.db.SetSpaceExpiry(ctx, sid, time.Hour, long); err != nil { // expired two hours ago
		t.Fatal(err)
	}
	e.wait(t, "alice", sid, first.ID, true)
	sp, err := e.sp.Get(ctx, "alice", sid)
	if err != nil || sp.ExpiresAt.Before(time.Now().Add(50*time.Minute)) {
		t.Fatalf("after a run: expires at %v, %v", sp.ExpiresAt, err)
	}
	e.m.RunRetention(ctx)
	if _, err := e.sp.Get(ctx, "alice", sid); err != nil {
		t.Fatalf("a space just used was deleted: %v", err)
	}

	// Unused past its expiry, with a run still going: kept.
	e.be.behave = succeed(time.Hour)
	busy := e.space(t, "alice")
	running := e.submit(t, "alice", busy, "")
	e.wait(t, "alice", busy, running.ID, false)
	if err := e.db.SetSpaceExpiry(ctx, busy, time.Hour, long); err != nil {
		t.Fatal(err)
	}
	if err := e.db.SetSpaceExpiry(ctx, sid, time.Hour, long); err != nil {
		t.Fatal(err)
	}
	e.m.RunRetention(ctx)
	if _, err := e.sp.Get(ctx, "alice", sid); !errors.Is(err, spaces.ErrNotFound) {
		t.Fatalf("expired space still there: %v", err)
	}
	if _, err := e.sp.Get(ctx, "alice", busy); err != nil {
		t.Fatalf("a space with a running run was deleted: %v", err)
	}
	rows, _, err := rec.List(ctx, store.AuditFilter{Action: audit.ActionExpireSpace}, "", 10)
	if err != nil || len(rows) != 1 {
		t.Fatalf("audit rows %+v %v", rows, err)
	}
	if r := rows[0]; r.Actor != audit.ActorSystem || r.Method != "system" || r.Via != "cleanup" || r.SpaceID != sid || r.Detail == "" {
		t.Fatalf("audit row %+v", r)
	}
}
