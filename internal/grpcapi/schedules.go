// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package grpcapi

import (
	"context"
	"errors"
	"strconv"

	"connectrpc.com/connect"

	pb "github.com/azbyluthfan/nbsandbox/gen/nbsandbox/v1"
	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/schedules"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
)

// The schedules (ScheduleService), as REST serves them.

// schedulesOn refuses a call when this server has no schedules service.
func (s *server) schedulesOn() error {
	if s.d.Schedules == nil {
		return connect.NewError(connect.CodeFailedPrecondition, schedules.ErrDisabled)
	}
	return nil
}

// schedErr maps the schedules' own errors, then the others.
func (s *server) schedErr(err error) error {
	if errors.Is(err, schedules.ErrDisabled) || errors.Is(err, schedules.ErrNotPaused) {
		return connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return s.toErr(err)
}

func (s *server) schedule(v schedules.View, err error) (*connect.Response[pb.Schedule], error) {
	if err != nil {
		return nil, s.schedErr(err)
	}
	out, err := conv(v, &pb.Schedule{})
	if err != nil {
		return nil, s.toErr(err)
	}
	return connect.NewResponse(out), nil
}

func (s *server) ListSchedules(ctx context.Context, req *connect.Request[pb.ListSchedulesRequest]) (*connect.Response[pb.ListSchedulesResponse], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	list, err := s.d.Schedules.List(ctx, owner(ctx), req.Msg.SpaceId)
	if err != nil {
		return nil, s.schedErr(err)
	}
	out, err := conv(map[string]any{"items": list}, &pb.ListSchedulesResponse{})
	if err != nil {
		return nil, s.toErr(err)
	}
	return connect.NewResponse(out), nil
}

func (s *server) CreateSchedule(ctx context.Context, req *connect.Request[pb.CreateScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	m := req.Msg
	if err := validIDs(m.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	if m.Name == "" {
		return nil, invalid("name is required")
	}
	params, err := rawJSON(m.Parameters)
	if err != nil {
		return nil, invalid("parameters: " + err.Error())
	}
	r := schedules.Request{Parameters: params, Environment: &m.Environment, Size: &m.Size, Cron: &m.Cron, TimeZone: &m.TimeZone}
	if m.Notebook != "" {
		r.Notebook = &m.Notebook
	}
	if m.Function != "" {
		r.Function = &m.Function
	}
	if m.Version != 0 {
		v := int(m.Version)
		r.Version = &v
	}
	v, err := s.d.Schedules.Create(context.WithoutCancel(ctx), owner(ctx), m.SpaceId, m.Name, r)
	if err == nil {
		audit.SetDetail(ctx, clip(scheduleDetail(v)))
	}
	return s.schedule(v, err)
}

// scheduleDetail is a schedule's audit detail, as REST writes it.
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

func (s *server) GetSchedule(ctx context.Context, req *connect.Request[pb.GetScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	return s.schedule(s.d.Schedules.Get(ctx, owner(ctx), req.Msg.SpaceId, req.Msg.Name))
}

func (s *server) UpdateSchedule(ctx context.Context, req *connect.Request[pb.UpdateScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	m := req.Msg
	if err := validIDs(m.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	params, err := rawJSON(m.Parameters)
	if err != nil {
		return nil, invalid("parameters: " + err.Error())
	}
	r := schedules.Request{Notebook: m.Notebook, Function: m.Function, Parameters: params, Environment: m.Environment,
		Size: m.Size, Cron: m.Cron, TimeZone: m.TimeZone}
	if m.Version != nil {
		v := int(*m.Version)
		r.Version = &v
	}
	v, err := s.d.Schedules.Update(context.WithoutCancel(ctx), owner(ctx), m.SpaceId, m.Name, r)
	if err == nil {
		audit.SetDetail(ctx, clip(scheduleDetail(v)))
	}
	return s.schedule(v, err)
}

func (s *server) DeleteSchedule(ctx context.Context, req *connect.Request[pb.DeleteScheduleRequest]) (*connect.Response[pb.DeleteScheduleResponse], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	if err := s.d.Schedules.Delete(ctx, owner(ctx), req.Msg.SpaceId, req.Msg.Name); err != nil {
		return nil, s.schedErr(err)
	}
	return connect.NewResponse(&pb.DeleteScheduleResponse{}), nil
}

func (s *server) PauseSchedule(ctx context.Context, req *connect.Request[pb.PauseScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	v, err := s.d.Schedules.Pause(ctx, owner(ctx), req.Msg.SpaceId, req.Msg.Name, req.Msg.Reason)
	if err == nil && req.Msg.Reason != "" {
		audit.SetDetail(ctx, clip("reason "+req.Msg.Reason))
	}
	return s.schedule(v, err)
}

func (s *server) ResumeSchedule(ctx context.Context, req *connect.Request[pb.ResumeScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	return s.schedule(s.d.Schedules.Resume(ctx, owner(ctx), req.Msg.SpaceId, req.Msg.Name))
}

func (s *server) FireSchedule(ctx context.Context, req *connect.Request[pb.FireScheduleRequest]) (*connect.Response[pb.ScheduleFire], error) {
	if err := validIDs(req.Msg.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	f, err := s.d.Schedules.Fire(context.WithoutCancel(ctx), owner(ctx), req.Msg.SpaceId, req.Msg.Name)
	if err != nil {
		return nil, s.schedErr(err)
	}
	detail := "fire " + f.Outcome
	if f.RunID != "" {
		detail += "; run " + f.RunID
	}
	audit.SetDetail(ctx, detail)
	out, err := conv(f, &pb.ScheduleFire{})
	if err != nil {
		return nil, s.toErr(err)
	}
	return connect.NewResponse(out), nil
}

func (s *server) ListScheduleFires(ctx context.Context, req *connect.Request[pb.ListScheduleFiresRequest]) (*connect.Response[pb.ListScheduleFiresResponse], error) {
	m := req.Msg
	if err := validIDs(m.SpaceId); err != nil {
		return nil, err
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	cursor, limit, err := page(m.Cursor, m.Limit)
	if err != nil {
		return nil, err
	}
	list, next, err := s.d.Schedules.Fires(ctx, owner(ctx), m.SpaceId, m.Name, cursor, limit)
	if err != nil {
		return nil, s.schedErr(err)
	}
	out, err := conv(map[string]any{"items": list, "next_cursor": next}, &pb.ListScheduleFiresResponse{})
	if err != nil {
		return nil, s.toErr(err)
	}
	return connect.NewResponse(out), nil
}

func (s *server) AdminPauseSchedule(ctx context.Context, req *connect.Request[pb.AdminPauseScheduleRequest]) (*connect.Response[pb.Schedule], error) {
	if !spaces.ValidID(req.Msg.ScheduleId) {
		return nil, invalid("schedule id must be a lowercase UUID")
	}
	if err := s.schedulesOn(); err != nil {
		return nil, err
	}
	v, err := s.d.Schedules.AdminPause(ctx, owner(ctx), req.Msg.ScheduleId, req.Msg.Reason)
	if err != nil {
		return nil, s.schedErr(err)
	}
	audit.SetSpace(ctx, v.SpaceID)
	audit.SetDetail(ctx, clip("schedule "+v.Name+" of "+v.Creator+"; reason "+req.Msg.Reason))
	s.d.Logger.Info("schedule paused by an administrator", "schedule_id", v.ID, "space_id", v.SpaceID, "creator", v.Creator, "by", owner(ctx))
	return s.schedule(v, nil)
}
