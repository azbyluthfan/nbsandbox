// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"time"
)

// Expiring spaces: a space with an expiry (expires_after) is deleted by the
// cleanup once it has gone unused that long. Activity (a run, a session, a
// file change, a publish) moves expires_at forward with TouchSpace.

// expiresAt is a new space's expires_at: NULL without an expiry.
func expiresAt(sp Space) any {
	if sp.ExpiresAfter <= 0 {
		return nil
	}
	return sp.CreatedAt.Add(sp.ExpiresAfter).UnixMilli()
}

// SetSpaceExpiry sets a space's expiry (after 0: none), counted from now.
func (db *DB) SetSpaceExpiry(ctx context.Context, id string, after time.Duration, now time.Time) error {
	var at any
	if after > 0 {
		at = now.Add(after).UnixMilli()
	}
	res, err := db.w.ExecContext(ctx, "UPDATE spaces SET expires_after = ?, expires_at = ?, updated_at = ? WHERE id = ?",
		max(after.Milliseconds(), 0), at, now.UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// touchSpaceSQL moves an expiring space's expires_at to now + expires_after
// (the first two parameters: now, now; the third the space's ID), unless it
// would move by less than 1% of expires_after or a minute, whichever is
// more (a tenth of expires_after when that is shorter than a minute):
// activity in a busy space writes the row seldom.
const touchSpaceSQL = `UPDATE spaces SET expires_at = ? + expires_after
	WHERE id = ? AND expires_after > 0
	AND expires_at < ? + expires_after - GREATEST(expires_after / 100, LEAST(60000, expires_after / 10))`

// TouchSpace records activity in a space: an expiring space's expiry moves
// forward (see touchSpaceSQL). It reports whether the row changed; a space
// without an expiry, or a missing one, is not an error.
func (db *DB) TouchSpace(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := db.w.ExecContext(ctx, touchSpaceSQL, now.UnixMilli(), id, now.UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

func touchSpaceTx(ctx context.Context, tx txn, id string, now time.Time) error {
	_, err := tx.ExecContext(ctx, touchSpaceSQL, now.UnixMilli(), id, now.UnixMilli())
	return err
}

// spaceIdle is the SQL condition that the space s may expire: nothing is
// using it (no queued or running run, no open session) and nothing keeps it
// (no schedule that is on, no published function).
const spaceIdle = `NOT EXISTS (SELECT 1 FROM runs WHERE space_id = s.id AND status IN ('queued', 'running'))
	AND NOT EXISTS (SELECT 1 FROM sessions WHERE space_id = s.id AND status <> 'ended')
	AND NOT EXISTS (SELECT 1 FROM schedules WHERE space_id = s.id AND NOT paused)
	AND NOT EXISTS (SELECT 1 FROM functions WHERE space_id = s.id)`

// ExpiredSpaces returns up to limit spaces past their expiry at now that
// may go (spaceIdle), the longest expired first. A space in use is left
// for a later pass.
func (db *DB) ExpiredSpaces(ctx context.Context, now time.Time, limit int) ([]Space, error) {
	rows, err := db.r.QueryContext(ctx, "SELECT "+spaceCols("s.")+` FROM spaces s
		WHERE s.expires_at IS NOT NULL AND s.expires_at <= ? AND `+spaceIdle+`
		ORDER BY s.expires_at, s.id LIMIT ?`, now.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Space
	for rows.Next() {
		var sc spaceScan
		if err := rows.Scan(sc.dest(false)...); err != nil {
			return nil, err
		}
		out = append(out, sc.space())
	}
	return out, rows.Err()
}

// DeleteExpiredSpace deletes the space, with its run rows, if it is still
// past its expiry at now and may still go (spaceIdle): the checks and the
// delete are one statement, so a run or session that starts meanwhile
// keeps it. It reports whether it deleted it.
func (db *DB) DeleteExpiredSpace(ctx context.Context, id string, now time.Time) (bool, error) {
	res, err := db.w.ExecContext(ctx, `DELETE FROM spaces s
		WHERE s.id = ? AND s.expires_at IS NOT NULL AND s.expires_at <= ? AND `+spaceIdle, id, now.UnixMilli())
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}
