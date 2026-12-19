// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// ErrBadCursor means a pagination cursor could not be decoded.
var ErrBadCursor = errors.New("invalid cursor")

// GetSpace returns the space only if owner owns it. A space owned by someone
// else is reported as ErrNotFound, exactly like a missing one.
func (db *DB) GetSpace(ctx context.Context, owner, id string) (Space, error) {
	var sc spaceScan
	err := db.r.QueryRowContext(ctx,
		"SELECT "+spaceCols("")+" FROM spaces WHERE id = ? AND owner = ?", id, owner).Scan(sc.dest(false)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Space{}, ErrNotFound
	}
	if err != nil {
		return Space{}, err
	}
	return sc.space(), nil
}

// spaceCols are the columns spaceScan reads, each prefixed with p.
func spaceCols(p string) string {
	return p + "id, " + p + "owner, " + p + "name, " + p + "created_at, " + p + "updated_at, " + p + "expires_after, " + p + "expires_at, " + p + "image"
}

// spaceScan is one row of spaceCols (and the role, where asked for).
type spaceScan struct {
	sp                    Space
	created, updated, ttl int64
	expires               sql.NullInt64
}

func (sc *spaceScan) dest(withRole bool) []any {
	d := []any{&sc.sp.ID, &sc.sp.Owner, &sc.sp.Name, &sc.created, &sc.updated, &sc.ttl, &sc.expires, &sc.sp.Image}
	if withRole {
		d = append(d, &sc.sp.Role)
	}
	return d
}

func (sc *spaceScan) space() Space {
	sp := sc.sp
	sp.CreatedAt, sp.UpdatedAt = time.UnixMilli(sc.created), time.UnixMilli(sc.updated)
	sp.ExpiresAfter = time.Duration(sc.ttl) * time.Millisecond
	if sc.expires.Valid {
		sp.ExpiresAt = time.UnixMilli(sc.expires.Int64)
	}
	return sp
}

// Roles in a space, lowest first.
const (
	RoleRead  = "read"
	RoleWrite = "write"
	RoleOwner = "owner"
)

// Groups in shared spaces: a caller's role in a space is the highest of
// the space's creator (owner), their own grant and their groups' grants.
//
// roleOf is the SQL for the role of a caller (first ?) and the principals
// they act as, themselves and their groups (second ?, a text[]) in the space
// s; NULL without one.
const roleOf = `CASE WHEN s.owner = ? THEN 'owner' ELSE (SELECT m.role FROM space_members m
	WHERE m.space_id = s.id AND m.principal = ANY(?::text[])
	ORDER BY CASE m.role WHEN 'owner' THEN 3 WHEN 'write' THEN 2 ELSE 1 END DESC LIMIT 1) END`

// reaches is the SQL condition that the caller (first ?) or one of the
// principals (second ?) has a role in the space s.
const reaches = `(s.owner = ? OR s.id IN (SELECT space_id FROM space_members WHERE principal = ANY(?::text[])))`

// actsAs is caller with their groups: only group principals, so that a
// mistake elsewhere can't make a caller act as another caller.
func actsAs(caller string, groups []string) []string {
	out := make([]string, 0, len(groups)+1)
	out = append(out, caller)
	for _, g := range groups {
		if strings.HasPrefix(g, "group:") {
			out = append(out, g)
		}
	}
	return out
}

// SpaceAccess returns the space and the role in it of caller, with their
// groups (group principals); ErrNotFound if it is missing or they have no
// role (the two look the same).
func (db *DB) SpaceAccess(ctx context.Context, caller string, groups []string, id string) (Space, error) {
	var sc spaceScan
	as := actsAs(caller, groups)
	err := db.r.QueryRowContext(ctx, `
		SELECT x.* FROM (SELECT `+spaceCols("s.")+`, `+roleOf+` AS role FROM spaces s WHERE s.id = ?) x
		WHERE x.role IS NOT NULL`, caller, as, id).
		Scan(sc.dest(true)...)
	if errors.Is(err, sql.ErrNoRows) {
		return Space{}, ErrNotFound
	}
	if err != nil {
		return Space{}, err
	}
	return sc.space(), nil
}

// Member is a role a space grants.
type Member struct {
	Principal, Role, GrantedBy string
	GrantedAt                  time.Time
}

