// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// Shared spaces in the store: roles, listing with them, revoking, handing
// over (docs/project/plan-shared-spaces.md).
func TestSpaceMembers(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpaceFor(t, db, "s1", "alice")
	seedSpaceFor(t, db, "s2", "bob")
	now := time.Now()

	if sp, err := db.SpaceAccess(ctx, "alice", nil, "s1"); err != nil || sp.Role != RoleOwner || sp.Owner != "alice" {
		t.Fatalf("the creator: %+v %v", sp, err)
	}
	if _, err := db.SpaceAccess(ctx, "bob", nil, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no role: %v", err)
	}
	if err := db.PutSpaceMember(ctx, "s1", Member{Principal: "bob", Role: RoleRead, GrantedBy: "alice", GrantedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.PutSpaceMember(ctx, "s1", Member{Principal: "bob", Role: RoleWrite, GrantedBy: "alice", GrantedAt: now}); err != nil {
		t.Fatal(err) // a change, not a second row
	}
	if sp, err := db.SpaceAccess(ctx, "bob", nil, "s1"); err != nil || sp.Role != RoleWrite {
		t.Fatalf("bob's role: %+v %v", sp, err)
	}
	ms, err := db.SpaceMembers(ctx, "s1")
	if err != nil || len(ms) != 1 || ms[0].Principal != "bob" || ms[0].Role != RoleWrite || ms[0].GrantedBy != "alice" {
		t.Fatalf("members: %+v %v", ms, err)
	}

	// bob lists his own space and alice's, each with his role.
	page, err := db.ListSpaces(ctx, "bob", nil, "", "", 10)
	if err != nil || len(page.Items) != 2 {
		t.Fatalf("bob's spaces: %+v %v", page, err)
	}
	roles := map[string]string{}
	for _, sp := range page.Items {
		roles[sp.ID] = sp.Role
	}
	if roles["s1"] != RoleWrite || roles["s2"] != RoleOwner {
		t.Fatalf("roles: %v", roles)
	}
	if page, _ := db.ListSpaces(ctx, "bob", nil, RoleWrite, "", 10); len(page.Items) != 1 || page.Items[0].ID != "s1" {
		t.Fatalf("bob's spaces with write: %+v", page.Items)
	}
	if page, _ := db.ListSpaces(ctx, "bob", nil, "", "", 1); len(page.Items) != 1 || page.NextCursor == "" {
		t.Fatalf("paging: %+v", page)
	} else if next, err := db.ListSpaces(ctx, "bob", nil, "", page.NextCursor, 1); err != nil || len(next.Items) != 1 || next.Items[0].ID == page.Items[0].ID {
		t.Fatalf("the next page: %+v %v", next, err)
	}

	// Handing over: only from the creator; the creator stays an owner; the
	// new creator's grant goes.
	if err := db.TransferSpace(ctx, "s1", "bob", "bob", now); !errors.Is(err, ErrNotFound) {
		t.Fatalf("from someone not the creator: %v", err)
	}
	if err := db.TransferSpace(ctx, "s1", "alice", "bob", now); err != nil {
		t.Fatal(err)
	}
	if sp, _ := db.SpaceAccess(ctx, "bob", nil, "s1"); sp.Owner != "bob" || sp.Role != RoleOwner {
		t.Fatalf("after handing over, bob: %+v", sp)
	}
	if sp, _ := db.SpaceAccess(ctx, "alice", nil, "s1"); sp.Role != RoleOwner {
		t.Fatalf("after handing over, alice: %+v", sp)
	}
	if ms, _ := db.SpaceMembers(ctx, "s1"); len(ms) != 1 || ms[0].Principal != "alice" {
		t.Fatalf("members after handing over: %+v", ms)
	}

	// Revoking; an administrator's change of owner drops the new owner's grant.
	if err := db.DeleteSpaceMember(ctx, "s1", "alice"); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSpaceMember(ctx, "s1", "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("revoking twice: %v", err)
	}
	if _, err := db.SpaceAccess(ctx, "alice", nil, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after revoking: %v", err)
	}
	if err := db.PutSpaceMember(ctx, "s1", Member{Principal: "carol", Role: RoleRead, GrantedBy: "bob", GrantedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.SetSpaceOwner(ctx, "s1", "carol", now); err != nil {
		t.Fatal(err)
	}
	if ms, _ := db.SpaceMembers(ctx, "s1"); len(ms) != 0 {
		t.Fatalf("the new owner kept a grant: %+v", ms)
	}

	// Which names each member bound, never to what.
	if err := db.SetSpaceNames(ctx, "s1", SpaceNames{Default: "dev", Environments: []string{"dev"}, Names: map[string]string{"crm": "postgresql"}}); err != nil {
		t.Fatal(err)
	}
	if err := db.InsertConnection(ctx, newConnection("c1", "carol", "crm")); err != nil {
		t.Fatal(err)
	}
	if err := db.SetBindings(ctx, "s1", "carol", Bindings{"dev": {"crm": "c1"}}); err != nil {
		t.Fatal(err)
	}
	if b, err := db.BoundNames(ctx, "s1"); err != nil || len(b["carol"]["dev"]) != 1 || b["carol"]["dev"][0] != "crm" {
		t.Fatalf("bound names: %+v %v", b, err)
	}
	// Deleting the space takes its grants with it.
	if err := db.PutSpaceMember(ctx, "s1", Member{Principal: "dave", Role: RoleRead, GrantedBy: "carol", GrantedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.DeleteSpace(ctx, "carol", "s1"); err != nil {
		t.Fatal(err)
	}
	if ms, err := db.SpaceMembers(ctx, "s1"); err != nil || len(ms) != 0 {
		t.Fatalf("grants outlived the space: %+v %v", ms, err)
	}
}

// Groups: a caller's role is the highest of their own grant and their
// groups'; spaces reached through a group are listed; a caller ID never
// counts as one of the groups.
func TestSpaceGroupGrants(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpaceFor(t, db, "s1", "alice")
	seedSpaceFor(t, db, "s2", "alice")
	now := time.Now()
	put := func(sp, principal, role string) {
		t.Helper()
		if err := db.PutSpaceMember(ctx, sp, Member{Principal: principal, Role: role, GrantedBy: "alice", GrantedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	put("s1", "group:basic:analysts", RoleRead)
	put("s1", "group:kc:/eng", RoleWrite)
	analyst := []string{"group:basic:analysts"}
	if sp, err := db.SpaceAccess(ctx, "bob", analyst, "s1"); err != nil || sp.Role != RoleRead {
		t.Fatalf("through a group: %+v %v", sp, err)
	}
	if sp, err := db.SpaceAccess(ctx, "bob", []string{"group:basic:analysts", "group:kc:/eng"}, "s1"); err != nil || sp.Role != RoleWrite {
		t.Fatalf("the highest of two groups: %+v %v", sp, err)
	}
	put("s1", "bob", RoleOwner)
	if sp, _ := db.SpaceAccess(ctx, "bob", analyst, "s1"); sp.Role != RoleOwner {
		t.Fatalf("own grant above the group's: %+v", sp)
	}
	put("s1", "bob", RoleRead)
	put("s1", "group:basic:analysts", RoleWrite)
	if sp, _ := db.SpaceAccess(ctx, "bob", analyst, "s1"); sp.Role != RoleWrite {
		t.Fatalf("the group's above own grant: %+v", sp)
	}
	if err := db.DeleteSpaceMember(ctx, "s1", "bob"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.SpaceAccess(ctx, "bob", nil, "s1"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("without the group: %v", err)
	}
	if _, err := db.SpaceAccess(ctx, "bob", analyst, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a space the group has no role in: %v", err)
	}
	// Someone else's caller ID among the groups is ignored.
	put("s2", "carol", RoleOwner)
	if _, err := db.SpaceAccess(ctx, "bob", []string{"carol"}, "s2"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a caller ID as a group: %v", err)
	}

	page, err := db.ListSpaces(ctx, "bob", analyst, "", "", 10)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != "s1" || page.Items[0].Role != RoleWrite {
		t.Fatalf("bob's spaces through his group: %+v %v", page, err)
	}
	if page, _ := db.ListSpaces(ctx, "bob", analyst, RoleRead, "", 10); len(page.Items) != 0 {
		t.Fatalf("filtered by a role he hasn't: %+v", page.Items)
	}
	if page, _ := db.ListSpaces(ctx, "bob", nil, "", "", 10); len(page.Items) != 0 {
		t.Fatalf("without groups: %+v", page.Items)
	}
}

func TestCallerGroups(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	if g, at, err := db.CallerGroups(ctx, "bob"); err != nil || g != nil || !at.IsZero() {
		t.Fatalf("never seen: %v %v %v", g, at, err)
	}
	t1 := time.UnixMilli(time.Now().UnixMilli())
	if err := db.PutCallerGroups(ctx, "bob", []string{"group:basic:a"}, t1); err != nil {
		t.Fatal(err)
	}
	if err := db.PutCallerGroups(ctx, "bob", nil, t1.Add(-time.Second)); err != nil {
		t.Fatal(err) // older: ignored
	}
	if g, at, err := db.CallerGroups(ctx, "bob"); err != nil || len(g) != 1 || g[0] != "group:basic:a" || !at.Equal(t1) {
		t.Fatalf("seen: %v %v %v", g, at, err)
	}
	if err := db.PutCallerGroups(ctx, "bob", nil, t1.Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if g, at, _ := db.CallerGroups(ctx, "bob"); len(g) != 0 || !at.Equal(t1.Add(time.Second)) {
		t.Fatalf("left every group: %v %v", g, at)
	}
}
