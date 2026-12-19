// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/contract"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// ScheduleTarget is what a schedule runs (docs/project/plan-scheduled-runs.md,
// S1): a notebook of the space, or a published function (Version 0: the
// latest), with its parameters, environment and size.
type ScheduleTarget struct {
	Notebook    string
	Function    string
	Version     int
	Parameters  json.RawMessage
	Environment string
	Size        string
}

// AccessError is a check of a schedule's access that failed
// (plan-scheduled-runs.md, S2): its creator lost the role it needs, or the
// space, the target, the environment or a binding of the creator's is gone.
// At a fire it pauses the schedule with Reason; when the schedule is saved,
// Err is answered as any request's error.
type AccessError struct {
	Reason string
	Err    error
}

func (e *AccessError) Error() string { return e.Reason }
func (e *AccessError) Unwrap() error { return e.Err }

// CheckScheduled checks that owner may run t in the space now, from
// nbsandbox's own records alone (a schedule fires without a token): their
// role (write for a notebook, read for a function), that the space, the
// notebook or function version and the environment exist, that the names
// the target reads are bound for owner, and that none of them takes a
// credential per run (nobody is there to give one). Then the parameters
// against the target's input contract, and the size. Access failures are *AccessError;
// it returns the parameters, normalized.
func (m *Manager) CheckScheduled(ctx context.Context, owner, spaceID string, t ScheduleTarget) (string, error) {
	if (t.Notebook == "") == (t.Function == "") {
		return "", &spaces.InvalidError{Msg: "a schedule runs either a notebook or a function"}
	}
	need, what := spaces.RoleWrite, "run notebooks"
	if t.Function != "" {
		need, what = spaces.RoleRead, "call functions"
	}
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, need); err != nil {
		return "", m.roleError(ctx, owner, spaceID, need, what, err)
	}
	params, err := NormalizeParameters(t.Parameters, m.cfg.MaxParameters)
	if err != nil {
		return "", err
	}
	// The size's scope is the caller's token's, when there is one (a
	// schedule being saved); at a fire, only that the size still exists.
	if _, err := m.chooseSize(ctx, t.Size); err != nil {
		return "", err
	}
	var sub submission
	if t.Function != "" {
		if sub, err = m.scheduledFunction(ctx, spaceID, t); err != nil {
			return "", err
		}
	} else {
		nb, err := m.d.Spaces.ReadNotebook(ctx, spaceID, t.Notebook)
		if err != nil {
			if _, ferr := m.d.DB.GetFile(ctx, spaceID, t.Notebook); errors.Is(ferr, store.ErrNotFound) {
				what := "notebook"
				if spaces.IsScript(t.Notebook) {
					what = "script"
				}
				return "", &AccessError{Reason: fmt.Sprintf("the %s %s no longer exists", what, t.Notebook), Err: err}
			}
			return "", err
		}
		c, err := resolveContract(nb, nil)
		if err != nil {
			return "", err
		}
		sub = submission{notebook: nb, outputSchema: c}
	}
	if err := sub.outputSchema.ValidateInput(json.RawMessage(params)); err != nil {
		return "", err
	}
	if err := m.scheduledData(ctx, owner, spaceID, t, sub); err != nil {
		return "", err
	}
	return params, nil
}

// roleError says why owner may not act in the space any more.
func (m *Manager) roleError(ctx context.Context, owner, spaceID string, need spaces.Role, what string, err error) error {
	var fe *spaces.ForbiddenError
	switch {
	case errors.As(err, &fe):
		return &AccessError{Reason: fmt.Sprintf("%s no longer has the %s role in the space, which they need to %s", owner, need, what) +
			m.groupsLapsed(ctx, owner), Err: err}
	case errors.Is(err, spaces.ErrNotFound):
		if _, serr := m.d.DB.SpaceOwner(ctx, spaceID); errors.Is(serr, store.ErrNotFound) {
			return &AccessError{Reason: "the space no longer exists", Err: err}
		}
		return &AccessError{Reason: fmt.Sprintf("%s is no longer a member of the space", owner) + m.groupsLapsed(ctx, owner), Err: err}
	}
	return err
}

// groupsLapsed explains a lost role that may come from owner's groups
// being too old for a check without a request ("" otherwise).
func (m *Manager) groupsLapsed(ctx context.Context, owner string) string {
	at, lapsed := m.d.Spaces.GroupsLapsed(ctx, owner)
	if !lapsed {
		return ""
	}
	return fmt.Sprintf(" (their groups were last seen %s, longer ago than auth.groups_max_age, %s: roles through groups count again after their next request)",
		at.UTC().Format(time.RFC3339), m.d.Spaces.Groups().MaxAgeOf())
}

// scheduledFunction is a function target's version, as Invoke reads it.
func (m *Manager) scheduledFunction(ctx context.Context, spaceID string, t ScheduleTarget) (submission, error) {
	if err := badName(t.Function); err != nil {
		return submission{}, err
	}
	fv, err := m.d.DB.GetFunctionVersion(ctx, spaceID, t.Function, t.Version)
	if errors.Is(err, store.ErrNotFound) {
		reason := fmt.Sprintf("the function %s no longer exists", t.Function)
		if t.Version > 0 {
			reason = fmt.Sprintf("version %d of the function %s no longer exists", t.Version, t.Function)
		}
		return submission{}, &AccessError{Reason: reason, Err: spaces.ErrNotFound}
	}
	if err != nil {
		return submission{}, err
	}
	c, err := contract.Compile(json.RawMessage(fv.ContractInput), json.RawMessage(fv.ContractOutput))
	if err != nil {
		return submission{}, err
	}
	var conns map[string]string
	if err := json.Unmarshal([]byte(connectionsJSON(fv.Connections)), &conns); err != nil {
		return submission{}, err
	}
	return submission{outputSchema: c.WithMode(fv.ContractMode, fv.ContractModeDeclared), function: t.Function, version: fv.Version,
		connections: conns}, nil
}

// scheduledData checks the environment and the names the target reads, as
// a submission would resolve them for owner, and that none takes a
// credential per run.
func (m *Manager) scheduledData(ctx context.Context, owner, spaceID string, t ScheduleTarget, sub submission) error {
	_, names, err := m.resolveData(ctx, owner, spaceID, SubmitRequest{Environment: t.Environment}, sub)
	var ie *spaces.InvalidError
	switch {
	case errors.As(err, &ie):
		return &AccessError{Reason: ie.Msg, Err: err}
	case errors.Is(err, connections.ErrUnavailable):
		return &AccessError{Reason: err.Error(), Err: &spaces.InvalidError{Msg: err.Error()}}
	case err != nil:
		return err
	}
	if m.d.Data == nil || len(names) == 0 {
		return nil
	}
	perRun, err := m.d.Data.PerRunNames(ctx, owner, names)
	if errors.Is(err, connections.ErrUnavailable) {
		return &AccessError{Reason: err.Error(), Err: &spaces.InvalidError{Msg: err.Error()}}
	}
	if err != nil {
		return err
	}
	if len(perRun) > 0 {
		msg := fmt.Sprintf("a schedule can't use a connection whose credential is supplied per run (credential: per_run): %s; "+
			"nobody is there to supply one when it fires", strings.Join(perRun, ", "))
		return &AccessError{Reason: msg, Err: &spaces.InvalidError{Msg: msg}}
	}
	return nil
}