// SpaceMembers returns a space's grants, by principal (not its creator).
func (db *DB) SpaceMembers(ctx context.Context, id string) ([]Member, error) {
	rows, err := db.r.QueryContext(ctx,
		"SELECT principal, role, granted_by, granted_at FROM space_members WHERE space_id = ? ORDER BY principal", id)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Member
	for rows.Next() {
		var m Member
		var at int64
		if err := rows.Scan(&m.Principal, &m.Role, &m.GrantedBy, &at); err != nil {
			return nil, err
		}
		m.GrantedAt = time.UnixMilli(at)
		out = append(out, m)
	}
	return out, rows.Err()
}

// PutSpaceMember grants principal a role in a space, or changes it.
func (db *DB) PutSpaceMember(ctx context.Context, id string, m Member) error {
	_, err := db.w.ExecContext(ctx, `
		INSERT INTO space_members(space_id, principal, role, granted_by, granted_at) VALUES (?, ?, ?, ?, ?)
		ON CONFLICT (space_id, principal) DO UPDATE SET role = EXCLUDED.role, granted_by = EXCLUDED.granted_by, granted_at = EXCLUDED.granted_at`,
		id, m.Principal, m.Role, m.GrantedBy, m.GrantedAt.UnixMilli())
	return err
}

// DeleteSpaceMember revokes principal's role; ErrNotFound if it had none.
// Their bindings for the space's names go with it.
func (db *DB) DeleteSpaceMember(ctx context.Context, id, principal string) error {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, "DELETE FROM space_members WHERE space_id = ? AND principal = ?", id, principal)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM space_bindings WHERE space_id = ? AND principal = ?", id, principal); err != nil {
		return err
	}
	return tx.Commit()
}

