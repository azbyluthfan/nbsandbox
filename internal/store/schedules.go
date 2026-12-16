// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"time"
)

// Schedule is a row in schedules: runs started at set times, as Creator
// (docs/project/plan-scheduled-runs.md).
type Schedule struct {
	ID, SpaceID, Name, Creator string
	// The target: Notebook, or Function and Version (0: the latest at each
	// fire).
	Notebook, Function string
	Version            int
	ParametersJSON     string
	Environment, Size  string
	Cron, TimeZone     string
	Paused             bool
	PausedBy           string // a caller ID, or PausedBySystem
	PausedReason       string
	PausedAt           *time.Time
	NextFireAt         time.Time
	CreatedAt          time.Time
	UpdatedAt          time.Time
}

// PausedBySystem is PausedBy when nbsandbox paused a schedule itself (a
// check at a fire failed).
const PausedBySystem = "nbsandbox"

// Fire outcomes.
const (
	FirePending = "pending" // being submitted, or waiting for the space's write slot
	FireStarted = "started" // a run was started (RunID)
	FireSkipped = "skipped"
	FireRefused = "refused"
)

// Fire is a row in schedule_fires: one fire time of a schedule.
type Fire struct {
	ScheduleID string
	FireTime   time.Time
	Manual     bool   // fired now (POST …/fire), not by the clock
	FiredBy    string // who fired it now
	Outcome    string
	Reason     string
	RunID      string
	Attempts   int
	AttemptAt  time.Time // pending: when a node may next take it
	WaitUntil  time.Time // pending: how long it may wait for the space's write slot
	CreatedAt  time.Time
	DecidedAt  *time.Time
}

// Errors of schedules.
var (
	// ErrScheduleExists: the space already has a schedule with that name.
	ErrScheduleExists = errors.New("the space already has a schedule with that name")
	// ErrFireExists: the schedule already fired at that time.
	ErrFireExists = errors.New("the schedule already has a fire at that time")
)

// ScheduleLimitError: a space or a creator already has the most schedules
// allowed (schedules.max_per_space, max_per_creator).
type ScheduleLimitError struct {
	Space bool // the space's limit; otherwise the creator's
	Max   int
}

func (e *ScheduleLimitError) Error() string {
	if e.Space {
		return fmt.Sprintf("this space already has %d schedules, the most allowed (schedules.max_per_space); delete one first", e.Max)
	}
	return fmt.Sprintf("you already have %d schedules, the most allowed (schedules.max_per_creator); delete one first", e.Max)
}

// ScheduleLimits bound the schedules of a space and of a creator (0: none).
type ScheduleLimits struct{ PerSpace, PerCreator int }

const scheduleCols = "id, space_id, name, creator, notebook, function, version, parameters_json, environment, size, cron, time_zone, " +
	"paused, paused_by, paused_reason, paused_at, next_fire_at, created_at, updated_at"

func scanSchedule(s interface{ Scan(...any) error }) (Schedule, error) {
	var sc Schedule
	var pausedAt sql.NullInt64
	var next, created, updated int64
	err := s.Scan(&sc.ID, &sc.SpaceID, &sc.Name, &sc.Creator, &sc.Notebook, &sc.Function, &sc.Version, &sc.ParametersJSON,
		&sc.Environment, &sc.Size, &sc.Cron, &sc.TimeZone, &sc.Paused, &sc.PausedBy, &sc.PausedReason, &pausedAt,
		&next, &created, &updated)
	if err != nil {
		return Schedule{}, err
	}
	if pausedAt.Valid {
		t := time.UnixMilli(pausedAt.Int64)
		sc.PausedAt = &t
	}
	sc.NextFireAt, sc.CreatedAt, sc.UpdatedAt = time.UnixMilli(next), time.UnixMilli(created), time.UnixMilli(updated)
	return sc, nil
}

// scheduleLimitLock is the advisory lock class of CreateSchedule's counts
// (per space and per creator).
const scheduleLimitLock = 7_310_006

