// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package grpcapi

import (
	"context"
	"testing"
	"time"

	"connectrpc.com/connect"
	"google.golang.org/protobuf/proto"

	pb "github.com/azbyluthfan/nbsandbox/gen/nbsandbox/v1"
)

// A space's expiry over gRPC: CreateSpace and UpdateSpace set it (owners),
// every view shows it, bad values are InvalidArgument.
func TestSpaceExpiryRPC(t *testing.T) {
	ctx := context.Background()
	as := newServer(t)
	alice, bob := as("alice"), as("bob")
	before := time.Now()
	sp, err := alice.spaces.CreateSpace(ctx, connect.NewRequest(&pb.CreateSpaceRequest{Name: "chat", ExpiresAfter: proto.String("24h")}))
	if err != nil || sp.Msg.ExpiresAfter != "24h" || sp.Msg.ExpiresAt == nil || sp.Msg.ExpiresAt.AsTime().Before(before.Add(24*time.Hour-time.Second)) {
		t.Fatalf("create: %v %v", sp, err)
	}
	sid := sp.Msg.Id
	plain, err := alice.spaces.CreateSpace(ctx, connect.NewRequest(&pb.CreateSpaceRequest{Name: "plain"}))
	if err != nil || plain.Msg.ExpiresAfter != "" || plain.Msg.ExpiresAt != nil {
		t.Fatalf("no expiry: %v %v", plain, err)
	}
	for _, bad := range []string{"30m", "9000h", "soon"} {
		if _, err := alice.spaces.CreateSpace(ctx, connect.NewRequest(&pb.CreateSpaceRequest{ExpiresAfter: proto.String(bad)})); code(err) != connect.CodeInvalidArgument {
			t.Errorf("expires_after %q: %v", bad, err)
		}
	}
	l, err := alice.spaces.ListSpaces(ctx, connect.NewRequest(&pb.ListSpacesRequest{}))
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range l.Msg.Items {
		if (s.Id == sid) != (s.ExpiresAfter == "24h") {
			t.Fatalf("listed %v", s)
		}
	}

	if _, err := alice.spaces.PutMember(ctx, connect.NewRequest(&pb.PutMemberRequest{SpaceId: sid, Principal: "bob", Role: "write"})); err != nil {
		t.Fatal(err)
	}
	if _, err := bob.spaces.UpdateSpace(ctx, connect.NewRequest(&pb.UpdateSpaceRequest{SpaceId: sid, ExpiresAfter: proto.String("0")})); code(err) != connect.CodePermissionDenied {
		t.Fatalf("a writer changes the expiry: %v", err)
	}
	got, err := alice.spaces.UpdateSpace(ctx, connect.NewRequest(&pb.UpdateSpaceRequest{SpaceId: sid, ExpiresAfter: proto.String("72h")}))
	if err != nil || got.Msg.ExpiresAfter != "72h" || got.Msg.Name != "chat" {
		t.Fatalf("change: %v %v", got, err)
	}
	got, err = alice.spaces.UpdateSpace(ctx, connect.NewRequest(&pb.UpdateSpaceRequest{SpaceId: sid, ExpiresAfter: proto.String("0")}))
	if err != nil || got.Msg.ExpiresAfter != "" || got.Msg.ExpiresAt != nil {
		t.Fatalf("remove: %v %v", got, err)
	}
	if _, err := alice.spaces.UpdateSpace(ctx, connect.NewRequest(&pb.UpdateSpaceRequest{SpaceId: sid})); code(err) != connect.CodeInvalidArgument {
		t.Fatalf("nothing to change: %v", err)
	}
}
