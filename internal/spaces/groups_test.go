// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/store/storetest"
)

// groupEnv is a service taking groups from users.yaml and the provider
// "kc", with a clock for the groups' age.
func groupEnv(t *testing.T) (*Service, *auth.Groups, *time.Time) {
	t.Helper()
	db := storetest.Open(t)
	now := time.Now()
	g := &auth.Groups{Store: db, MaxAge: time.Hour, Now: func() time.Time { return now }}
	svc, err := New(Config{DataDir: t.TempDir(), MaxFile: 1 << 20, MaxSpace: 10 << 20, Groups: g,
		GroupProviders: []string{auth.BasicGroups, "kc"}}, db, blob.NewMemory(), slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return svc, g, &now
}

// as is a request's context: the caller with the groups their credentials
// said.
func as(caller string, groups ...string) context.Context {
	return auth.WithPrincipal(context.Background(), auth.TokenPrincipal(caller).WithGroups(groups...))
}

func TestGroupPrincipals(t *testing.T) {
	svc, _, _ := groupEnv(t)
	sp, err := svc.Create(as("alice"), "alice", "shared")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"group:basic:analysts", "group:kc:/eng/data", "group:kc:a:b", "group:kc:3f2a-0b"} {
		if _, err := svc.PutMember(as("alice"), "alice", sp.ID, p, RoleRead); err != nil {
			t.Errorf("%s: %v", p, err)
		}
	}
	var inv *InvalidError
	for _, p := range []string{"group:", "group:basic", "group:basic:", "group:entra:x", "group:basic:has space", "group:kc: padded",
		"group:Kc:x", "group:basic:" + string(make([]byte, 65))} {
		if _, err := svc.PutMember(as("alice"), "alice", sp.ID, p, RoleRead); !errors.As(err, &inv) {
			t.Errorf("%q: %v, want invalid", p, err)
		}
	}
	// A space's creator, its account, is always one caller.
	if _, err := svc.Transfer(as("alice"), "alice", sp.ID, "group:basic:analysts"); !errors.As(err, &inv) {
		t.Errorf("hand over to a group: %v", err)
	}
	if _, err := svc.AdminSetOwner(context.Background(), sp.ID, "group:basic:analysts"); !errors.As(err, &inv) {
		t.Errorf("an administrator gives the space to a group: %v", err)
	}
	ms, err := svc.Members(as("alice"), "alice", sp.ID)
	if err != nil || len(ms) != 5 || !ms[1].IsGroup() || ms[0].IsGroup() {
		t.Fatalf("members: %+v %v", ms, err)
	}
}

