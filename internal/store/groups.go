// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

// CallerGroups returns caller's groups (group principals) as last seen on
// an authenticated request, and when; a zero time if never.
func (db *DB) CallerGroups(ctx context.Context, caller string) ([]string, time.Time, error) {
	var raw string
	var at int64
	err := db.r.QueryRowContext(ctx, "SELECT groups, seen_at FROM caller_groups WHERE caller = ?", caller).Scan(&raw, &at)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, time.Time{}, nil
	}
	if err != nil {
		return nil, time.Time{}, err
	}
	var groups []string
	if err := json.Unmarshal([]byte(raw), &groups); err != nil {
		return nil, time.Time{}, err
	}
	return groups, time.UnixMilli(at), nil
}

// PutCallerGroups records caller's groups, seen at at. An older sighting
// (another node's, written late) doesn't replace a newer one.
func (db *DB) PutCallerGroups(ctx context.Context, caller string, groups []string, at time.Time) error {
	if groups == nil {
		groups = []string{}
	}
	b, err := json.Marshal(groups)
	if err != nil {
		return err
	}
	_, err = db.w.ExecContext(ctx, `
		INSERT INTO caller_groups(caller, groups, seen_at) VALUES (?, ?, ?)
		ON CONFLICT (caller) DO UPDATE SET groups = EXCLUDED.groups, seen_at = EXCLUDED.seen_at
		WHERE caller_groups.seen_at <= EXCLUDED.seen_at`, caller, string(b), at.UnixMilli())
	return err
}
