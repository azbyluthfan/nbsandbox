// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/schedules"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
)

// Schedules: runs started at set times, as their creator
// (docs/use/schedules.md).

// scheduleBody is a schedule's settings in a request: all of them to
// create one, those that change to PATCH it.
type scheduleBody struct {
	Name        string          `json:"name"`
	Notebook    *string         `json:"notebook"`
	Function    *string         `json:"function"`
	Version     *int            `json:"version"`
	Parameters  json.RawMessage `json:"parameters"`
	Environment *string         `json:"environment"`
	Size        *string         `json:"size"`
	Cron        *string         `json:"cron"`
	TimeZone    *string         `json:"time_zone"`
}

func (b scheduleBody) request() schedules.Request {
	return schedules.Request{Notebook: b.Notebook, Function: b.Function, Version: b.Version, Parameters: b.Parameters,
		Environment: b.Environment, Size: b.Size, Cron: b.Cron, TimeZone: b.TimeZone}
}

// writeScheduleError maps the schedules' own errors, then the runs' and
// the spaces'.
func writeScheduleError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, schedules.ErrDisabled), errors.Is(err, schedules.ErrNotPaused):
		WriteError(w, http.StatusConflict, CodeConflict, err.Error())
	default:
		writeRunError(w, r, err)
	}
}

// withSchedules answers 409 when this server has no schedules service.
func (a *API) withSchedules(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if a.d.Schedules == nil {
			WriteError(w, http.StatusConflict, CodeConflict, schedules.ErrDisabled.Error())
			return
		}
		h(w, r)
	}
}

func (a *API) listSchedules(w http.ResponseWriter, r *http.Request) {
	list, err := a.d.Schedules.List(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": list})
}

func (a *API) createSchedule(w http.ResponseWriter, r *http.Request) {
	var body scheduleBody
	if err := decodeJSON(r, &body, false); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	if body.Name == "" {
		writeScheduleError(w, r, &spaces.InvalidError{Msg: "name is required"})
		return
	}
	v, err := a.d.Schedules.Create(context.WithoutCancel(r.Context()), user(r), r.PathValue("id"), body.Name, body.request())
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	audit.SetTarget(r.Context(), v.Name)
	audit.SetDetail(r.Context(), clip(scheduleDetail(v)))
	w.Header().Set("Location", "/v1/spaces/"+v.SpaceID+"/schedules/"+v.Name)
	WriteJSON(w, http.StatusCreated, v)
}

// scheduleDetail is a schedule's audit detail: what it runs and when.
func scheduleDetail(v schedules.View) string {
	what := "notebook " + v.Notebook
	if v.Function != "" {
		what = "function " + v.Function
		if v.Version > 0 {
			what += "@" + strconv.Itoa(v.Version)
		}
	}
	return what + "; cron " + v.Cron + " " + v.TimeZone
}

func (a *API) getSchedule(w http.ResponseWriter, r *http.Request) {
	v, err := a.d.Schedules.Get(r.Context(), user(r), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}

func (a *API) patchSchedule(w http.ResponseWriter, r *http.Request) {
	var body scheduleBody
	if err := decodeJSON(r, &body, false); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	if body.Name != "" && body.Name != r.PathValue("name") {
		writeScheduleError(w, r, &spaces.InvalidError{Msg: "a schedule's name can't change: create another and delete this one"})
		return
	}
	v, err := a.d.Schedules.Update(context.WithoutCancel(r.Context()), user(r), r.PathValue("id"), r.PathValue("name"), body.request())
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	audit.SetDetail(r.Context(), clip(scheduleDetail(v)))
	WriteJSON(w, http.StatusOK, v)
}

func (a *API) deleteSchedule(w http.ResponseWriter, r *http.Request) {
	if err := a.d.Schedules.Delete(r.Context(), user(r), r.PathValue("id"), r.PathValue("name")); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// pauseBody is a pause's optional reason.
type pauseBody struct {
	Reason string `json:"reason"`
}

func (a *API) pauseSchedule(w http.ResponseWriter, r *http.Request) {
	var body pauseBody
	if err := decodeJSON(r, &body, true); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	v, err := a.d.Schedules.Pause(r.Context(), user(r), r.PathValue("id"), r.PathValue("name"), body.Reason)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	if body.Reason != "" {
		audit.SetDetail(r.Context(), clip("reason "+body.Reason))
	}
	WriteJSON(w, http.StatusOK, v)
}

func (a *API) resumeSchedule(w http.ResponseWriter, r *http.Request) {
	v, err := a.d.Schedules.Resume(r.Context(), user(r), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, v)
}

// fireSchedule fires a schedule now: 201 with the fire, whatever its
// outcome (a run started, or why not).
func (a *API) fireSchedule(w http.ResponseWriter, r *http.Request) {
	// The fire is recorded even if the caller hangs up now.
	f, err := a.d.Schedules.Fire(context.WithoutCancel(r.Context()), user(r), r.PathValue("id"), r.PathValue("name"))
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	detail := "fire " + f.Outcome
	if f.RunID != "" {
		detail += "; run " + f.RunID
		w.Header().Set("Location", "/v1/spaces/"+r.PathValue("id")+"/runs/"+f.RunID)
	}
	audit.SetDetail(r.Context(), detail)
	WriteJSON(w, http.StatusCreated, f)
}

func (a *API) listScheduleFires(w http.ResponseWriter, r *http.Request) {
	cursor, limit, err := pageParams(r)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	list, next, err := a.d.Schedules.Fires(r.Context(), user(r), r.PathValue("id"), r.PathValue("name"), cursor, limit)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": list, "next_cursor": next})
}

// adminPauseSchedule pauses any owner's schedule, by its ID.
func (a *API) adminPauseSchedule(w http.ResponseWriter, r *http.Request) {
	var body pauseBody
	if err := decodeJSON(r, &body, true); err != nil {
		writeScheduleError(w, r, err)
		return
	}
	v, err := a.d.Schedules.AdminPause(r.Context(), user(r), r.PathValue("schedule_id"), body.Reason)
	if err != nil {
		writeScheduleError(w, r, err)
		return
	}
	audit.SetSpace(r.Context(), v.SpaceID)
	audit.SetDetail(r.Context(), clip("schedule "+v.Name+" of "+v.Creator+"; reason "+body.Reason))
	a.d.Logger.Info("schedule paused by an administrator", "schedule_id", v.ID, "space_id", v.SpaceID, "creator", v.Creator, "by", user(r))
	WriteJSON(w, http.StatusOK, v)
}

// requireValidScheduleID rejects a malformed {schedule_id} with 400.
func requireValidScheduleID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !spaces.ValidID(r.PathValue("schedule_id")) {
			WriteError(w, http.StatusBadRequest, CodeBadRequest, "schedule id must be a lowercase UUID")
			return
		}
		next.ServeHTTP(w, r)
	})
}