// A caller's role is the highest of their own and their groups'; the space
// keeps its creator, an owner by a grant of their own, whatever the groups.
func TestGroupRoles(t *testing.T) {
	svc, _, _ := groupEnv(t)
	alice := as("alice")
	sp, err := svc.Create(alice, "alice", "shared")
	if err != nil {
		t.Fatal(err)
	}
	bob := as("bob", "group:basic:analysts")
	if _, err := svc.Get(bob, "bob", sp.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("no grant: %v", err)
	}
	if _, err := svc.PutMember(alice, "alice", sp.ID, "group:basic:analysts", RoleRead); err != nil {
		t.Fatal(err)
	}
	role := func(ctx context.Context, caller string) Role {
		t.Helper()
		r, err := svc.RoleIn(ctx, caller, sp.ID)
		if errors.Is(err, ErrNotFound) {
			return ""
		}
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if r := role(bob, "bob"); r != RoleRead {
		t.Fatalf("through the group: %q", r)
	}
	if r := role(as("bob"), "bob"); r != "" {
		t.Fatalf("out of the group: %q", r)
	}
	if list, _, err := svc.List(bob, "bob", "", "", 10); err != nil || len(list) != 1 || list[0].Role != RoleRead {
		t.Fatalf("bob's spaces: %+v %v", list, err)
	}
	if _, err := svc.PutMember(alice, "alice", sp.ID, "bob", RoleWrite); err != nil {
		t.Fatal(err)
	}
	if r := role(bob, "bob"); r != RoleWrite {
		t.Fatalf("own grant above the group's: %q", r)
	}
	if _, err := svc.PutMember(alice, "alice", sp.ID, "group:kc:/eng", RoleOwner); err != nil {
		t.Fatal(err)
	}
	both := as("bob", "group:basic:analysts", "group:kc:/eng")
	if r := role(both, "bob"); r != RoleOwner {
		t.Fatalf("the highest of all: %q", r)
	}
	// An owner through a group manages members, but isn't one by a grant
	// of their own: the space can't be handed over to them.
	if _, err := svc.PutMember(both, "bob", sp.ID, "carol", RoleRead); err != nil {
		t.Fatalf("an owner through a group grants: %v", err)
	}
	var inv *InvalidError
	if _, err := svc.Transfer(alice, "alice", sp.ID, "bob"); !errors.As(err, &inv) {
		t.Fatalf("hand over to an owner through a group: %v", err)
	}
	// Revoking the group: bob keeps his own grant.
	if err := svc.RemoveMember(both, "bob", sp.ID, "group:kc:/eng"); err != nil {
		t.Fatal(err)
	}
	if r := role(both, "bob"); r != RoleWrite {
		t.Fatalf("after revoking the group: %q", r)
	}
	// The creator is never removed, so the space keeps an owner of its own.
	if err := svc.RemoveMember(alice, "alice", sp.ID, "alice"); err == nil {
		t.Fatal("the creator was removed")
	}
}

// Checks without a request use the groups last seen, within the maximum
// age; then roles through groups lapse until the caller's next request.
func TestGroupsWithoutRequest(t *testing.T) {
	svc, g, now := groupEnv(t)
	alice := as("alice")
	sp, err := svc.Create(alice, "alice", "shared")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.PutMember(alice, "alice", sp.ID, "group:basic:analysts", RoleWrite); err != nil {
		t.Fatal(err)
	}
	background := context.Background()
	if err := svc.Allowed(background, "bob", sp.ID, RoleWrite); !errors.Is(err, ErrNotFound) {
		t.Fatalf("never seen: %v", err)
	}
	bob := auth.TokenPrincipal("bob").WithGroups("group:basic:analysts")
	g.Seen(background, bob)
	if err := svc.Allowed(background, "bob", sp.ID, RoleWrite); err != nil {
		t.Fatalf("seen just now: %v", err)
	}
	if _, lapsed := svc.GroupsLapsed(background, "bob"); lapsed {
		t.Fatal("lapsed just now")
	}
	*now = now.Add(time.Hour + time.Second)
	if err := svc.Allowed(background, "bob", sp.ID, RoleRead); !errors.Is(err, ErrNotFound) {
		t.Fatalf("seen longer ago than the maximum age: %v", err)
	}
	if at, lapsed := svc.GroupsLapsed(background, "bob"); !lapsed || at.IsZero() {
		t.Fatal("not lapsed")
	}
	// A request: its own groups, and recorded again.
	if err := svc.Allowed(as("bob", "group:basic:analysts"), "bob", sp.ID, RoleWrite); err != nil {
		t.Fatalf("a request: %v", err)
	}
	g.Seen(background, bob)
	if err := svc.Allowed(background, "bob", sp.ID, RoleWrite); err != nil {
		t.Fatalf("after a request: %v", err)
	}
	// A request about someone else (an owner ending bob's session) uses
	// bob's recorded groups, not the requester's.
	if err := svc.Allowed(as("alice", "group:basic:analysts"), "bob", sp.ID, RoleWrite); err != nil {
		t.Fatalf("bob's role in alice's request: %v", err)
	}
	// Leaving the group shows at bob's next request.
	*now = now.Add(2 * time.Minute)
	g.Seen(background, auth.TokenPrincipal("bob").WithGroups())
	if err := svc.Allowed(background, "bob", sp.ID, RoleRead); !errors.Is(err, ErrNotFound) {
		t.Fatalf("after leaving the group: %v", err)
	}
}
