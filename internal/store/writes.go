// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"time"
)

// RunWrite is one write a run made through its fetcher, as the fetcher
// recorded it (docs/project/plan-writes.md).
type RunWrite struct {
	RunID     string
	Name      string // the space's name for the connection
	Type      string // the connection's type
	Op        string // append or write_file
	Target    string // schema.table, or the object's path in its bucket or container
	Rows      int64
	Bytes     int64 // Arrow bytes the fetcher received
	WrittenAt time.Time
}

// InsertRunWrite records one of a run's writes.
func (db *DB) InsertRunWrite(ctx context.Context, w RunWrite) error {
	_, err := db.w.ExecContext(ctx, `INSERT INTO run_writes (run_id, name, type, op, target, rows, bytes, written_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, w.RunID, w.Name, w.Type, w.Op, w.Target, w.Rows, w.Bytes, w.WrittenAt.UnixMilli())
	return err
}

// RunWrites returns a run's writes, in the order they were made.
func (db *DB) RunWrites(ctx context.Context, runID string) ([]RunWrite, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT run_id, name, type, op, target, rows, bytes, written_at FROM run_writes
		WHERE run_id = ? ORDER BY seq`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunWrite
	for rows.Next() {
		var w RunWrite
		var at int64
		if err := rows.Scan(&w.RunID, &w.Name, &w.Type, &w.Op, &w.Target, &w.Rows, &w.Bytes, &at); err != nil {
			return nil, err
		}
		w.WrittenAt = time.UnixMilli(at)
		out = append(out, w)
	}
	return out, rows.Err()
}
