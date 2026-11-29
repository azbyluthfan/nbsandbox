// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"time"
)

// AddSessionSample records one sample of a session.
func (db *DB) AddSessionSample(ctx context.Context, sessionID string, s RunSample) error {
	var written sql.NullInt64
	if s.WrittenBytes != nil {
		written = sql.NullInt64{Int64: *s.WrittenBytes, Valid: true}
	}
	_, err := db.w.ExecContext(ctx, `INSERT INTO session_samples(session_id, at, memory_bytes, cpu_millicores, written_bytes)
		VALUES (?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`, sessionID, s.At.UnixMilli(), s.MemoryBytes, s.CPUMillicores, written)
	return err
}

// SessionSamples returns a session's samples, oldest first (MaxRunSamples
// at most).
func (db *DB) SessionSamples(ctx context.Context, sessionID string) ([]RunSample, error) {
	rows, err := db.r.QueryContext(ctx, `SELECT at, memory_bytes, cpu_millicores, written_bytes FROM session_samples
		WHERE session_id = ? ORDER BY at LIMIT ?`, sessionID, MaxRunSamples)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []RunSample
	for rows.Next() {
		var s RunSample
		var at int64
		var written sql.NullInt64
		if err := rows.Scan(&at, &s.MemoryBytes, &s.CPUMillicores, &written); err != nil {
			return nil, err
		}
		s.At = time.UnixMilli(at)
		if written.Valid {
			s.WrittenBytes = &written.Int64
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// SessionUsage sums a session's samples: its peak memory, and the CPU
// seconds it used (each sample's rate times the time to the next one).
// Samples zero if it has none.
type SessionUsage struct {
	CPUSeconds      float64
	PeakMemoryBytes int64
	Samples         int
}

const sessionUsageSQL = `SELECT session_id, COALESCE(MAX(memory_bytes), 0), COUNT(*),
	COALESCE(SUM(cpu_millicores / 1000.0 * (next_at - at) / 1000.0), 0)
	FROM (SELECT session_id, at, memory_bytes, cpu_millicores,
	        COALESCE(LEAD(at) OVER (PARTITION BY session_id ORDER BY at), at) AS next_at
	      FROM session_samples WHERE session_id = ANY(?::text[])) s
	GROUP BY session_id`

// SessionsUsage returns the usage of each of ids that has samples.
func (db *DB) SessionsUsage(ctx context.Context, ids []string) (map[string]SessionUsage, error) {
	out := map[string]SessionUsage{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.r.QueryContext(ctx, sessionUsageSQL, ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id string
		var u SessionUsage
		if err := rows.Scan(&id, &u.PeakMemoryBytes, &u.Samples, &u.CPUSeconds); err != nil {
			return nil, err
		}
		out[id] = u
	}
	return out, rows.Err()
}

// EndedSessions lists a space's ended sessions (only owner's, unless owner
// is empty), in the order they ended, after the cursor (ended_at ms and
// ID; zero: from the first), at most limit.
func (db *DB) EndedSessions(ctx context.Context, spaceID, owner string, afterMS int64, afterID string, limit int) ([]Session, error) {
	rows, err := db.r.QueryContext(ctx, "SELECT "+sessionCols+` FROM sessions
		WHERE space_id = ? AND status = 'ended' AND (? = '' OR owner = ?) AND (ended_at, id) > (?, ?)
		ORDER BY ended_at, id LIMIT ?`, spaceID, owner, owner, afterMS, afterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Session
	for rows.Next() {
		s, err := scanSession(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}
