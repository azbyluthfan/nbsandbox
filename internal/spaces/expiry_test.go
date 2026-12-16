// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

func TestParseAndFormatExpiry(t *testing.T) {
	for in, want := range map[string]time.Duration{"72h": 72 * time.Hour, "90m": 90 * time.Minute, "0": 0, " 1h30m ": 90 * time.Minute, "0s": 0} {
		if got, err := ParseExpiry(in); err != nil || got != want {
			t.Errorf("ParseExpiry(%q) = %v, %v", in, got, err)
		}
	}
	for _, in := range []string{"", "3 days", "-1h", "1d"} {
		var ie *InvalidError
		if _, err := ParseExpiry(in); !errors.As(err, &ie) {
			t.Errorf("ParseExpiry(%q) = %v, want an InvalidError", in, err)
		}
	}
	for d, want := range map[time.Duration]string{72 * time.Hour: "72h", 90 * time.Minute: "90m", 45 * time.Second: "45s", 0: "0", 1500 * time.Millisecond: "1.5s"} {
		if got := FormatExpiry(d); got != want {
			t.Errorf("FormatExpiry(%v) = %q, want %q", d, got, want)
		}
	}
}

// A space's expiry: set when it is created (or the default), checked
// against the bounds, changed and removed by its owners only.
func TestCreateAndUpdateExpiry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 10<<20)
	now := time.UnixMilli(1_800_000_000_000)
	e.svc.now = func() time.Time { return now }
	d := func(v time.Duration) *time.Duration { return &v }

	sp, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "chat", ExpiresAfter: d(24 * time.Hour)})
	if err != nil || sp.ExpiresAfter != 24*time.Hour || !sp.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("create %+v %v", sp, err)
	}
	if got, _ := e.svc.Get(ctx, "alice", sp.ID); got.ExpiresAfter != 24*time.Hour || !got.ExpiresAt.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("get %+v", got)
	}
	plain, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "plain"})
	if err != nil || plain.ExpiresAfter != 0 || !plain.ExpiresAt.IsZero() {
		t.Fatalf("no expiry by default %+v %v", plain, err)
	}
	for _, bad := range []time.Duration{30 * time.Minute, 8761 * time.Hour} {
		var ie *InvalidError
		if _, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{ExpiresAfter: d(bad)}); !errors.As(err, &ie) ||
			!strings.Contains(err.Error(), "between 1h and 8760h") {
			t.Errorf("expiry %v: %v", bad, err)
		}
	}

	// Owners change it (counted from now) or remove it; writers can't.
	if _, err := e.svc.PutMember(ctx, "alice", sp.ID, "bob", RoleWrite); err != nil {
		t.Fatal(err)
	}
	var fe *ForbiddenError
	if _, err := e.svc.Update(ctx, "bob", sp.ID, UpdateRequest{ExpiresAfter: d(2 * time.Hour)}); !errors.As(err, &fe) {
		t.Fatalf("a writer changed the expiry: %v", err)
	}
	if _, err := e.svc.Update(ctx, "carol", sp.ID, UpdateRequest{ExpiresAfter: d(2 * time.Hour)}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a stranger: %v", err)
	}
	now = now.Add(time.Hour)
	got, err := e.svc.Update(ctx, "alice", sp.ID, UpdateRequest{ExpiresAfter: d(2 * time.Hour)})
	if err != nil || got.ExpiresAfter != 2*time.Hour || !got.ExpiresAt.Equal(now.Add(2*time.Hour)) || got.Name != "chat" {
		t.Fatalf("changed %+v %v", got, err)
	}
	name := "renamed"
	got, err = e.svc.Update(ctx, "alice", sp.ID, UpdateRequest{Name: &name, ExpiresAfter: d(0)})
	if err != nil || got.ExpiresAfter != 0 || !got.ExpiresAt.IsZero() || got.Name != "renamed" {
		t.Fatalf("removed %+v %v", got, err)
	}
	var ie *InvalidError
	if _, err := e.svc.Update(ctx, "alice", sp.ID, UpdateRequest{}); !errors.As(err, &ie) {
		t.Fatalf("nothing to change: %v", err)
	}
	if _, err := e.svc.Update(ctx, "alice", sp.ID, UpdateRequest{ExpiresAfter: d(time.Minute)}); !errors.As(err, &ie) {
		t.Fatalf("too short: %v", err)
	}
}

// With spaces.default_expiry, a space created without one gets it, and a
// caller may pick another expiry (to the cap) but not none.
func TestDefaultExpiry(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 10<<20)
	e.svc.cfg.DefaultExpiry, e.svc.cfg.MaxExpiry = 72*time.Hour, 720*time.Hour
	d := func(v time.Duration) *time.Duration { return &v }

	sp, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "a"})
	if err != nil || sp.ExpiresAfter != 72*time.Hour {
		t.Fatalf("default %+v %v", sp, err)
	}
	if sp, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{ExpiresAfter: d(720 * time.Hour)}); err != nil || sp.ExpiresAfter != 720*time.Hour {
		t.Fatalf("longer %+v %v", sp, err)
	}
	var ie *InvalidError
	if _, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{ExpiresAfter: d(721 * time.Hour)}); !errors.As(err, &ie) {
		t.Fatalf("over the cap: %v", err)
	}
	if _, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{ExpiresAfter: d(0)}); !errors.As(err, &ie) ||
		!strings.Contains(err.Error(), "always expire") {
		t.Fatalf("none: %v", err)
	}
	if _, err := e.svc.Update(ctx, "alice", sp.ID, UpdateRequest{ExpiresAfter: d(0)}); !errors.As(err, &ie) {
		t.Fatalf("removed: %v", err)
	}
}

