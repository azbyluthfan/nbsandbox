// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

// Package schedules starts runs at set times (docs/project/plan-scheduled-runs.md):
// a space's schedules, each a notebook or a function with its parameters,
// a cron expression and a time zone, acting as the user who made it. API
// nodes fire them (fire.go): each fire time is recorded once, whatever the
// number of nodes, with what happened.
package schedules

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Config are the schedules settings (schedules.*).
type Config struct {
	// Enabled: schedules fire, and can be created, changed, resumed and
	// fired now. Off, they can still be listed, paused and deleted.
	Enabled bool
	// MinInterval is the shortest time allowed between two fires (default 5m).
	MinInterval time.Duration
	// MaxPerSpace and MaxPerCreator bound the schedules of a space and of a
	// creator (0: no limit).
	MaxPerSpace, MaxPerCreator int
	// Poll is how often a node looks for due schedules (default 15s); a
	// fire waiting for the space's write slot retries every two polls.
	Poll time.Duration
}

// Runner starts the runs (runs.Manager).
type Runner interface {
	CheckScheduled(ctx context.Context, owner, spaceID string, t runs.ScheduleTarget) (string, error)
	Submit(ctx context.Context, owner, spaceID string, req runs.SubmitRequest) (runs.View, bool, error)
	Invoke(ctx context.Context, owner, spaceID, name string, req runs.InvokeRequest) (runs.View, bool, error)
}

// Deps are the service's collaborators.
type Deps struct {
	DB     *store.DB
	Spaces *spaces.Service
	Runs   Runner
	// Audit records the pauses nbsandbox makes itself (nil: none).
	Audit *audit.Recorder
	Log   *slog.Logger
	Now   func() time.Time
}

// Service manages schedules and fires them.
type Service struct {
	cfg Config
	d   Deps

	stop    context.CancelFunc
	running sync.WaitGroup
}

// New returns the service. Call Start on API nodes to fire schedules.
func New(cfg Config, d Deps) *Service {
	if cfg.MinInterval == 0 {
		cfg.MinInterval = 5 * time.Minute
	}
	if cfg.Poll == 0 {
		cfg.Poll = 15 * time.Second
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.New(slog.DiscardHandler)
	}
	return &Service{cfg: cfg, d: d}
}

// Errors the API maps to status codes.
var (
	// ErrDisabled: schedules are off on this nbsandbox (409).
	ErrDisabled = errors.New("schedules are off on this nbsandbox (schedules.enabled)")
	// ErrNotPaused: resuming a schedule that is on (409).
	ErrNotPaused = errors.New("the schedule is not paused")
)

// MaxPauseReason bounds the reason a caller may give for a pause.
const MaxPauseReason = 500

// UpcomingFires is how many next fire times a schedule's view lists.
const UpcomingFires = 5

