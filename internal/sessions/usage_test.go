// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"context"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Usage for sessions (docs/project/plan-v0.6.md, V8): summed from the samples,
// listed once each session ends, in the order they ended, with a cursor.
func TestSessionUsageAndEndedList(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, nil)
	a := e.open(t, "a.ipynb", "read-only")
	b := e.open(t, "b.ipynb", "read-only")
	waitFor(t, "both ready", func() bool {
		return e.session(t, a.ID).Status == store.SessionReady && e.session(t, b.ID).Status == store.SessionReady
	})
	at := time.Now().Truncate(time.Second)
	// a: 500 millicores for 10 s, then 1000 for 5 s; memory up to 300.
	for i, s := range []store.RunSample{{At: at, MemoryBytes: 100, CPUMillicores: 500}, {At: at.Add(10 * time.Second), MemoryBytes: 300, CPUMillicores: 1000},
		{At: at.Add(15 * time.Second), MemoryBytes: 200, CPUMillicores: 0}} {
		if err := e.db.AddSessionSample(ctx, a.ID, s); err != nil {
			t.Fatalf("sample %d: %v", i, err)
		}
	}
	_, u, err := e.m.Usage(ctx, "alice", e.space, a.ID)
	if err != nil || u.Sum.Samples != 3 || u.Sum.PeakMemoryBytes != 300 || math.Abs(u.Sum.CPUSeconds-10) > 0.001 {
		t.Fatalf("usage: %+v %v", u.Sum, err)
	}
	if len(u.Samples) != 3 {
		t.Fatalf("samples: %d", len(u.Samples))
	}
	if _, _, err := e.m.Usage(ctx, "bob", e.space, a.ID); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob seeing alice's: %v", err)
	}

	// Nothing ended yet; then a, then b, collected in that order, once each.
	list, _, next, err := e.m.Ended(ctx, "alice", e.space, "", 0)
	if err != nil || len(list) != 0 || next != "" {
		t.Fatalf("before: %v %q %v", list, next, err)
	}
	for _, s := range []store.Session{a, b} {
		if _, err := e.m.End(ctx, "alice", e.space, s.ID, "alice"); err != nil {
			t.Fatal(err)
		}
		e.clock.add(time.Second)
	}
	list, usage, next, err := e.m.Ended(ctx, "alice", e.space, "", 1)
	if err != nil || len(list) != 1 || list[0].ID != a.ID || usage[a.ID].PeakMemoryBytes != 300 {
		t.Fatalf("first page: %v %v %v", list, usage, err)
	}
	list, usage, next2, err := e.m.Ended(ctx, "alice", e.space, next, 10)
	if err != nil || len(list) != 1 || list[0].ID != b.ID || usage[b.ID].Samples != 0 {
		t.Fatalf("second page: %v %v %v", list, usage, err)
	}
	if list, _, next3, _ := e.m.Ended(ctx, "alice", e.space, next2, 10); len(list) != 0 || next3 != next2 {
		t.Fatalf("after the last: %v %q", list, next3)
	}
	var ie *InvalidError
	if _, _, _, err := e.m.Ended(ctx, "alice", e.space, "nonsense", 10); !errors.As(err, &ie) {
		t.Fatalf("a bad cursor: %v", err)
	}
	if _, _, _, err := e.m.Ended(ctx, "bob", e.space, "", 10); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob without a role: %v", err)
	}
}
