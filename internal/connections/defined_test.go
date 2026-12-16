// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Connections the operator defines (docs/project/plan-v0.6.md, V5): checked at
// start; declared by a space's owner, bound by nobody; every member's runs
// use the pinned URL with their own credential.
func TestDefinedConnections(t *testing.T) {
	ctx := context.Background()
	s, db, _ := newService(t)
	s.d.Fetcher = FetcherSettings{Image: "fetcher:1", GatewayAddress: "nbsandbox-gateway:3128", GatewayKey: gwKey}
	perRun := map[string]any{"url": "https://api.internal/v1/", "credential": CredentialPerRun}
	for name, bad := range map[string][]Defined{
		"twice":       {{Name: "events", Type: TypeHTTP, Settings: perRun}, {Name: "events", Type: TypeHTTP, Settings: perRun}},
		"not http":    {{Name: "crm", Type: TypePostgreSQL, Settings: map[string]any{"host": "pg.internal", "database": "d", "user": "u"}}},
		"stored":      {{Name: "events", Type: TypeHTTP, Settings: map[string]any{"url": "https://api.internal/v1/"}}},
		"a secret":    {{Name: "events", Type: TypeHTTP, Settings: map[string]any{"url": "https://api.internal/v1/", "credential": CredentialPerRun, "secret": "x"}}},
		"not allowed": {{Name: "events", Type: TypeHTTP, Settings: map[string]any{"url": "https://elsewhere.example/", "credential": CredentialPerRun}}},
		"a bad name":  {{Name: "Events", Type: TypeHTTP, Settings: perRun}},
	} {
		if err := s.SetDefined(bad); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if err := s.SetDefined([]Defined{{Name: "events", Type: TypeHTTP, Settings: perRun}}); err != nil {
		t.Fatal(err)
	}
	if l := s.ListDefined(); len(l) != 1 || l[0] != (DefinedView{Name: "events", Type: TypeHTTP, URL: "https://api.internal/v1/"}) {
		t.Fatalf("listed: %+v", l)
	}

	now := time.Now()
	if err := db.CreateSpace(ctx, store.Space{ID: "s1", Owner: "alice", Name: "team", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	if err := db.PutSpaceMember(ctx, "s1", store.Member{Principal: "bob", Role: store.RoleWrite, GrantedBy: "alice", GrantedAt: now}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetNames(ctx, "alice", "s1", NamesInput{Default: "dev", Environments: []string{"dev"},
		Names: map[string]string{"events": "defined:billing"}}); !isInvalid(err) {
		t.Fatalf("an undefined one: %v", err)
	}
	if _, err := s.SetNames(ctx, "alice", "s1", NamesInput{Default: "dev", Environments: []string{"dev"},
		Names: map[string]string{"events": "defined:events", "crm": TypePostgreSQL}}); err != nil {
		t.Fatal(err)
	}
	// Nothing to bind for it: bob's view misses only crm, and binding it is refused.
	v, err := s.Space(ctx, "bob", "s1")
	if err != nil || strings.Join(v.Missing["dev"], ",") != "crm" {
		t.Fatalf("bob's view: %+v %v", v, err)
	}
	bobs, err := s.Create(ctx, "bob", Input{Name: "own", Type: TypeHTTP, Settings: map[string]any{"url": "https://api.internal/own/"}, Secret: SecretInput{Value: ptr("t")}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.SetSpace(ctx, "bob", "s1", SpaceInput{Environments: map[string]map[string]string{"dev": {"events": bobs.ID}}}); !isInvalid(err) ||
		!strings.Contains(err.Error(), "nothing to bind") {
		t.Fatalf("binding the operator's connection: %v", err)
	}

	// A run reading only it resolves it for anyone; its fetcher gets the
	// pinned settings and the run's own credential.
	env, names, err := s.Resolve(ctx, "bob", "s1", "", []string{"events"})
	if err != nil || env != "dev" || names["events"] != "defined:events" {
		t.Fatalf("resolve: %s %v %v", env, names, err)
	}
	if typ, err := s.Types(ctx, "bob", names); err != nil || typ["events"] != "defined:events" {
		t.Fatalf("types: %v %v", typ, err)
	}
	if _, err := s.SealCredentials(ctx, "run1", "bob", names, nil, now); !isInvalid(err) {
		t.Fatalf("no credential: %v", err)
	}
	sealed, err := s.SealCredentials(ctx, "run1", "bob", names, map[string]Credential{"events": {Value: "bobs-token"}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutCredentials(ctx, "run1", sealed, now); err != nil {
		t.Fatal(err)
	}
	f, err := s.Fetcher(ctx, "run1", "bob", names, now.Add(time.Hour), Scope{})
	if err != nil {
		t.Fatal(err)
	}
	var cfg fetcherConfig
	_ = json.Unmarshal(f.Config, &cfg)
	if len(cfg.Sources) != 1 || cfg.Sources[0].Credential != "events" || f.Credentials["events"] != "bobs-token" ||
		cfg.Sources[0].Settings["url"] != "https://api.internal/v1/" || !cfg.HTTPOnly || !f.HTTPOnly {
		t.Fatalf("fetcher: %+v", cfg.Sources)
	}

	// Re-declaring from bindings keeps it declared; once the operator drops
	// it, runs that use it say so.
	alices, _ := s.Create(ctx, "alice", pg("crm", "pg.internal"))
	if _, err := s.SetSpace(ctx, "alice", "s1", SpaceInput{Default: "dev", Environments: map[string]map[string]string{"dev": {"crm": alices.ID}}}); err != nil {
		t.Fatal(err)
	}
	if n, _ := s.Names(ctx, "alice", "s1"); n.Names["events"] != "defined:events" {
		t.Fatalf("after re-declaring: %+v", n.Names)
	}
	if err := s.SetDefined(nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.Resolve(ctx, "alice", "s1", "", nil); err == nil || !strings.Contains(err.Error(), "no longer defines") {
		t.Fatalf("after the operator dropped it: %v", err)
	}
}
