// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package schedules

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/contract"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Firing (docs/project/plan-scheduled-runs.md, S3 and S4). Every poll, a
// node takes the schedules that are due in one transaction (other nodes
// skip past them), records a pending fire for each and moves its next
// fire time forward; after the commit it submits the run, as the
// schedule's creator, with an idempotency key of the schedule and the fire
// time, and records the run on the fire. A fire still pending after
// pendingHold (its node died between the two) is taken by any node and
// submitted again: the key makes that harmless.

// pendingHold is how long a node holds a pending fire it took before
// another may take it.
const pendingHold = time.Minute

// batch is how many schedules or pending fires one node takes at a time.
const batch = 50

// maxRecorded bounds the missed fire times recorded for one schedule after
// a long downtime (the most recent ones).
const maxRecorded = 1000

// Reasons a fire is skipped.
const (
	reasonDown   = "nbsandboxd was down at this time"
	reasonPaused = "the schedule was paused"
)

// Start fires schedules every poll until Stop (API nodes only).
func (s *Service) Start(ctx context.Context) {
	ctx, s.stop = context.WithCancel(context.WithoutCancel(ctx))
	s.running.Add(1)
	go func() {
		defer s.running.Done()
		t := time.NewTicker(s.cfg.Poll)
		defer t.Stop()
		for {
			s.Tick(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	s.d.Log.Info("schedules fire on this node", "poll", s.cfg.Poll, "min_interval", s.cfg.MinInterval)
}

// Stop stops firing and waits for the fire being submitted, if any.
func (s *Service) Stop() {
	if s.stop != nil {
		s.stop()
	}
	s.running.Wait()
}

// Tick fires what is due now: the schedules whose time has come, and the
// pending fires whose next attempt has (waiting for the space's write
// slot, or left by a node that went away).
func (s *Service) Tick(ctx context.Context) {
	for ctx.Err() == nil {
		now := s.d.Now()
		pending, paused, err := s.d.DB.TakeDue(ctx, now, batch, func(sc store.Schedule) store.Due { return s.plan(sc, now) })
		if err != nil {
			if ctx.Err() == nil {
				s.d.Log.Warn("schedules: take the due schedules", "error", err)
			}
			return
		}
		for _, sc := range paused {
			s.auditPause(ctx, sc, sc.PausedReason)
		}
		for _, f := range pending {
			s.process(ctx, f)
		}
		if len(pending)+len(paused) < batch {
			break
		}
	}
	for ctx.Err() == nil {
		claimed, err := s.d.DB.ClaimPending(ctx, s.d.Now(), pendingHold, batch)
		if err != nil {
			if ctx.Err() == nil {
				s.d.Log.Warn("schedules: take the pending fires", "error", err)
			}
			return
		}
		for _, f := range claimed {
			s.process(ctx, f)
		}
		if len(claimed) < batch {
			return
		}
	}
}

// window is how long after a fire time it may still start: a quarter of
// the interval to the next fire, at most an hour, and at least two polls
// (a fire found at the next poll isn't late).
func (s *Service) window(t, next time.Time) time.Duration {
	w := min(next.Sub(t)/4, time.Hour)
	return max(w, 2*s.cfg.Poll)
}

// plan decides what a due schedule does at now (S4): of the fire times
// that have come since its next fire time, the latest fires if it is
// within its window; the others, and the latest when it is too late, are
// recorded as skipped: nbsandbox was down. A schedule never runs a backlog.
func (s *Service) plan(sc store.Schedule, now time.Time) store.Due {
	spec, err := ParseSpec(sc.Cron, sc.TimeZone)
	if err != nil {
		return store.Due{Pause: "its cron expression or time zone can no longer be read: " + err.Error()}
	}
	var times []time.Time
	t := sc.NextFireAt
	for !t.IsZero() && !t.After(now) {
		times = append(times, t)
		if len(times) > maxRecorded {
			times = times[1:]
		}
		t = spec.Next(t)
	}
	next := t
	if next.IsZero() {
		return store.Due{Pause: "its cron expression has no fire time in the next five years"}
	}
	if len(times) == 0 { // not due after all
		return store.Due{Next: next}
	}
	latest := times[len(times)-1]
	window := s.window(latest, next)
	fires := make([]store.Fire, 0, len(times))
	for _, ft := range times[:len(times)-1] {
		fires = append(fires, store.Fire{FireTime: ft, Outcome: store.FireSkipped, Reason: reasonDown})
	}
	if now.Sub(latest) < window {
		fires = append(fires, store.Fire{FireTime: latest, Outcome: store.FirePending,
			AttemptAt: now.Add(pendingHold), WaitUntil: latest.Add(window), Attempts: 1})
	} else {
		fires = append(fires, store.Fire{FireTime: latest, Outcome: store.FireSkipped, Reason: reasonDown})
	}
	return store.Due{Fires: fires, Next: next}
}

// IdempotencyKey is the key a fire's run is submitted with.
func IdempotencyKey(scheduleID string, fireTime time.Time) string {
	return "schedule:" + scheduleID + ":" + fireTime.UTC().Format("2006-01-02T15:04:05.000Z")
}

// process submits a pending fire's run, or decides it was skipped or
// refused, or leaves it pending to try again (waiting for the space's
// write slot, or after an error).
func (s *Service) process(ctx context.Context, f store.Fire) {
	sc, err := s.d.DB.ScheduleByID(ctx, f.ScheduleID)
	if errors.Is(err, store.ErrNotFound) {
		return // deleted, its fires with it
	}
	if err != nil {
		s.d.Log.Warn("schedules: read a schedule", "schedule_id", f.ScheduleID, "error", err)
		return // still pending: taken again after pendingHold
	}
	log := s.d.Log.With("space_id", sc.SpaceID, "schedule", sc.Name, "fire_time", f.FireTime.UTC())
	if sc.Paused && !f.Manual {
		s.decide(ctx, sc, f, store.FireSkipped, reasonPaused, "")
		return
	}
	// S2: the creator may still do this, from nbsandbox's own records.
	t := target(sc)
	params, err := s.d.Runs.CheckScheduled(ctx, sc.Creator, sc.SpaceID, t)
	if err == nil {
		// S4: never two runs of a schedule at once.
		r, active, aerr := s.d.DB.ActiveScheduledRun(ctx, sc.ID, f.FireTime)
		switch {
		case aerr != nil:
			err = aerr
		case active:
			s.decide(ctx, sc, f, store.FireSkipped, s.stillActive(sc, r), "")
			return
		}
	}
	var v runs.View
	if err == nil {
		v, err = s.submit(ctx, sc, f, params)
	}
	var ae *runs.AccessError
	switch kind := classify(err); {
	case err == nil:
		s.decide(ctx, sc, f, store.FireStarted, "", v.ID)
		log.Info("schedule fired", "run_id", v.ID)
	case errors.As(err, &ae), kind == lostAccess:
		reason := err.Error()
		if ae != nil {
			reason = ae.Reason
		}
		s.systemPause(ctx, sc, reason)
		s.decide(ctx, sc, f, store.FireRefused, reason, "")
		log.Warn("schedule paused", "reason", reason)
	case kind == busy && sc.Notebook != "" && !f.Manual, kind == unavailable && !f.Manual, kind == unexpected && !f.Manual:
		s.retry(ctx, sc, f, kind, err)
	case kind == busy:
		s.decide(ctx, sc, f, store.FireSkipped, err.Error(), "")
	case kind == unexpected:
		log.Error("schedules: submit the run", "error", err)
		s.decide(ctx, sc, f, store.FireRefused, "nbsandbox could not start the run (an internal error; its log says more)", "")
	default: // refused: the schedule stays on, the next fire may succeed
		s.decide(ctx, sc, f, store.FireRefused, err.Error(), "")
	}
}

// submit starts the fire's run, as the schedule's creator.
func (s *Service) submit(ctx context.Context, sc store.Schedule, f store.Fire, params string) (runs.View, error) {
	key := IdempotencyKey(sc.ID, f.FireTime)
	fire := &runs.Fire{ScheduleID: sc.ID, Time: f.FireTime}
	if sc.Function != "" {
		v, _, err := s.d.Runs.Invoke(ctx, sc.Creator, sc.SpaceID, sc.Function, runs.InvokeRequest{Version: sc.Version,
			Parameters: []byte(params), IdempotencyKey: key, Environment: sc.Environment, Size: sc.Size, Fire: fire})
		return v, err
	}
	v, _, err := s.d.Runs.Submit(ctx, sc.Creator, sc.SpaceID, runs.SubmitRequest{Notebook: sc.Notebook,
		Parameters: []byte(params), IdempotencyKey: key, Environment: sc.Environment, Size: sc.Size, Fire: fire})
	return v, err
}

// stillActive says which run of the schedule is still going.
func (s *Service) stillActive(sc store.Schedule, r store.Run) string {
	when := "an earlier fire"
	if r.FireTime != nil {
		when = "the run of " + localTime(*r.FireTime, sc)
	}
	return fmt.Sprintf("%s was still %s (run %s)", when, r.Status, r.ID)
}

// localTime writes t as the schedule's time zone shows it.
func localTime(t time.Time, sc store.Schedule) string {
	loc, err := time.LoadLocation(sc.TimeZone)
	if err != nil {
		loc = time.UTC
	}
	return t.In(loc).Format("2006-01-02 15:04 MST")
}

// retry keeps a fire pending to try again in two polls, while its window
// lasts (until WaitUntil); after it, the fire is skipped (the space stayed
// busy) or refused.
func (s *Service) retry(ctx context.Context, sc store.Schedule, f store.Fire, kind errKind, err error) {
	now := s.d.Now()
	again := now.Add(2 * s.cfg.Poll)
	if again.After(f.WaitUntil) {
		switch kind {
		case busy:
			s.decide(ctx, sc, f, store.FireSkipped, "the space stayed busy until "+localTime(f.WaitUntil, sc)+": "+err.Error(), "")
		case unexpected:
			s.d.Log.Error("schedules: submit the run", "space_id", sc.SpaceID, "schedule", sc.Name, "error", err)
			s.decide(ctx, sc, f, store.FireRefused, "nbsandbox could not start the run (an internal error; its log says more)", "")
		default:
			s.decide(ctx, sc, f, store.FireRefused, err.Error(), "")
		}
		return
	}
	reason := "waiting: " + err.Error()
	if kind == unexpected {
		s.d.Log.Warn("schedules: submit the run; trying again", "space_id", sc.SpaceID, "schedule", sc.Name, "error", err)
		reason = "trying again after an internal error"
	}
	if rerr := s.d.DB.RetryFire(ctx, sc.ID, f.FireTime, again, reason); rerr != nil {
		s.d.Log.Warn("schedules: record a waiting fire", "error", rerr) // taken again after pendingHold
	}
}

// decide records a fire's outcome.
func (s *Service) decide(ctx context.Context, sc store.Schedule, f store.Fire, outcome, reason, runID string) {
	if _, err := s.d.DB.DecideFire(context.WithoutCancel(ctx), sc.ID, f.FireTime, outcome, reason, runID, s.d.Now()); err != nil {
		s.d.Log.Warn("schedules: record a fire", "space_id", sc.SpaceID, "schedule", sc.Name, "error", err)
	}
}

// systemPause pauses a schedule whose access check failed at a fire, and
// records it in the audit log.
func (s *Service) systemPause(ctx context.Context, sc store.Schedule, reason string) {
	paused, err := s.d.DB.PauseSchedule(context.WithoutCancel(ctx), sc.ID, store.PausedBySystem, reason, s.d.Now())
	if err != nil {
		s.d.Log.Warn("schedules: pause a schedule", "space_id", sc.SpaceID, "schedule", sc.Name, "error", err)
		return
	}
	if paused {
		s.auditPause(ctx, sc, reason)
	}
}

// auditPause records a pause nbsandbox made itself: the actor is
// "nbsandbox", via "scheduler".
func (s *Service) auditPause(ctx context.Context, sc store.Schedule, reason string) {
	actx := audit.WithNote(audit.WithVia(context.WithoutCancel(ctx), "scheduler"))
	audit.SetDetail(actx, "paused: "+reason)
	s.d.Audit.Record(actx, audit.Entry{Actor: store.PausedBySystem, Method: "system", Action: string(auth.OpPauseSchedule),
		SpaceID: sc.SpaceID, Target: sc.Name, Status: http.StatusOK})
}

// errKind is how a fire treats a submission's error.
type errKind int

const (
	refused     errKind = iota // the request's own problem: the fire is refused, the schedule stays on
	lostAccess                 // the creator can no longer do it: the schedule is paused
	busy                       // the space's write slot is held: a notebook fire waits
	unavailable                // no worker can take runs now: the fire waits
	unexpected                 // anything else (the database): the fire tries again
)

func classify(err error) errKind {
	var (
		ie  *spaces.InvalidError
		pe  *spaces.PathError
		le  *spaces.LimitError
		fe  *spaces.ForbiddenError
		ce  *contract.Error
		rl  *runs.LimitError
		de  *runs.DependencyError
		pf  *runs.PackagesFailedError
		sfe *runs.ErrSizeForbidden
		ae  *runs.AccessError
		ia  *images.UnavailableError
		ir  *images.RetiredError
		is  *images.ScopeError
		irq *images.RequirementsError
	)
	switch {
	case err == nil:
		return refused
	case errors.As(err, &ia): // being pulled: the fire waits, as for Docker
		return unavailable
	case errors.As(err, &ir), errors.As(err, &is), errors.As(err, &irq):
		return refused
	case errors.As(err, &ae), errors.As(err, &fe), errors.Is(err, spaces.ErrNotFound):
		return lostAccess
	case errors.Is(err, runs.ErrSpaceBusy):
		return busy
	case errors.Is(err, runs.ErrDockerUnavailable):
		return unavailable
	case errors.As(err, &ie), errors.As(err, &pe), errors.As(err, &le), errors.As(err, &ce), errors.As(err, &rl),
		errors.As(err, &de), errors.As(err, &pf), errors.As(err, &sfe),
		errors.Is(err, runs.ErrIdempotencyMismatch), errors.Is(err, runs.ErrPackagesBuilding), errors.Is(err, runs.ErrFunctionBusy):
		return refused
	}
	return unexpected
}

// Fire fires a schedule now, as a test (its creator): the same checks and
// rules as a fire at its time, except that it never waits for the space's
// write slot, and it fires even while the schedule is paused. It doesn't
// move the next fire time.
func (s *Service) Fire(ctx context.Context, caller, spaceID, name string) (FireView, error) {
	if !s.cfg.Enabled {
		return FireView{}, ErrDisabled
	}
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return FireView{}, err
	}
	if err := mayChange(caller, sc, "fire"); err != nil {
		return FireView{}, err
	}
	now := s.d.Now().Truncate(time.Millisecond)
	if now.Equal(now.Truncate(time.Minute)) {
		now = now.Add(time.Millisecond) // never a time the clock fires at
	}
	f := store.Fire{ScheduleID: sc.ID, FireTime: now, Manual: true, FiredBy: caller, Outcome: store.FirePending,
		AttemptAt: now.Add(pendingHold), WaitUntil: now, Attempts: 1}
	if err := s.d.DB.InsertFire(ctx, f, now); errors.Is(err, store.ErrFireExists) {
		return FireView{}, &spaces.InvalidError{Msg: "the schedule was fired at this very moment already; try again"}
	} else if err != nil {
		return FireView{}, err
	}
	s.process(ctx, f)
	got, err := s.d.DB.GetFire(ctx, sc.ID, f.FireTime)
	if err != nil {
		return FireView{}, err
	}
	statuses, err := s.d.DB.RunStatuses(ctx, []string{got.RunID})
	if err != nil {
		return FireView{}, err
	}
	return fireView(got, statuses), nil
}