// An idempotent creation's key covers the expiry asked for.
func TestCreateExpiryIdempotency(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 10<<20)
	d := func(v time.Duration) *time.Duration { return &v }
	sp, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "a", IdempotencyKey: "k", ExpiresAfter: d(time.Hour)})
	if err != nil {
		t.Fatal(err)
	}
	again, replay, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "a", IdempotencyKey: "k", ExpiresAfter: d(time.Hour)})
	if err != nil || !replay || again.ID != sp.ID || again.ExpiresAfter != time.Hour {
		t.Fatalf("replay %+v %v %v", again, replay, err)
	}
	if _, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "a", IdempotencyKey: "k", ExpiresAfter: d(2 * time.Hour)}); !errors.Is(err, ErrIdempotencyMismatch) {
		t.Fatalf("another expiry, same key: %v", err)
	}
}

// File changes are use: the expiry moves forward.
func TestFileChangesTouchTheSpace(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 10<<20)
	now := time.UnixMilli(1_800_000_000_000)
	e.svc.now = func() time.Time { return now }
	d := time.Hour
	sp, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{ExpiresAfter: &d})
	if err != nil {
		t.Fatal(err)
	}
	step := func(what string, f func() error) {
		t.Helper()
		now = now.Add(10 * time.Minute)
		if err := f(); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if got, _ := e.svc.Get(ctx, "alice", sp.ID); !got.ExpiresAt.Equal(now.Add(time.Hour)) {
			t.Fatalf("after %s: expires at %v, want %v", what, got.ExpiresAt, now.Add(time.Hour))
		}
	}
	step("upload", func() error { _, err := e.svc.Upload(ctx, "alice", sp.ID, "", parts("a.csv", "x")); return err })
	step("folder", func() error { _, err := e.svc.CreateFolder(ctx, "alice", sp.ID, "data"); return err })
	step("move", func() error { _, err := e.svc.Move(ctx, "alice", sp.ID, "a.csv", "data/a.csv", ""); return err })
	step("write", func() error {
		_, err := e.svc.WriteFile(ctx, "alice", sp.ID, WriteRequest{Path: "b.csv", Body: strings.NewReader("y"), IfNoneMatch: true})
		return err
	})
	step("delete", func() error { return e.svc.DeletePath(ctx, "alice", sp.ID, "b.csv", false) })
}

// DeleteExpired deletes what DELETE /v1/spaces/{id} would, and only spaces
// past their expiry that nothing uses or keeps.
func TestDeleteExpired(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 10<<20)
	now := time.Now().Add(-3 * time.Hour)
	e.svc.now = func() time.Time { return now }
	d := time.Hour
	gone, _, err := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "old", ExpiresAfter: &d,
		Members: []Grant{{Principal: "bob", Role: RoleRead}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.svc.Upload(ctx, "alice", gone.ID, "", parts("a.csv", "x")); err != nil {
		t.Fatal(err)
	}
	busy, _, _ := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "busy", ExpiresAfter: &d})
	if err := e.db.InsertRun(ctx, store.NewRun{ID: NewID(), SpaceID: busy.ID, Owner: "alice", Notebook: "a.ipynb", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	kept, _, _ := e.svc.CreateWith(ctx, "alice", CreateRequest{Name: "kept"})

	now = time.Now()
	out, err := e.svc.DeleteExpired(ctx)
	if err != nil || len(out) != 1 || out[0].ID != gone.ID || out[0].Owner != "alice" || out[0].Name != "old" {
		t.Fatalf("deleted %+v %v", out, err)
	}
	if _, err := e.svc.Get(ctx, "alice", gone.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expired space still there: %v", err)
	}
	if _, err := os.Stat(e.svc.Dir(gone.ID)); !os.IsNotExist(err) {
		t.Fatalf("its folder is still there: %v", err)
	}
	if ms, _ := e.db.SpaceMembers(ctx, gone.ID); len(ms) != 0 {
		t.Fatalf("its members are still there: %+v", ms)
	}
	for _, id := range []string{busy.ID, kept.ID} {
		if _, err := e.svc.Get(ctx, "alice", id); err != nil {
			t.Fatalf("%s: %v", id, err)
		}
	}
	// Nothing refers to its files' contents any more: the next garbage
	// collection removes them.
	refs, err := e.svc.referenced(ctx)
	if err != nil || len(refs) != 0 {
		t.Fatalf("still referenced: %v %v", refs, err)
	}
}
