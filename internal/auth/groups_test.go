// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestParseGroup(t *testing.T) {
	for in, want := range map[string][2]string{
		"group:basic:analysts":  {"basic", "analysts"},
		"group:kc:/eng/data":    {"kc", "/eng/data"},
		"group:entra:3f2a-11":   {"entra", "3f2a-11"},
		"group:okta:a:b":        {"okta", "a:b"},
		"group:kc:Data Science": {"kc", "Data Science"},
	} {
		p, n, err := ParseGroup(in)
		if err != nil || p != want[0] || n != want[1] {
			t.Errorf("%s: %q %q %v", in, p, n, err)
		}
	}
	for _, in := range []string{"alice", "kc:sub", "group:", "group:kc", "group::x", "group:kc:", "group:KC:x",
		"group:basic:a b", "group:basic:" + strings.Repeat("a", 65), "group:kc: x", "group:kc:x\n", "group:kc:" + strings.Repeat("a", 256)} {
		if _, _, err := ParseGroup(in); err == nil {
			t.Errorf("%q: accepted", in)
		}
	}
	if !IsGroup("group:kc:x") || IsGroup("kc:group:x") {
		t.Fatal("IsGroup")
	}
}

func TestTokenGroups(t *testing.T) {
	got := tokenGroups("kc", []any{"/eng", "", " pad", 7, "/eng/data"})
	if !slices.Equal(got, []string{"group:kc:/eng", "group:kc:/eng/data"}) {
		t.Fatalf("list: %v", got)
	}
	if got := tokenGroups("kc", "solo"); !slices.Equal(got, []string{"group:kc:solo"}) {
		t.Fatalf("one string: %v", got)
	}
	if got := tokenGroups("kc", nil); len(got) != 0 {
		t.Fatalf("no claim: %v", got)
	}
	many := make([]any, MaxGroups+5)
	for i := range many {
		many[i] = fmt.Sprint(i)
	}
	if got := tokenGroups("kc", many); len(got) != MaxGroups {
		t.Fatalf("capped: %d", len(got))
	}
}

func TestVerifyGroupsClaim(t *testing.T) {
	p := newIDP(t)
	tok := p.token(t, map[string]any{"groups": []any{"/eng", "/eng", "/ops"}})
	off, err := p.verifier(t, nil).Verify(context.Background(), tok)
	if err != nil || off.Groups != nil || off.GroupsKnown() {
		t.Fatalf("groups off: %+v %v", off, err)
	}
	on, err := p.verifier(t, func(c *OIDCConfig) { c.GroupsClaim = "groups" }).Verify(context.Background(), tok)
	if err != nil || !on.GroupsKnown() || !slices.Equal(on.Groups, []string{"group:test:/eng", "group:test:/ops"}) {
		t.Fatalf("groups on: %+v %v", on, err)
	}
	// A token without the claim: no groups, known.
	none, err := p.verifier(t, func(c *OIDCConfig) { c.GroupsClaim = "groups" }).Verify(context.Background(), p.token(t, nil))
	if err != nil || !none.GroupsKnown() || len(none.Groups) != 0 {
		t.Fatalf("no claim: %+v %v", none, err)
	}
}

func TestUsersGroups(t *testing.T) {
	u, err := ParseUsers([]byte(fmt.Sprintf("users:\n  - username: alice\n    password_hash: %q\n    groups: [analysts, eng.data, analysts]\n  - username: bob\n    password_hash: %q\n    admin: true\n",
		hash(t, "alice-password"), hash(t, "bob-password"))))
	if err != nil {
		t.Fatal(err)
	}
	a := u.Principal("alice")
	if !a.GroupsKnown() || !slices.Equal(a.Groups, []string{"group:basic:analysts", "group:basic:eng.data"}) || a.Has(ScopeAdmin) {
		t.Fatalf("alice: %+v", a)
	}
	if b := u.Principal("bob"); !b.GroupsKnown() || len(b.Groups) != 0 || !b.Has(ScopeAdmin) {
		t.Fatalf("bob: %+v", b)
	}
	if _, err := ParseUsers([]byte(fmt.Sprintf("users:\n  - username: alice\n    password_hash: %q\n    groups: [\"a b\"]\n", hash(t, "x")))); err == nil {
		t.Fatal("a group name with a space was accepted")
	}
	// Basic auth's caller carries them.
	a2, err := (&Authenticator{Users: u}).Authenticate(context.Background(), basicHeader("alice", "alice-password"))
	if err != nil || !slices.Equal(a2.Groups, a.Groups) {
		t.Fatalf("basic auth: %+v %v", a2, err)
	}
}