// CreateSchedule inserts a schedule, unless its space or its creator
// already has as many as lim allows. ErrScheduleExists if the space has one
// with its name.
func (db *DB) CreateSchedule(ctx context.Context, s Schedule, lim ScheduleLimits) error {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Two creates at once can't both take the last place (in a fixed order:
	// space, then creator).
	for _, key := range []string{"space:" + s.SpaceID, "creator:" + s.Creator} {
		if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock(?, hashtext(?))", scheduleLimitLock, key); err != nil {
			return err
		}
	}
	for _, c := range []struct {
		max   int
		space bool
		q     string
		arg   string
	}{
		{lim.PerSpace, true, "SELECT COUNT(*) FROM schedules WHERE space_id = ?", s.SpaceID},
		{lim.PerCreator, false, "SELECT COUNT(*) FROM schedules WHERE creator = ?", s.Creator},
	} {
		if c.max <= 0 {
			continue
		}
		var n int
		if err := tx.QueryRowContext(ctx, c.q, c.arg).Scan(&n); err != nil {
			return err
		}
		if n >= c.max {
			return &ScheduleLimitError{Space: c.space, Max: c.max}
		}
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO schedules(id, space_id, name, creator, notebook, function, version, parameters_json, environment, size,
		                      cron, time_zone, next_fire_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		s.ID, s.SpaceID, s.Name, s.Creator, s.Notebook, s.Function, s.Version, paramsOrEmpty(s.ParametersJSON), s.Environment, s.Size,
		s.Cron, s.TimeZone, s.NextFireAt.UnixMilli(), s.CreatedAt.UnixMilli(), s.CreatedAt.UnixMilli()); err != nil {
		if uniqueViolation(err, "") {
			return ErrScheduleExists
		}
		return err
	}
	return tx.Commit()
}

func paramsOrEmpty(p string) string {
	if p == "" {
		return "{}"
	}
	return p
}

// GetSchedule returns a space's schedule by name.
func (db *DB) GetSchedule(ctx context.Context, spaceID, name string) (Schedule, error) {
	s, err := scanSchedule(db.r.QueryRowContext(ctx, "SELECT "+scheduleCols+" FROM schedules WHERE space_id = ? AND name = ?", spaceID, name))
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	return s, err
}

