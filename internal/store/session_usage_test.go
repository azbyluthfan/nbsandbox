// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"math"
	"testing"
	"time"
)

// Session samples, their sums, ended sessions in order, and per-run or
// per-session credentials and their clean-up (docs/project/plan-v0.6.md, V4, V8).
func TestSessionUsageAndCredentials(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	at := time.Now().Truncate(time.Millisecond)
	sessions := []Session{newSession("x1", "s1", "a.ipynb", SessionReadOnly), newSession("x2", "s1", "b.ipynb", SessionReadOnly)}
	sessions[0].Credentials = []RunCredential{{Name: "people", Sealed: []byte("sealed"), ExpiresAt: at.Add(time.Hour)}}
	for _, s := range sessions {
		if _, _, err := db.OpenSession(ctx, s, 0); err != nil {
			t.Fatal(err)
		}
	}
	if c, err := db.Credentials(ctx, "x1"); err != nil || string(c["people"].Sealed) != "sealed" || !c["people"].ExpiresAt.Equal(at.Add(time.Hour)) {
		t.Fatalf("credentials with the session: %+v %v", c, err)
	}
	if err := db.PutCredentials(ctx, "x1", []RunCredential{{Name: "people", Sealed: []byte("new")}}, at); err != nil {
		t.Fatal(err)
	}
	if c, _ := db.Credentials(ctx, "x1"); string(c["people"].Sealed) != "new" || !c["people"].ExpiresAt.IsZero() {
		t.Fatalf("replaced: %+v", c)
	}

	w := int64(7)
	for i, s := range []RunSample{{At: at, MemoryBytes: 10, CPUMillicores: 2000, WrittenBytes: &w}, {At: at.Add(3 * time.Second), MemoryBytes: 30, CPUMillicores: 0}} {
		if err := db.AddSessionSample(ctx, "x1", s); err != nil {
			t.Fatalf("sample %d: %v", i, err)
		}
	}
	ss, err := db.SessionSamples(ctx, "x1")
	if err != nil || len(ss) != 2 || ss[0].WrittenBytes == nil || *ss[0].WrittenBytes != 7 || ss[1].WrittenBytes != nil {
		t.Fatalf("samples: %+v %v", ss, err)
	}
	u, err := db.SessionsUsage(ctx, []string{"x1", "x2"})
	if err != nil || u["x1"].PeakMemoryBytes != 30 || math.Abs(u["x1"].CPUSeconds-6) > 0.001 || u["x1"].Samples != 2 {
		t.Fatalf("usage: %+v %v", u, err)
	}
	if _, ok := u["x2"]; ok {
		t.Fatal("x2 has no samples")
	}
	if u, err := db.SessionsUsage(ctx, nil); err != nil || len(u) != 0 {
		t.Fatalf("none: %v %v", u, err)
	}

	// Ended in order; their credentials go with them.
	for i, id := range []string{"x2", "x1"} {
		if _, err := db.EndSession(ctx, id, "ended", "alice", at.Add(time.Duration(i)*time.Second)); err != nil {
			t.Fatal(err)
		}
	}
	if c, _ := db.Credentials(ctx, "x1"); len(c) != 0 {
		t.Fatalf("credentials after the end: %+v", c)
	}
	list, err := db.EndedSessions(ctx, "s1", "", 0, "", 10)
	if err != nil || len(list) != 2 || list[0].ID != "x2" || list[1].ID != "x1" {
		t.Fatalf("ended: %+v %v", list, err)
	}
	if list, _ := db.EndedSessions(ctx, "s1", "", list[0].EndedAt.UnixMilli(), list[0].ID, 10); len(list) != 1 || list[0].ID != "x1" {
		t.Fatalf("after x2: %+v", list)
	}
	if list, _ := db.EndedSessions(ctx, "s1", "bob", 0, "", 10); len(list) != 0 {
		t.Fatalf("bob's: %+v", list)
	}

	// A left-over credential of something that ended is swept.
	if err := db.PutCredentials(ctx, "gone-run", []RunCredential{{Name: "n", Sealed: []byte("x")}}, at.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if n, err := db.DeleteEndedCredentials(ctx, at); err != nil || n != 1 {
		t.Fatalf("swept %d, %v", n, err)
	}
	if err := db.DeleteCredentials(ctx, "none"); err != nil {
		t.Fatal(err)
	}
}