// View is a schedule as the API shows it.
type View struct {
	ID      string `json:"id"`
	SpaceID string `json:"space_id"`
	Name    string `json:"name"`
	// Creator is who made it: its runs act as them.
	Creator string `json:"creator"`
	// The target: a notebook, or a function (version 0: the latest at
	// each fire).
	Notebook    string          `json:"notebook,omitempty"`
	Function    string          `json:"function,omitempty"`
	Version     int             `json:"version,omitempty"`
	Parameters  json.RawMessage `json:"parameters"`
	Environment string          `json:"environment,omitempty"`
	Size        string          `json:"size,omitempty"`
	Cron        string          `json:"cron"`
	TimeZone    string          `json:"time_zone"`
	// State is "on" or "paused"; Paused says who paused it, when and why
	// ("nbsandbox" when a check at a fire failed).
	State  string     `json:"state"`
	Paused *PauseView `json:"paused,omitempty"`
	// NextFires are its next fire times (none while paused).
	NextFires []time.Time `json:"next_fires"`
	// LastFire is its latest fire, with its run's status.
	LastFire  *FireView `json:"last_fire,omitempty"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
}

// PauseView is who paused a schedule, when and why.
type PauseView struct {
	By     string    `json:"by"`
	Reason string    `json:"reason,omitempty"`
	At     time.Time `json:"at"`
}

// FireView is one fire of a schedule.
type FireView struct {
	FireTime time.Time `json:"fire_time"`
	// Manual: fired now (POST …/fire) by FiredBy, not by the clock.
	Manual  bool   `json:"manual,omitempty"`
	FiredBy string `json:"fired_by,omitempty"`
	// Outcome is pending (being submitted, or waiting for the space's
	// write slot), started (RunID), skipped or refused (Reason says why).
	Outcome   string     `json:"outcome"`
	Reason    string     `json:"reason,omitempty"`
	RunID     string     `json:"run_id,omitempty"`
	RunStatus string     `json:"run_status,omitempty"` // the run's status now ("" once it was deleted)
	DecidedAt *time.Time `json:"decided_at,omitempty"`
}

// States.
const (
	StateOn     = "on"
	StatePaused = "paused"
)

func fireView(f store.Fire, statuses map[string]string) FireView {
	v := FireView{FireTime: f.FireTime.UTC(), Manual: f.Manual, FiredBy: f.FiredBy, Outcome: f.Outcome, Reason: f.Reason,
		RunID: f.RunID, RunStatus: statuses[f.RunID]}
	if f.DecidedAt != nil {
		t := f.DecidedAt.UTC()
		v.DecidedAt = &t
	}
	return v
}

// views turns schedules into views, with their next and last fires.
func (s *Service) views(ctx context.Context, list []store.Schedule) ([]View, error) {
	ids := make([]string, 0, len(list))
	for _, sc := range list {
		ids = append(ids, sc.ID)
	}
	last, err := s.d.DB.LastFires(ctx, ids)
	if err != nil {
		return nil, err
	}
	var runIDs []string
	for _, f := range last {
		if f.RunID != "" {
			runIDs = append(runIDs, f.RunID)
		}
	}
	statuses, err := s.d.DB.RunStatuses(ctx, runIDs)
	if err != nil {
		return nil, err
	}
	out := make([]View, 0, len(list))
	for _, sc := range list {
		v := View{ID: sc.ID, SpaceID: sc.SpaceID, Name: sc.Name, Creator: sc.Creator, Notebook: sc.Notebook, Function: sc.Function,
			Version: sc.Version, Parameters: json.RawMessage(sc.ParametersJSON), Environment: sc.Environment, Size: sc.Size,
			Cron: sc.Cron, TimeZone: sc.TimeZone, State: StateOn, NextFires: []time.Time{},
			CreatedAt: sc.CreatedAt.UTC(), UpdatedAt: sc.UpdatedAt.UTC()}
		if sc.Paused {
			v.State = StatePaused
			v.Paused = &PauseView{By: sc.PausedBy, Reason: sc.PausedReason}
			if sc.PausedAt != nil {
				v.Paused.At = sc.PausedAt.UTC()
			}
		} else if spec, err := ParseSpec(sc.Cron, sc.TimeZone); err == nil {
			for _, t := range spec.Upcoming(sc.NextFireAt, UpcomingFires) {
				v.NextFires = append(v.NextFires, t.UTC())
			}
		}
		if f, ok := last[sc.ID]; ok {
			fv := fireView(f, statuses)
			v.LastFire = &fv
		}
		out = append(out, v)
	}
	return out, nil
}

func (s *Service) view(ctx context.Context, sc store.Schedule) (View, error) {
	vs, err := s.views(ctx, []store.Schedule{sc})
	if err != nil {
		return View{}, err
	}
	return vs[0], nil
}

// List returns a space's schedules, by name (any role).
func (s *Service) List(ctx context.Context, caller, spaceID string) ([]View, error) {
	if err := s.d.Spaces.Allowed(ctx, caller, spaceID, spaces.RoleRead); err != nil {
		return nil, err
	}
	list, err := s.d.DB.ListSchedules(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	return s.views(ctx, list)
}

// Get returns one schedule (any role).
func (s *Service) Get(ctx context.Context, caller, spaceID, name string) (View, error) {
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return View{}, err
	}
	return s.view(ctx, sc)
}

// find reads a schedule the caller may see.
func (s *Service) find(ctx context.Context, caller, spaceID, name string) (store.Schedule, error) {
	if err := badName(name); err != nil {
		return store.Schedule{}, err
	}
	if err := s.d.Spaces.Allowed(ctx, caller, spaceID, spaces.RoleRead); err != nil {
		return store.Schedule{}, err
	}
	sc, err := s.d.DB.GetSchedule(ctx, spaceID, name)
	if errors.Is(err, store.ErrNotFound) {
		return store.Schedule{}, spaces.ErrNotFound
	}
	return sc, err
}

func badName(name string) error {
	if !spaces.ValidFunctionName(name) {
		return &spaces.InvalidError{Msg: "schedule names are 1-63 lowercase letters, digits, - and _, starting with a letter or digit"}
	}
	return nil
}

// Request is a schedule's settings, as created or changed: the target (a
// notebook, or a function and an optional version), parameters,
// environment, size, cron expression and time zone. In a change (PATCH),
// nil fields keep their value; naming a notebook or a function replaces
// the target.
type Request struct {
	Notebook    *string
	Function    *string
	Version     *int
	Parameters  json.RawMessage
	Environment *string
	Size        *string
	Cron        *string
	TimeZone    *string
}

// apply sets the request's fields on sc.
func (r Request) apply(sc *store.Schedule) error {
	switch {
	case r.Notebook != nil && r.Function != nil:
		return &spaces.InvalidError{Msg: "a schedule runs a notebook or a function, not both"}
	case r.Notebook != nil:
		sc.Notebook, sc.Function, sc.Version = *r.Notebook, "", 0
	case r.Function != nil:
		sc.Notebook, sc.Function, sc.Version = "", *r.Function, 0
	}
	if r.Version != nil {
		if sc.Function == "" {
			return &spaces.InvalidError{Msg: "version is for a function: a notebook runs as it is at each fire"}
		}
		if *r.Version < 0 {
			return &spaces.InvalidError{Msg: "version must be a positive whole number (0 or none: the latest at each fire)"}
		}
		sc.Version = *r.Version
	}
	if r.Parameters != nil {
		sc.ParametersJSON = string(r.Parameters)
	}
	for _, f := range []struct {
		from *string
		to   *string
	}{{r.Environment, &sc.Environment}, {r.Size, &sc.Size}, {r.Cron, &sc.Cron}, {r.TimeZone, &sc.TimeZone}} {
		if f.from != nil {
			*f.to = *f.from
		}
	}
	if sc.TimeZone == "" {
		sc.TimeZone = "UTC"
	}
	return nil
}

func target(sc store.Schedule) runs.ScheduleTarget {
	return runs.ScheduleTarget{Notebook: sc.Notebook, Function: sc.Function, Version: sc.Version,
		Parameters: json.RawMessage(sc.ParametersJSON), Environment: sc.Environment, Size: sc.Size}
}

// spec reads a schedule's cron expression and time zone, and refuses one
// that fires closer together than min_interval, or never.
func (s *Service) spec(expr, zone string) (Spec, error) {
	if expr == "" {
		return Spec{}, &spaces.InvalidError{Msg: "cron is required: five fields, such as \"0 8 * * *\" (every day at 08:00)"}
	}
	sp, err := ParseSpec(expr, zone)
	if err != nil {
		return Spec{}, &spaces.InvalidError{Msg: err.Error()}
	}
	switch gap := sp.MinInterval(s.d.Now(), s.cfg.MinInterval); {
	case gap == 0:
		return Spec{}, &spaces.InvalidError{Msg: fmt.Sprintf("cron %q never fires", expr)}
	case gap < s.cfg.MinInterval:
		return Spec{}, &spaces.InvalidError{Msg: fmt.Sprintf("cron %q fires %s apart, closer than this nbsandbox allows (schedules.min_interval %s)",
			expr, shortDuration(gap), shortDuration(s.cfg.MinInterval))}
	}
	if sp.Next(s.d.Now()).IsZero() {
		return Spec{}, &spaces.InvalidError{Msg: fmt.Sprintf("cron %q has no fire time in the next five years", expr)}
	}
	return sp, nil
}

// shortDuration writes 5m rather than 5m0s, 1h rather than 1h0m0s.
func shortDuration(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = s[:len(s)-2]
	}
	if strings.HasSuffix(s, "h0m") {
		s = s[:len(s)-2]
	}
	return s
}

// Create saves a new schedule acting as caller, after the checks a fire
// makes (caller's role, the target, the environment, their bindings, no
// per-run credential) and the parameters against the target's contract.
func (s *Service) Create(ctx context.Context, caller, spaceID, name string, r Request) (View, error) {
	if !s.cfg.Enabled {
		return View{}, ErrDisabled
	}
	if err := badName(name); err != nil {
		return View{}, err
	}
	if err := s.d.Spaces.Allowed(ctx, caller, spaceID, spaces.RoleRead); err != nil {
		return View{}, err
	}
	now := s.d.Now()
	sc := store.Schedule{ID: spaces.NewID(), SpaceID: spaceID, Name: name, Creator: caller, CreatedAt: now, UpdatedAt: now}
	if r.Cron == nil {
		r.Cron = new(string)
	}
	if err := r.apply(&sc); err != nil {
		return View{}, err
	}
	sp, err := s.spec(sc.Cron, sc.TimeZone)
	if err != nil {
		return View{}, err
	}
	if sc.ParametersJSON, err = s.d.Runs.CheckScheduled(ctx, caller, spaceID, target(sc)); err != nil {
		return View{}, err
	}
	sc.NextFireAt = sp.Next(now)
	err = s.d.DB.CreateSchedule(ctx, sc, store.ScheduleLimits{PerSpace: s.cfg.MaxPerSpace, PerCreator: s.cfg.MaxPerCreator})
	var le *store.ScheduleLimitError
	switch {
	case errors.Is(err, store.ErrScheduleExists):
		return View{}, spaces.ErrExists
	case errors.As(err, &le):
		return View{}, &spaces.LimitError{Msg: le.Error()}
	case err != nil:
		return View{}, err
	}
	s.d.Log.Info("schedule created", "space_id", spaceID, "schedule", name, "creator", caller, "cron", sc.Cron, "time_zone", sc.TimeZone)
	return s.view(ctx, sc)
}

// mayChange refuses a caller other than the creator: a schedule's runs act
// as its creator, so only they change what it runs (or resume it, or fire
// it now).
func mayChange(caller string, sc store.Schedule, what string) error {
	if caller == sc.Creator {
		return nil
	}
	return &spaces.ForbiddenError{Need: spaces.RoleOwner, Msg: fmt.Sprintf(
		"only who created this schedule (%s) can %s it: its runs act as them. An owner of the space can pause or delete it", sc.Creator, what)}
}

// mayStop refuses a caller who is neither the creator nor an owner of the
// space (pause, delete).
func (s *Service) mayStop(ctx context.Context, caller string, sc store.Schedule, what string) error {
	if caller == sc.Creator {
		return nil
	}
	if err := s.d.Spaces.Allowed(ctx, caller, sc.SpaceID, spaces.RoleOwner); err != nil {
		var fe *spaces.ForbiddenError
		if errors.As(err, &fe) {
			return &spaces.ForbiddenError{Need: spaces.RoleOwner,
				Msg: fmt.Sprintf("only who created this schedule (%s), or an owner of the space, can %s it", sc.Creator, what)}
		}
		return err
	}
	return nil
}

// Update changes what a schedule runs, or when (its creator only). The
// checks of Create are made again.
func (s *Service) Update(ctx context.Context, caller, spaceID, name string, r Request) (View, error) {
	if !s.cfg.Enabled {
		return View{}, ErrDisabled
	}
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return View{}, err
	}
	if err := mayChange(caller, sc, "change"); err != nil {
		return View{}, err
	}
	before := sc
	if err := r.apply(&sc); err != nil {
		return View{}, err
	}
	sp, err := s.spec(sc.Cron, sc.TimeZone)
	if err != nil {
		return View{}, err
	}
	if sc.ParametersJSON, err = s.d.Runs.CheckScheduled(ctx, caller, spaceID, target(sc)); err != nil {
		return View{}, err
	}
	now := s.d.Now()
	if sc.Cron != before.Cron || sc.TimeZone != before.TimeZone {
		sc.NextFireAt = sp.Next(now) // from now: no fire for a time already past
	}
	sc.UpdatedAt = now
	if err := s.d.DB.UpdateSchedule(ctx, sc); errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	} else if err != nil {
		return View{}, err
	}
	return s.view(ctx, sc)
}

// Delete removes a schedule and its fires (its creator, or an owner of the
// space). Its runs stay.
func (s *Service) Delete(ctx context.Context, caller, spaceID, name string) error {
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return err
	}
	if err := s.mayStop(ctx, caller, sc, "delete"); err != nil {
		return err
	}
	if err := s.d.DB.DeleteSchedule(ctx, spaceID, name); errors.Is(err, store.ErrNotFound) {
		return spaces.ErrNotFound
	} else if err != nil {
		return err
	}
	s.d.Log.Info("schedule deleted", "space_id", spaceID, "schedule", name, "by", caller)
	return nil
}

// Pause stops a schedule from firing until it is resumed (its creator, or
// an owner of the space). Pausing a paused schedule changes nothing.
func (s *Service) Pause(ctx context.Context, caller, spaceID, name, reason string) (View, error) {
	if len(reason) > MaxPauseReason {
		return View{}, &spaces.InvalidError{Msg: fmt.Sprintf("reason is longer than %d bytes", MaxPauseReason)}
	}
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return View{}, err
	}
	if err := s.mayStop(ctx, caller, sc, "pause"); err != nil {
		return View{}, err
	}
	return s.pause(ctx, sc, caller, reason)
}

func (s *Service) pause(ctx context.Context, sc store.Schedule, by, reason string) (View, error) {
	if _, err := s.d.DB.PauseSchedule(ctx, sc.ID, by, reason, s.d.Now()); errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	} else if err != nil {
		return View{}, err
	}
	sc, err := s.d.DB.ScheduleByID(ctx, sc.ID)
	if errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	} else if err != nil {
		return View{}, err
	}
	return s.view(ctx, sc)
}

// AdminPause pauses any schedule, by ID (administrators: a creator
// offboarded at the identity provider, which nbsandbox can't see).
func (s *Service) AdminPause(ctx context.Context, admin, id, reason string) (View, error) {
	if len(reason) > MaxPauseReason {
		return View{}, &spaces.InvalidError{Msg: fmt.Sprintf("reason is longer than %d bytes", MaxPauseReason)}
	}
	sc, err := s.d.DB.ScheduleByID(ctx, id)
	if errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	} else if err != nil {
		return View{}, err
	}
	return s.pause(ctx, sc, admin, reason)
}

// Resume turns a paused schedule on (its creator), after the checks a
// fire makes: whatever paused it must have been fixed. It fires next at its
// next time from now; the times it missed while paused don't fire.
func (s *Service) Resume(ctx context.Context, caller, spaceID, name string) (View, error) {
	if !s.cfg.Enabled {
		return View{}, ErrDisabled
	}
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return View{}, err
	}
	if err := mayChange(caller, sc, "resume"); err != nil {
		return View{}, err
	}
	if !sc.Paused {
		return View{}, ErrNotPaused
	}
	sp, err := s.spec(sc.Cron, sc.TimeZone)
	if err != nil {
		return View{}, err
	}
	if _, err := s.d.Runs.CheckScheduled(ctx, caller, spaceID, target(sc)); err != nil {
		return View{}, err
	}
	now := s.d.Now()
	if _, err := s.d.DB.ResumeSchedule(ctx, sc.ID, sp.Next(now), now); err != nil {
		return View{}, err
	}
	if sc, err = s.d.DB.ScheduleByID(ctx, sc.ID); err != nil {
		return View{}, err
	}
	return s.view(ctx, sc)
}

// Fires lists a schedule's fires, newest first (any role).
func (s *Service) Fires(ctx context.Context, caller, spaceID, name, cursor string, limit int) ([]FireView, string, error) {
	sc, err := s.find(ctx, caller, spaceID, name)
	if err != nil {
		return nil, "", err
	}
	page, err := s.d.DB.ListFires(ctx, sc.ID, cursor, limit)
	if errors.Is(err, store.ErrBadCursor) {
		return nil, "", &spaces.InvalidError{Msg: "invalid cursor"}
	}
	if err != nil {
		return nil, "", err
	}
	var runIDs []string
	for _, f := range page.Items {
		if f.RunID != "" {
			runIDs = append(runIDs, f.RunID)
		}
	}
	statuses, err := s.d.DB.RunStatuses(ctx, runIDs)
	if err != nil {
		return nil, "", err
	}
	out := make([]FireView, 0, len(page.Items))
	for _, f := range page.Items {
		out = append(out, fireView(f, statuses))
	}
	return out, page.NextCursor, nil
}

// ScheduleID returns a schedule's ID, for filtering runs (any role).
func (s *Service) ScheduleID(ctx context.Context, caller, spaceID, name string) (string, error) {
	sc, err := s.find(ctx, caller, spaceID, name)
	return sc.ID, err
}
