// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"
)

// RunWrite is one write a run made through its fetcher, as the fetcher
// recorded it (docs/project/plan-writes.md).
type RunWrite struct {
	RunID  string
	Name   string   // the space's name for the connection
	Type   string   // the connection's type
	Op     string   // append, upsert, write_file or create_table
	Target string   // schema.table, or the object's path in its bucket or container
	Key    []string // a keyed append's or an upsert's key columns
	Rows   int64
	// Inserted, Updated and Skipped: rows into a table, nil where the
	// database doesn't tell them apart (and for files).
	Inserted, Updated, Skipped *int64
	Bytes                      int64 // Arrow bytes the fetcher received
	// Created: a create_table's, whether it created the table (false: it
	// was there already, as asked); nil for the other ops.
	Created   *bool
	WrittenAt time.Time
}

// InsertRunWrite records one of a run's writes.
func (db *DB) InsertRunWrite(ctx context.Context, w RunWrite) error {
	key := ""
	if len(w.Key) > 0 {
		b, _ := json.Marshal(w.Key)
		key = string(b)
	}
	_, err := db.w.ExecContext(ctx, `INSERT INTO run_writes (run_id, name, type, op, target, key_columns, rows, inserted, updated, skipped, bytes,
		created, written_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, w.RunID, w.Name, w.Type, w.Op, w.Target, key, w.Rows, w.Inserted,
		w.Updated, w.Skipped, w.Bytes, w.Created, w.WrittenAt.UnixMilli())
	return err
}

// RunWrites returns a run's writes, in the order they were made.
func (db *DB) RunWrites(ctx context.Context, runID string) ([]RunWrite, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT run_id, name, type, op, target, key_columns, rows, inserted, updated, skipped, bytes, created, written_at
		FROM run_writes WHERE run_id = ? ORDER BY seq`, runID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunWrite
	for rows.Next() {
		var w RunWrite
		var at int64
		var key string
		var ins, upd, skip sql.NullInt64
		var created sql.NullBool
		if err := rows.Scan(&w.RunID, &w.Name, &w.Type, &w.Op, &w.Target, &key, &w.Rows, &ins, &upd, &skip, &w.Bytes, &created, &at); err != nil {
			return nil, err
		}
		if key != "" {
			_ = json.Unmarshal([]byte(key), &w.Key)
		}
		w.Inserted, w.Updated, w.Skipped = nullInt(ins), nullInt(upd), nullInt(skip)
		if created.Valid {
			w.Created = &created.Bool
		}
		w.WrittenAt = time.UnixMilli(at)
		out = append(out, w)
	}
	return out, rows.Err()
}

func nullInt(n sql.NullInt64) *int64 {
	if !n.Valid {
		return nil
	}
	return &n.Int64
}
