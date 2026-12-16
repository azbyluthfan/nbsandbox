// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"testing"
	"time"
)

func TestRunWrites(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpaceFor(t, db, "s1", "alice")
	now := time.Now()
	if err := db.InsertRun(ctx, NewRun{ID: "r1", SpaceID: "s1", Owner: "alice", Notebook: "a.ipynb", ParametersJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if ws, err := db.RunWrites(ctx, "r1"); err != nil || len(ws) != 0 {
		t.Fatalf("none: %+v %v", ws, err)
	}
	for i, w := range []RunWrite{
		{RunID: "r1", Name: "crm", Type: "postgresql", Op: "append", Target: "public.scores", Rows: 3, Bytes: 100, WrittenAt: now},
		{RunID: "r1", Name: "lake", Type: "s3", Op: "write_file", Target: "exports/a.parquet", Rows: 9, Bytes: 900, WrittenAt: now.Add(time.Second)},
	} {
		if err := db.InsertRunWrite(ctx, w); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := db.InsertRunWrite(ctx, RunWrite{RunID: "r1", Name: "x", Type: "s3", Op: "delete", WrittenAt: now}); err == nil {
		t.Fatal("an unknown op recorded")
	}
	ws, err := db.RunWrites(ctx, "r1")
	if err != nil || len(ws) != 2 || ws[0].Name != "crm" || ws[1].Target != "exports/a.parquet" || ws[1].Rows != 9 ||
		ws[0].WrittenAt.UnixMilli() != now.UnixMilli() {
		t.Fatalf("writes: %+v %v", ws, err)
	}
}