// TransferSpace makes to (one of its owners) the space's creator and
// account; from, the creator until now, stays an owner. ErrNotFound if from
// is no longer its creator.
func (db *DB) TransferSpace(ctx context.Context, id, from, to string, now time.Time) error {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	res, err := tx.ExecContext(ctx, "UPDATE spaces SET owner = ?, updated_at = ? WHERE id = ? AND owner = ?", to, now.UnixMilli(), id, from)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	if _, err := tx.ExecContext(ctx, "DELETE FROM space_members WHERE space_id = ? AND principal = ?", id, to); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO space_members(space_id, principal, role, granted_by, granted_at) VALUES (?, ?, 'owner', ?, ?)
		ON CONFLICT (space_id, principal) DO UPDATE SET role = 'owner'`, id, from, from, now.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// SpacePage is one page of ListSpaces.
type SpacePage struct {
	Items      []Space
	NextCursor string // "" when there are no more
}

// ListSpaces returns the spaces caller has a role in, themselves or
// through one of their groups (role, if not "", only those where it is
// that role), newest first, with stable cursor paging; each with caller's
// role.
func (db *DB) ListSpaces(ctx context.Context, caller string, groups []string, role, cursor string, limit int) (SpacePage, error) {
	as := actsAs(caller, groups)
	q := `SELECT x.* FROM (SELECT ` + spaceCols("s.") + `, ` + roleOf + ` AS role
		FROM spaces s WHERE ` + reaches + `) x WHERE x.role IS NOT NULL`
	args := []any{caller, as, caller, as}
	if role != "" {
		q += " AND x.role = ?"
		args = append(args, role)
	}
	return db.spacePage(ctx, q, "x.", args, cursor, limit, true)
}

// ListAllSpaces is ListSpaces for an administrator: every owner's spaces,
// or one owner's when owner isn't "".
func (db *DB) ListAllSpaces(ctx context.Context, owner, cursor string, limit int) (SpacePage, error) {
	if owner == "" {
		return db.listSpaces(ctx, nil, cursor, limit)
	}
	return db.listSpaces(ctx, &owner, cursor, limit)
}

func (db *DB) listSpaces(ctx context.Context, owner *string, cursor string, limit int) (SpacePage, error) {
	q := "SELECT " + spaceCols("") + " FROM spaces WHERE TRUE"
	var args []any
	if owner != nil {
		q += " AND owner = ?"
		args = append(args, *owner)
	}
	return db.spacePage(ctx, q, "", args, cursor, limit, false)
}

// spacePage runs a space query (spaceCols, and the role if withRole; col
// prefixes them in conditions)
// newest first, from cursor.
func (db *DB) spacePage(ctx context.Context, q, col string, args []any, cursor string, limit int, withRole bool) (SpacePage, error) {
	if cursor != "" {
		at, id, err := decodeCursor(cursor)
		if err != nil {
			return SpacePage{}, err
		}
		q += " AND (" + col + "created_at < ? OR (" + col + "created_at = ? AND " + col + "id < ?))"
		args = append(args, at, at, id)
	}
	q += " ORDER BY " + col + "created_at DESC, " + col + "id DESC LIMIT ?"
	args = append(args, limit+1)

	rows, err := db.r.QueryContext(ctx, q, args...)
	if err != nil {
		return SpacePage{}, err
	}
	defer func() { _ = rows.Close() }()
	var page SpacePage
	for rows.Next() {
		var sc spaceScan
		if err := rows.Scan(sc.dest(withRole)...); err != nil {
			return SpacePage{}, err
		}
		page.Items = append(page.Items, sc.space())
	}
	if err := rows.Err(); err != nil {
		return SpacePage{}, err
	}
	if len(page.Items) > limit {
		last := page.Items[limit-1]
		page.Items = page.Items[:limit]
		page.NextCursor = encodeCursor(last.CreatedAt.UnixMilli(), last.ID)
	}
	return page, nil
}

// RenameSpace changes a space's name.
func (db *DB) RenameSpace(ctx context.Context, owner, id, name string, now time.Time) error {
	res, err := db.w.ExecContext(ctx,
		"UPDATE spaces SET name = ?, updated_at = ? WHERE id = ? AND owner = ?", name, now.UnixMilli(), id, owner)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// DeleteSpace removes the space and its run rows, unless a run is queued or
// running (ErrActiveRun). The check and the delete are one statement, so a
// run can't slip in between.
func (db *DB) DeleteSpace(ctx context.Context, owner, id string) error {
	res, err := db.w.ExecContext(ctx, `
		DELETE FROM spaces WHERE id = ? AND owner = ?
		AND NOT EXISTS (SELECT 1 FROM runs WHERE space_id = ? AND status IN ('queued', 'running'))`,
		id, owner, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 1 {
		return nil
	}
	if _, err := db.GetSpace(ctx, owner, id); err != nil {
		return err // ErrNotFound
	}
	return ErrActiveRun
}

// CountRuns returns how many runs a space has (any status).
func (db *DB) CountRuns(ctx context.Context, spaceID string) (int, error) {
	var n int
	err := db.r.QueryRowContext(ctx, "SELECT COUNT(*) FROM runs WHERE space_id = ?", spaceID).Scan(&n)
	return n, err
}

// SpaceIDs returns every space ID (for startup consistency checks).
func (db *DB) SpaceIDs(ctx context.Context) (map[string]bool, error) {
	rows, err := db.r.QueryContext(ctx, "SELECT id FROM spaces")
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := map[string]bool{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = true
	}
	return ids, rows.Err()
}

// Cursors are opaque to clients: base64url("<created_at ms>:<id>").
func encodeCursor(at int64, id string) string {
	return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(at, 10) + ":" + id))
}

func decodeCursor(c string) (int64, string, error) {
	b, err := base64.RawURLEncoding.DecodeString(c)
	if err != nil {
		return 0, "", ErrBadCursor
	}
	at, id, ok := strings.Cut(string(b), ":")
	if !ok || id == "" {
		return 0, "", ErrBadCursor
	}
	n, err := strconv.ParseInt(at, 10, 64)
	if err != nil {
		return 0, "", fmt.Errorf("%w: %v", ErrBadCursor, err) //nolint:errorlint // only ErrBadCursor is matched
	}
	return n, id, nil
}

// ErrSpaceLimit: the owner already has as many spaces as allowed.
var ErrSpaceLimit = errors.New("space limit reached")

// CreateSpaceCapped inserts a space unless its owner already has maxSpaces
// (0: no limit). Two creates for one owner at the same moment are
// serialised, so the cap holds.
func (db *DB) CreateSpaceCapped(ctx context.Context, sp Space, maxSpaces int) error {
	_, _, err := db.CreateSpaceWith(ctx, sp, maxSpaces, nil, nil)
	return err
}

// CreateSpaceWith inserts a space, the roles it grants (members), and an
// optional idempotency key, in one transaction, unless its owner already has
// maxSpaces (0: no limit). With a key seen within its window it inserts
// nothing and returns the space that key made (replay), or
// ErrIdempotencyMismatch for another body.
func (db *DB) CreateSpaceWith(ctx context.Context, sp Space, maxSpaces int, members []Member, idem *Idempotency) (string, bool, error) {
	id, replay, err := db.createSpace(ctx, sp, maxSpaces, members, idem)
	if idem != nil && uniqueViolation(err, "space_idempotency_pkey") {
		// The same key arrived twice at once and the other request won.
		return db.createSpace(ctx, sp, maxSpaces, members, idem)
	}
	return id, replay, err
}

func (db *DB) createSpace(ctx context.Context, sp Space, maxSpaces int, members []Member, idem *Idempotency) (string, bool, error) {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = tx.Rollback() }()
	if idem != nil {
		var hash, spaceID string
		var created int64
		err := tx.QueryRowContext(ctx, "SELECT body_hash, space_id, created_at FROM space_idempotency WHERE owner = ? AND key = ?",
			idem.Owner, idem.Key).Scan(&hash, &spaceID, &created)
		switch {
		case err == nil && time.UnixMilli(created).After(idem.Since):
			if hash != idem.BodyHash {
				return "", false, ErrIdempotencyMismatch
			}
			return spaceID, true, nil
		case err == nil: // expired: forget it
			if _, err := tx.ExecContext(ctx, "DELETE FROM space_idempotency WHERE owner = ? AND key = ?", idem.Owner, idem.Key); err != nil {
				return "", false, err
			}
		case !errors.Is(err, sql.ErrNoRows):
			return "", false, err
		}
	}
	if maxSpaces > 0 {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?, hashtext(?))", spaceCapLock, sp.Owner); err != nil {
			return "", false, err
		}
		var n int
		if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM spaces WHERE owner = ?", sp.Owner).Scan(&n); err != nil {
			return "", false, err
		}
		if n >= maxSpaces {
			return "", false, ErrSpaceLimit
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO spaces(id, owner, name, created_at, updated_at, expires_after, expires_at, image) VALUES (?, ?, ?, ?, ?, ?, ?, ?)",
		sp.ID, sp.Owner, sp.Name, sp.CreatedAt.UnixMilli(), sp.UpdatedAt.UnixMilli(), sp.ExpiresAfter.Milliseconds(), expiresAt(sp), sp.Image); err != nil {
		return "", false, err
	}
	for _, m := range members {
		if _, err := tx.ExecContext(ctx,
			"INSERT INTO space_members(space_id, principal, role, granted_by, granted_at) VALUES (?, ?, ?, ?, ?)",
			sp.ID, m.Principal, m.Role, m.GrantedBy, m.GrantedAt.UnixMilli()); err != nil {
			return "", false, err
		}
	}
	if idem != nil {
		if _, err := tx.ExecContext(ctx, "INSERT INTO space_idempotency(owner, key, body_hash, space_id, created_at) VALUES (?, ?, ?, ?, ?)",
			idem.Owner, idem.Key, idem.BodyHash, sp.ID, sp.CreatedAt.UnixMilli()); err != nil {
			return "", false, err
		}
	}
	return sp.ID, false, tx.Commit()
}

// spaceCapLock is the advisory lock class of CreateSpaceCapped (per owner).
const spaceCapLock = 7_310_004

// SpaceOwner returns who owns a space.
func (db *DB) SpaceOwner(ctx context.Context, id string) (string, error) {
	var owner string
	err := db.r.QueryRowContext(ctx, "SELECT owner FROM spaces WHERE id = ?", id).Scan(&owner)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return owner, err
}

// SetSpaceOwner gives a space to another owner (an administrator's action:
// a user removed from the identity provider, or an issuer change).
func (db *DB) SetSpaceOwner(ctx context.Context, id, owner string, now time.Time) error {
	res, err := db.w.ExecContext(ctx, "UPDATE spaces SET owner = ?, updated_at = ? WHERE id = ?", owner, now.UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	// The creator holds no grant of its own.
	_, err = db.w.ExecContext(ctx, "DELETE FROM space_members WHERE space_id = ? AND principal = ?", id, owner)
	return err
}

// SetSpaceImage changes a space's image (a catalog name; "" default).
func (db *DB) SetSpaceImage(ctx context.Context, id, image string, now time.Time) error {
	res, err := db.w.ExecContext(ctx, "UPDATE spaces SET image = ?, updated_at = ? WHERE id = ?", image, now.UnixMilli(), id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// SpaceImage returns a space's image (a catalog name; "" default).
func (db *DB) SpaceImage(ctx context.Context, id string) (string, error) {
	var image string
	err := db.r.QueryRowContext(ctx, "SELECT image FROM spaces WHERE id = ?", id).Scan(&image)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return image, err
}
