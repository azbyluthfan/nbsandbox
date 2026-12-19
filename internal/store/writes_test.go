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
		{RunID: "r1", Name: "crm", Type: "postgresql", Op: "upsert", Target: "public.scores", Key: []string{"id", "day"}, Rows: 3,
			Inserted: ptr(int64(1)), Updated: ptr(int64(2)), Skipped: ptr(int64(0)), Bytes: 100, WrittenAt: now},
		{RunID: "r1", Name: "shop", Type: "mysql", Op: "upsert", Target: "crm.scores", Key: []string{"id"}, Rows: 3, Skipped: ptr(int64(0)),
			Bytes: 100, WrittenAt: now},
		{RunID: "r1", Name: "crm", Type: "postgresql", Op: "create_table", Target: "reports.daily", Key: []string{"id"}, Created: ptr(true), WrittenAt: now},
		{RunID: "r1", Name: "crm", Type: "postgresql", Op: "create_table", Target: "reports.daily", Created: ptr(false), WrittenAt: now},
	} {
		if err := db.InsertRunWrite(ctx, w); err != nil {
			t.Fatal(i, err)
		}
	}
	if err := db.InsertRunWrite(ctx, RunWrite{RunID: "r1", Name: "x", Type: "s3", Op: "delete", WrittenAt: now}); err == nil {
		t.Fatal("an unknown op recorded")
	}
	ws, err := db.RunWrites(ctx, "r1")
	if err != nil || len(ws) != 6 || ws[0].Name != "crm" || ws[1].Target != "exports/a.parquet" || ws[1].Rows != 9 ||
		ws[0].WrittenAt.UnixMilli() != now.UnixMilli() {
		t.Fatalf("writes: %+v %v", ws, err)
	}
	if ws[0].Key != nil || ws[1].Inserted != nil || ws[1].Skipped != nil {
		t.Errorf("a plain append and a file: %+v %+v", ws[0], ws[1])
	}
	if up := ws[2]; up.Op != "upsert" || len(up.Key) != 2 || up.Key[1] != "day" || *up.Inserted != 1 || *up.Updated != 2 || *up.Skipped != 0 {
		t.Errorf("an upsert: %+v", up)
	}
	if my := ws[3]; my.Inserted != nil || my.Updated != nil || my.Skipped == nil || my.Created != nil {
		t.Errorf("counts a database doesn't tell apart: %+v", my)
	}
	if c := ws[4]; c.Op != "create_table" || c.Created == nil || !*c.Created || len(c.Key) != 1 || c.Rows != 0 || c.Inserted != nil {
		t.Errorf("a table created: %+v", c)
	}
	if c := ws[5]; c.Created == nil || *c.Created {
		t.Errorf("a table already there: %+v", c)
	}
}

func ptr[T any](v T) *T { return &v }