func basicHeader(user, pass string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(user+":"+pass))
}

// memGroups is a GroupStore in memory, counting writes.
type memGroups struct {
	rows   map[string]memRow
	writes int
	fail   bool
}

type memRow struct {
	groups []string
	at     time.Time
}

func (m *memGroups) CallerGroups(_ context.Context, caller string) ([]string, time.Time, error) {
	r := m.rows[caller]
	return r.groups, r.at, nil
}

func (m *memGroups) PutCallerGroups(_ context.Context, caller string, groups []string, at time.Time) error {
	if m.fail {
		return errors.New("down")
	}
	m.writes++
	if m.rows == nil {
		m.rows = map[string]memRow{}
	}
	m.rows[caller] = memRow{groups, at}
	return nil
}

func TestGroupsSeenAndOf(t *testing.T) {
	st := &memGroups{}
	now := time.Unix(1_000_000, 0)
	g := &Groups{Store: st, MaxAge: 10 * time.Minute, Now: func() time.Time { return now }}
	bob := TokenPrincipal("bob").WithGroups("group:kc:/eng")
	ctx := context.Background()

	g.Seen(ctx, TokenPrincipal("carol")) // groups unknown: nothing to record
	g.Seen(ctx, bob)
	g.Seen(ctx, bob)
	if st.writes != 1 {
		t.Fatalf("unchanged within a minute: %d writes", st.writes)
	}
	now = now.Add(time.Minute)
	g.Seen(ctx, bob)
	if st.writes != 2 {
		t.Fatalf("a minute later: %d writes", st.writes)
	}
	g.Seen(ctx, TokenPrincipal("bob").WithGroups("group:kc:/ops"))
	if st.writes != 3 {
		t.Fatalf("changed: %d writes", st.writes)
	}
	st.fail = true
	g.Seen(ctx, bob) // changed back, but the write fails: tried again next time
	st.fail = false
	g.Seen(ctx, bob)
	if st.writes != 4 || st.rows["bob"].groups[0] != "group:kc:/eng" {
		t.Fatalf("after a failed write: %d writes, %v", st.writes, st.rows["bob"])
	}

	// Of: the request's own groups for its caller; recorded ones otherwise.
	if got, _ := g.Of(WithPrincipal(ctx, TokenPrincipal("bob").WithGroups("group:kc:/x")), "bob"); !slices.Equal(got, []string{"group:kc:/x"}) {
		t.Fatalf("the request's: %v", got)
	}
	if got, _ := g.Of(WithPrincipal(ctx, TokenPrincipal("alice").WithGroups("group:kc:/x")), "bob"); !slices.Equal(got, []string{"group:kc:/eng"}) {
		t.Fatalf("another caller's request: %v", got)
	}
	if got, _ := g.Of(WithUser(ctx, "bob"), "bob"); !slices.Equal(got, []string{"group:kc:/eng"}) {
		t.Fatalf("a principal without known groups: %v", got)
	}
	now = now.Add(10*time.Minute + time.Second)
	if got, _ := g.Of(ctx, "bob"); got != nil {
		t.Fatalf("too old: %v", got)
	}
	if at, lapsed := g.Lapsed(ctx, "bob"); !lapsed || at.IsZero() {
		t.Fatal("Lapsed")
	}
	if _, lapsed := g.Lapsed(ctx, "nobody"); lapsed {
		t.Fatal("never seen counts as lapsed")
	}
	var none *Groups
	if got, err := none.Of(WithPrincipal(ctx, bob), "bob"); err != nil || len(got) != 1 {
		t.Fatalf("nil Groups, a request: %v %v", got, err)
	}
	if got, err := none.Of(ctx, "bob"); err != nil || got != nil {
		t.Fatalf("nil Groups, no request: %v %v", got, err)
	}
	none.Seen(ctx, bob) // no panic
}

func TestGroupsRefreshUnderShortMaxAge(t *testing.T) {
	st := &memGroups{}
	now := time.Unix(1_000_000, 0)
	g := &Groups{Store: st, MaxAge: 30 * time.Second, Now: func() time.Time { return now }}
	bob := TokenPrincipal("bob").WithGroups("group:kc:/eng")
	g.Seen(context.Background(), bob)
	now = now.Add(16 * time.Second)
	g.Seen(context.Background(), bob)
	if st.writes != 2 {
		t.Fatalf("written again after half the maximum age: %d", st.writes)
	}
}
