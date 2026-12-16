// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package grpcapi

import (
	"context"
	"strings"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/types/known/structpb"

	pb "github.com/azbyluthfan/nbsandbox/gen/nbsandbox/v1"
)

// The schedules over gRPC: the same rules and data as REST.
func TestSchedulesOverGRPC(t *testing.T) {
	ctx := context.Background()
	as := newServer(t)
	alice, bob, root := as("alice"), as("bob"), as("root")
	sp, err := alice.spaces.CreateSpace(ctx, connect.NewRequest(&pb.CreateSpaceRequest{Name: "sched"}))
	if err != nil {
		t.Fatal(err)
	}
	sid := sp.Msg.Id
	up := alice.spaces.UploadFiles(ctx)
	_ = up.Send(&pb.UploadFilesRequest{Part: &pb.UploadFilesRequest_Target{Target: &pb.UploadTarget{SpaceId: sid}}})
	_ = up.Send(&pb.UploadFilesRequest{Part: &pb.UploadFilesRequest_FileName{FileName: "nb.ipynb"}})
	_ = up.Send(&pb.UploadFilesRequest{Part: &pb.UploadFilesRequest_Data{Data: []byte(nbJSON)}})
	if _, err := up.CloseAndReceive(); err != nil {
		t.Fatal(err)
	}

	params, _ := structpb.NewValue(map[string]any{"n": 1})
	if _, err := alice.sched.CreateSchedule(ctx, connect.NewRequest(&pb.CreateScheduleRequest{SpaceId: sid, Name: "x", Notebook: "nb.ipynb",
		Cron: "*/2 * * * *"})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("every 2 minutes: %v", err)
	}
	created, err := alice.sched.CreateSchedule(ctx, connect.NewRequest(&pb.CreateScheduleRequest{SpaceId: sid, Name: "daily",
		Notebook: "nb.ipynb", Parameters: params, Cron: "0 8 * * *", TimeZone: "America/New_York"}))
	if err != nil || created.Msg.State != "on" || len(created.Msg.NextFires) != 5 || created.Msg.Creator != "alice" {
		t.Fatalf("create: %v %v", created, err)
	}
	if _, err := alice.sched.CreateSchedule(ctx, connect.NewRequest(&pb.CreateScheduleRequest{SpaceId: sid, Name: "daily",
		Notebook: "nb.ipynb", Cron: "0 8 * * *"})); code(err) != connect.CodeAlreadyExists {
		t.Fatalf("same name: %v", err)
	}
	if _, err := bob.sched.GetSchedule(ctx, connect.NewRequest(&pb.GetScheduleRequest{SpaceId: sid, Name: "daily"})); code(err) != connect.CodeNotFound {
		t.Fatalf("bob: %v", err)
	}
	cron := "30 7 * * 1-5"
	upd, err := alice.sched.UpdateSchedule(ctx, connect.NewRequest(&pb.UpdateScheduleRequest{SpaceId: sid, Name: "daily", Cron: &cron}))
	if err != nil || upd.Msg.Cron != cron || upd.Msg.TimeZone != "America/New_York" {
		t.Fatalf("update: %v %v", upd, err)
	}
	if l, err := alice.sched.ListSchedules(ctx, connect.NewRequest(&pb.ListSchedulesRequest{SpaceId: sid})); err != nil || len(l.Msg.Items) != 1 {
		t.Fatalf("list: %v %v", l, err)
	}

	f, err := alice.sched.FireSchedule(ctx, connect.NewRequest(&pb.FireScheduleRequest{SpaceId: sid, Name: "daily"}))
	if err != nil || f.Msg.Outcome != "started" || f.Msg.RunId == "" || !f.Msg.Manual {
		t.Fatalf("fire: %v %v", f, err)
	}
	var run *pb.Run
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		r, err := alice.runs.GetRun(ctx, connect.NewRequest(&pb.GetRunRequest{SpaceId: sid, RunId: f.Msg.RunId}))
		if err != nil {
			t.Fatal(err)
		}
		if run = r.Msg; run.FinishedAt != nil {
			break
		}
	}
	if run.Schedule.GetName() != "daily" || run.Schedule.GetId() != created.Msg.Id || !run.FireTime.AsTime().Equal(f.Msg.FireTime.AsTime()) {
		t.Fatalf("run: %v", run)
	}
	if l, err := alice.runs.ListRuns(ctx, connect.NewRequest(&pb.ListRunsRequest{SpaceId: sid, Schedule: "daily"})); err != nil || len(l.Msg.Items) != 1 {
		t.Fatalf("runs of the schedule: %v %v", l, err)
	}
	fires, err := alice.sched.ListScheduleFires(ctx, connect.NewRequest(&pb.ListScheduleFiresRequest{SpaceId: sid, Name: "daily"}))
	if err != nil || len(fires.Msg.Items) != 1 || fires.Msg.Items[0].RunId != run.Id {
		t.Fatalf("fires: %v %v", fires, err)
	}

	p, err := alice.sched.PauseSchedule(ctx, connect.NewRequest(&pb.PauseScheduleRequest{SpaceId: sid, Name: "daily", Reason: "test"}))
	if err != nil || p.Msg.State != "paused" || p.Msg.Paused.GetReason() != "test" || len(p.Msg.NextFires) != 0 {
		t.Fatalf("pause: %v %v", p, err)
	}
	if r, err := alice.sched.ResumeSchedule(ctx, connect.NewRequest(&pb.ResumeScheduleRequest{SpaceId: sid, Name: "daily"})); err != nil || r.Msg.State != "on" {
		t.Fatalf("resume: %v %v", r, err)
	}
	if _, err := alice.sched.ResumeSchedule(ctx, connect.NewRequest(&pb.ResumeScheduleRequest{SpaceId: sid, Name: "daily"})); code(err) != connect.CodeFailedPrecondition {
		t.Fatalf("resume twice: %v", err)
	}
	if _, err := alice.admin.AdminPauseSchedule(ctx, connect.NewRequest(&pb.AdminPauseScheduleRequest{ScheduleId: created.Msg.Id})); code(err) != connect.CodePermissionDenied {
		t.Fatalf("alice as admin: %v", err)
	}
	ap, err := root.admin.AdminPauseSchedule(ctx, connect.NewRequest(&pb.AdminPauseScheduleRequest{ScheduleId: created.Msg.Id, Reason: "left"}))
	if err != nil || ap.Msg.Paused.GetBy() != "root" {
		t.Fatalf("admin pause: %v %v", ap, err)
	}
	audit, err := root.admin.AdminListAudit(ctx, connect.NewRequest(&pb.AdminListAuditRequest{Limit: 100}))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range audit.Msg.Items {
		got = append(got, e.Action+":"+e.Target)
	}
	for _, want := range []string{"CreateSchedule:daily", "FireSchedule:daily", "PauseSchedule:daily", "AdminPauseSchedule:" + created.Msg.Id} {
		if !strings.Contains(strings.Join(got, " "), want) {
			t.Errorf("audit: no %s in %v", want, got)
		}
	}
	if _, err := alice.sched.DeleteSchedule(ctx, connect.NewRequest(&pb.DeleteScheduleRequest{SpaceId: sid, Name: "daily"})); err != nil {
		t.Fatal(err)
	}
}