// ScheduleByID returns a schedule regardless of space.
func (db *DB) ScheduleByID(ctx context.Context, id string) (Schedule, error) {
	s, err := scanSchedule(db.r.QueryRowContext(ctx, "SELECT "+scheduleCols+" FROM schedules WHERE id = ?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return Schedule{}, ErrNotFound
	}
	return s, err
}

// ListSchedules lists a space's schedules by name.
func (db *DB) ListSchedules(ctx context.Context, spaceID string) ([]Schedule, error) {
	rows, err := db.r.QueryContext(ctx, "SELECT "+scheduleCols+" FROM schedules WHERE space_id = ? ORDER BY name", spaceID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Schedule
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, rows.Err()
}

// ScheduleNames returns the names of the schedules with these IDs (those
// that still exist).
func (db *DB) ScheduleNames(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.r.QueryContext(ctx, "SELECT id, name FROM schedules WHERE id = ANY(?::text[])", ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		out[id] = name
	}
	return out, rows.Err()
}

// UpdateSchedule saves a schedule's target, parameters, environment, size,
// cron expression, time zone and next fire time.
func (db *DB) UpdateSchedule(ctx context.Context, s Schedule) error {
	res, err := db.w.ExecContext(ctx, `
		UPDATE schedules SET notebook = ?, function = ?, version = ?, parameters_json = ?, environment = ?, size = ?,
		                     cron = ?, time_zone = ?, next_fire_at = ?, updated_at = ?
		WHERE id = ?`,
		s.Notebook, s.Function, s.Version, paramsOrEmpty(s.ParametersJSON), s.Environment, s.Size,
		s.Cron, s.TimeZone, s.NextFireAt.UnixMilli(), s.UpdatedAt.UnixMilli(), s.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// PauseSchedule pauses a schedule that is on, recording who and why. It
// reports false if the schedule was already paused (its first pause and
// reason are kept).
func (db *DB) PauseSchedule(ctx context.Context, id, by, reason string, at time.Time) (bool, error) {
	res, err := db.w.ExecContext(ctx, `
		UPDATE schedules SET paused = true, paused_by = ?, paused_reason = ?, paused_at = ?, updated_at = ?
		WHERE id = ? AND NOT paused`, by, reason, at.UnixMilli(), at.UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := db.ScheduleByID(ctx, id); err != nil {
			return false, err
		}
	}
	return n == 1, nil
}

// ResumeSchedule turns a paused schedule on, firing next at next. It
// reports false if it was already on.
func (db *DB) ResumeSchedule(ctx context.Context, id string, next, at time.Time) (bool, error) {
	res, err := db.w.ExecContext(ctx, `
		UPDATE schedules SET paused = false, paused_by = '', paused_reason = '', paused_at = NULL, next_fire_at = ?, updated_at = ?
		WHERE id = ? AND paused`, next.UnixMilli(), at.UnixMilli(), id)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		if _, err := db.ScheduleByID(ctx, id); err != nil {
			return false, err
		}
	}
	return n == 1, nil
}

// DeleteSchedule removes a schedule and its fires; its runs stay.
func (db *DB) DeleteSchedule(ctx context.Context, spaceID, name string) error {
	res, err := db.w.ExecContext(ctx, "DELETE FROM schedules WHERE space_id = ? AND name = ?", spaceID, name)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

// ---- firing ----

const fireCols = "schedule_id, fire_time, manual, fired_by, outcome, reason, run_id, attempts, attempt_at, wait_until, created_at, decided_at"

func scanFire(s interface{ Scan(...any) error }) (Fire, error) {
	var f Fire
	var ft, attempt, wait, created int64
	var decided sql.NullInt64
	if err := s.Scan(&f.ScheduleID, &ft, &f.Manual, &f.FiredBy, &f.Outcome, &f.Reason, &f.RunID, &f.Attempts, &attempt, &wait,
		&created, &decided); err != nil {
		return Fire{}, err
	}
	f.FireTime, f.AttemptAt, f.WaitUntil, f.CreatedAt = time.UnixMilli(ft), time.UnixMilli(attempt), time.UnixMilli(wait), time.UnixMilli(created)
	if decided.Valid {
		t := time.UnixMilli(decided.Int64)
		f.DecidedAt = &t
	}
	return f, nil
}

func queryFires(ctx context.Context, q querier, query string, args ...any) ([]Fire, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []Fire
	for rows.Next() {
		f, err := scanFire(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// querier is a pool or a transaction.
type querier interface {
	QueryContext(ctx context.Context, q string, args ...any) (*sql.Rows, error)
}

// Due is what a due schedule does (DuePlan): the fires to record (pending
// ones are then submitted by the caller; the others are recorded decided)
// and its next fire time; or, with Pause, it is paused with that reason.
type Due struct {
	Fires []Fire
	Next  time.Time
	Pause string
}

// DuePlan decides what a due schedule does.
type DuePlan func(s Schedule) Due

// TakeDue takes up to limit schedules that are on and due at now, in one
// transaction that other nodes skip past (FOR UPDATE SKIP LOCKED): for each
// it records the fires plan gives and moves its next fire time forward. Two
// nodes never take the same fire time. It returns the pending fires it
// recorded, for the caller to submit after the commit, and the schedules
// it paused.
func (db *DB) TakeDue(ctx context.Context, now time.Time, limit int, plan DuePlan) ([]Fire, []Schedule, error) {
	tx, err := db.w.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "SELECT "+scheduleCols+` FROM schedules
		WHERE NOT paused AND next_fire_at <= ? ORDER BY next_fire_at LIMIT ? FOR UPDATE SKIP LOCKED`, now.UnixMilli(), limit)
	if err != nil {
		return nil, nil, err
	}
	var due []Schedule
	for rows.Next() {
		s, err := scanSchedule(rows)
		if err != nil {
			_ = rows.Close()
			return nil, nil, err
		}
		due = append(due, s)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return nil, nil, err
	}
	var pending []Fire
	var paused []Schedule
	for _, s := range due {
		d := plan(s)
		for _, f := range d.Fires {
			f.ScheduleID = s.ID
			inserted, err := insertFire(ctx, tx, f, now)
			if err != nil {
				return nil, nil, err
			}
			if inserted && f.Outcome == FirePending {
				pending = append(pending, f)
			}
		}
		if d.Pause != "" {
			if _, err := tx.ExecContext(ctx, `
				UPDATE schedules SET paused = true, paused_by = ?, paused_reason = ?, paused_at = ?, updated_at = ? WHERE id = ?`,
				PausedBySystem, d.Pause, now.UnixMilli(), now.UnixMilli(), s.ID); err != nil {
				return nil, nil, err
			}
			s.Paused, s.PausedBy, s.PausedReason = true, PausedBySystem, d.Pause
			paused = append(paused, s)
			continue
		}
		if _, err := tx.ExecContext(ctx, "UPDATE schedules SET next_fire_at = ? WHERE id = ?", d.Next.UnixMilli(), s.ID); err != nil {
			return nil, nil, err
		}
	}
	return pending, paused, tx.Commit()
}

type execer interface {
	ExecContext(ctx context.Context, q string, args ...any) (sql.Result, error)
}

// insertFire records f unless the schedule already has a fire at its time
// (then it reports false).
func insertFire(ctx context.Context, x execer, f Fire, now time.Time) (bool, error) {
	var decided any
	if f.Outcome != FirePending {
		decided = now.UnixMilli()
	}
	res, err := x.ExecContext(ctx, `
		INSERT INTO schedule_fires(schedule_id, fire_time, manual, fired_by, outcome, reason, run_id, attempts, attempt_at, wait_until,
		                           created_at, decided_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT DO NOTHING`,
		f.ScheduleID, f.FireTime.UnixMilli(), f.Manual, f.FiredBy, f.Outcome, f.Reason, f.RunID, f.Attempts,
		f.AttemptAt.UnixMilli(), f.WaitUntil.UnixMilli(), now.UnixMilli(), decided)
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// InsertFire records a fire (a fire now); ErrFireExists if the schedule
// already has one at its time.
func (db *DB) InsertFire(ctx context.Context, f Fire, now time.Time) error {
	ok, err := insertFire(ctx, db.w, f, now)
	if err == nil && !ok {
		return ErrFireExists
	}
	return err
}

// ClaimPending takes up to limit pending fires whose attempt time has come
// (a node died holding them, or they wait for the space's write slot): each
// is held by the caller until now+hold, when another node may take it.
func (db *DB) ClaimPending(ctx context.Context, now time.Time, hold time.Duration, limit int) ([]Fire, error) {
	return queryFires(ctx, db.w, `
		UPDATE schedule_fires f SET attempt_at = ?, attempts = f.attempts + 1
		FROM (SELECT schedule_id, fire_time FROM schedule_fires
		      WHERE outcome = 'pending' AND attempt_at <= ? ORDER BY attempt_at LIMIT ? FOR UPDATE SKIP LOCKED) d
		WHERE f.schedule_id = d.schedule_id AND f.fire_time = d.fire_time
		RETURNING f.schedule_id, f.fire_time, f.manual, f.fired_by, f.outcome, f.reason, f.run_id, f.attempts, f.attempt_at,
		          f.wait_until, f.created_at, f.decided_at`,
		now.Add(hold).UnixMilli(), now.UnixMilli(), limit)
}

// DecideFire records a pending fire's outcome. It reports false if the fire
// was no longer pending (another node decided it).
func (db *DB) DecideFire(ctx context.Context, scheduleID string, fireTime time.Time, outcome, reason, runID string, at time.Time) (bool, error) {
	res, err := db.w.ExecContext(ctx, `
		UPDATE schedule_fires SET outcome = ?, reason = ?, run_id = ?, decided_at = ?
		WHERE schedule_id = ? AND fire_time = ? AND outcome = 'pending'`,
		outcome, reason, runID, at.UnixMilli(), scheduleID, fireTime.UnixMilli())
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n == 1, nil
}

// RetryFire keeps a fire pending until attemptAt, saying why it waits.
func (db *DB) RetryFire(ctx context.Context, scheduleID string, fireTime, attemptAt time.Time, reason string) error {
	_, err := db.w.ExecContext(ctx, `
		UPDATE schedule_fires SET attempt_at = ?, reason = ? WHERE schedule_id = ? AND fire_time = ? AND outcome = 'pending'`,
		attemptAt.UnixMilli(), reason, scheduleID, fireTime.UnixMilli())
	return err
}

// GetFire returns one fire.
func (db *DB) GetFire(ctx context.Context, scheduleID string, fireTime time.Time) (Fire, error) {
	f, err := scanFire(db.r.QueryRowContext(ctx, "SELECT "+fireCols+" FROM schedule_fires WHERE schedule_id = ? AND fire_time = ?",
		scheduleID, fireTime.UnixMilli()))
	if errors.Is(err, sql.ErrNoRows) {
		return Fire{}, ErrNotFound
	}
	return f, err
}

// FirePage is one page of a schedule's fires.
type FirePage struct {
	Items      []Fire
	NextCursor string
}

// ListFires lists a schedule's fires, newest fire time first, with cursor
// paging.
func (db *DB) ListFires(ctx context.Context, scheduleID, cursor string, limit int) (FirePage, error) {
	q := "SELECT " + fireCols + " FROM schedule_fires WHERE schedule_id = ?"
	args := []any{scheduleID}
	if cursor != "" {
		before, err := strconv.ParseInt(cursor, 10, 64)
		if err != nil || before <= 0 {
			return FirePage{}, ErrBadCursor
		}
		q += " AND fire_time < ?"
		args = append(args, before)
	}
	q += " ORDER BY fire_time DESC LIMIT ?"
	args = append(args, limit+1)
	fires, err := queryFires(ctx, db.r, q, args...)
	if err != nil {
		return FirePage{}, err
	}
	page := FirePage{Items: fires}
	if len(fires) > limit {
		page.Items = fires[:limit]
		page.NextCursor = strconv.FormatInt(fires[limit-1].FireTime.UnixMilli(), 10)
	}
	return page, nil
}

// LastFires returns each schedule's latest fire, by schedule ID (none for
// a schedule that never fired).
func (db *DB) LastFires(ctx context.Context, scheduleIDs []string) (map[string]Fire, error) {
	out := map[string]Fire{}
	if len(scheduleIDs) == 0 {
		return out, nil
	}
	fires, err := queryFires(ctx, db.r, "SELECT DISTINCT ON (schedule_id) "+fireCols+
		" FROM schedule_fires WHERE schedule_id = ANY(?::text[]) ORDER BY schedule_id, fire_time DESC", scheduleIDs)
	if err != nil {
		return nil, err
	}
	for _, f := range fires {
		out[f.ScheduleID] = f
	}
	return out, nil
}

// ActiveScheduledRun returns a queued or running run the schedule started
// for another fire time than the one given, if there is one.
func (db *DB) ActiveScheduledRun(ctx context.Context, scheduleID string, except time.Time) (Run, bool, error) {
	runs, err := db.queryRuns(ctx, "SELECT "+runCols+` FROM runs
		WHERE schedule_id = ? AND status IN ('queued', 'running') AND fire_time <> ? ORDER BY created_at LIMIT 1`,
		scheduleID, except.UnixMilli())
	if err != nil || len(runs) == 0 {
		return Run{}, false, err
	}
	return runs[0], true, nil
}

// DeleteFiresBefore removes the decided fires decided before t (retention:
// as long as runs are kept).
func (db *DB) DeleteFiresBefore(ctx context.Context, t time.Time) (int64, error) {
	res, err := db.w.ExecContext(ctx, "DELETE FROM schedule_fires WHERE outcome <> 'pending' AND decided_at < ?", t.UnixMilli())
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func nullString(s string) any {
	if s == "" {
		return nil
	}
	return s
}

func nullTime(t *time.Time) any {
	if t == nil {
		return nil
	}
	return t.UnixMilli()
}

// RunStatuses returns each run's status, by ID (those that still exist).
func (db *DB) RunStatuses(ctx context.Context, ids []string) (map[string]string, error) {
	out := map[string]string{}
	if len(ids) == 0 {
		return out, nil
	}
	rows, err := db.r.QueryContext(ctx, "SELECT id, status FROM runs WHERE id = ANY(?::text[])", ids)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id, status string
		if err := rows.Scan(&id, &status); err != nil {
			return nil, err
		}
		out[id] = status
	}
	return out, rows.Err()
}
