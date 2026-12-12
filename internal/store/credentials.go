// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"time"
)

// RunCredential is a credential a run or session supplied for one of its
// names (docs/project/plan-v0.6.md, V4), sealed by the connections service.
type RunCredential struct {
	Name      string
	Sealed    []byte
	ExpiresAt time.Time // zero: not given
}

func unixOrZero(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func timeOrZero(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

func insertCredentials(ctx context.Context, tx txn, subject string, creds []RunCredential, now time.Time) error {
	for _, c := range creds {
		if _, err := tx.ExecContext(ctx, `INSERT INTO run_credentials(subject, name, sealed, expires_at, created_at) VALUES (?, ?, ?, ?, ?)
			ON CONFLICT (subject, name) DO UPDATE SET sealed = EXCLUDED.sealed, expires_at = EXCLUDED.expires_at, created_at = EXCLUDED.created_at`,
			subject, c.Name, c.Sealed, unixOrZero(c.ExpiresAt), now.UnixMilli()); err != nil {
			return err
		}
	}
	return nil
}

// PutCredentials stores (or replaces) a run's or session's credentials.
func (db *DB) PutCredentials(ctx context.Context, subject string, creds []RunCredential, now time.Time) error {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := insertCredentials(ctx, tx, subject, creds, now); err != nil {
		return err
	}
	return tx.Commit()
}

// Credentials returns a run's or session's credentials, by name.
func (db *DB) Credentials(ctx context.Context, subject string) (map[string]RunCredential, error) {
	rows, err := db.w.QueryContext(ctx, "SELECT name, sealed, expires_at FROM run_credentials WHERE subject = ?", subject)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string]RunCredential{}
	for rows.Next() {
		var c RunCredential
		var exp int64
		if err := rows.Scan(&c.Name, &c.Sealed, &exp); err != nil {
			return nil, err
		}
		c.ExpiresAt = timeOrZero(exp)
		out[c.Name] = c
	}
	return out, rows.Err()
}

// DeleteCredentials removes a run's or session's credentials (it ended).
func (db *DB) DeleteCredentials(ctx context.Context, subject string) error {
	_, err := db.w.ExecContext(ctx, "DELETE FROM run_credentials WHERE subject = ?", subject)
	return err
}

// DeleteEndedCredentials removes the credentials of runs and sessions that
// have ended, or that no longer exist, and were stored before t (a run's
// row is written in the same transaction as its credentials; a session's
// just after its row).
func (db *DB) DeleteEndedCredentials(ctx context.Context, t time.Time) (int64, error) {
	res, err := db.w.ExecContext(ctx, `DELETE FROM run_credentials c WHERE c.created_at < ?
		AND NOT EXISTS (SELECT 1 FROM runs r WHERE r.id = c.subject AND r.status IN ('queued', 'running'))
		AND NOT EXISTS (SELECT 1 FROM sessions s WHERE s.id = c.subject AND s.status <> 'ended')`, t.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}
