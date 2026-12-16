// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"
)

// A connection with credential per_run (docs/project/plan-v0.6.md, V4): no stored
// secret, a credential sealed per run, opened only into that run's fetcher.
func TestPerRunCredentials(t *testing.T) {
	ctx := context.Background()
	s, db, _ := newService(t)
	s.d.Fetcher = FetcherSettings{Image: "fetcher:1", GatewayAddress: "nbsandbox-gateway:3128", GatewayKey: gwKey}
	now := time.Now()

	// Settings: per_run is for auth header only, and takes no secret.
	perRun := map[string]any{"url": "https://api.internal/v1/", "credential": CredentialPerRun}
	if _, err := s.Create(ctx, "alice", Input{Name: "x", Type: TypeHTTP, Settings: perRun, Secret: SecretInput{Value: ptr("tok")}}); !isInvalid(err) ||
		!strings.Contains(err.Error(), "per_run take no secret") {
		t.Fatalf("per_run with a secret: %v", err)
	}
	basic := map[string]any{"url": "https://api.internal/v1/", "auth": HTTPAuthBasic, "user": "u", "credential": CredentialPerRun}
	if _, err := s.Create(ctx, "alice", Input{Name: "x", Type: TypeHTTP, Settings: basic, Secret: SecretInput{None: true}}); !isInvalid(err) {
		t.Fatalf("per_run with auth basic: %v", err)
	}
	if _, err := s.Create(ctx, "alice", Input{Name: "x", Type: TypeHTTP, Settings: map[string]any{"url": "https://api.internal/", "credential": "sometimes"},
		Secret: SecretInput{None: true}}); !isInvalid(err) {
		t.Fatalf("an unknown credential: %v", err)
	}
	api, err := s.Create(ctx, "alice", Input{Name: "events", Type: TypeHTTP, Settings: perRun, Secret: SecretInput{None: true}})
	if err != nil {
		t.Fatal(err)
	}
	crm, err := s.Create(ctx, "alice", pg("crm", "pg.internal"))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"events": api.ID, "crm": crm.ID}

	// Sealing: the per-run name needs one, the other name takes none.
	if _, err := s.SealCredentials(ctx, "run1", "alice", names, nil, now); !isInvalid(err) || !strings.Contains(err.Error(), "events") {
		t.Fatalf("without one: %v", err)
	}
	for name, given := range map[string]map[string]Credential{
		"for a stored connection": {"events": {Value: "tok"}, "crm": {Value: "pw"}},
		"for an unknown name":     {"events": {Value: "tok"}, "billing": {Value: "x"}},
		"empty":                   {"events": {Value: ""}},
		"expired":                 {"events": {Value: "tok", ExpiresAt: now.Add(-time.Second)}},
		"too long":                {"events": {Value: strings.Repeat("t", MaxSecret+1)}},
	} {
		if _, err := s.SealCredentials(ctx, "run1", "alice", names, given, now); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	exp := now.Add(time.Hour).Truncate(time.Millisecond)
	sealed, err := s.SealCredentials(ctx, "run1", "alice", names, map[string]Credential{"events": {Value: "user-token", ExpiresAt: exp}}, now)
	if err != nil || len(sealed) != 1 || strings.Contains(string(sealed[0].Sealed), "user-token") || !sealed[0].ExpiresAt.Equal(exp) {
		t.Fatalf("sealed: %+v %v", sealed, err)
	}
	if err := db.PutCredentials(ctx, "run1", sealed, now); err != nil {
		t.Fatal(err)
	}

	// The fetcher gets the value, for that run only.
	f, err := s.Fetcher(ctx, "run1", "alice", names, now.Add(time.Hour), Scope{})
	if err != nil {
		t.Fatal(err)
	}
	var cfg fetcherConfig
	if err := json.Unmarshal(f.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	// The run's own credential comes apart from the configuration, so a
	// session's can be replaced; the stored one is in it, as before.
	for _, src := range cfg.Sources {
		if want := map[string]string{"events": "", "crm": "pa55"}[src.Name]; src.Secret != want {
			t.Errorf("%s's secret: %q, want %q", src.Name, src.Secret, want)
		}
	}
	if f.HTTPOnly || cfg.HTTPOnly {
		t.Fatal("a fetcher with a database source is HTTP only")
	}
	if f.Credentials["events"] != "user-token" || strings.Contains(string(f.Config), "user-token") {
		t.Fatalf("the run's own credential: %v (in the configuration: %v)", f.Credentials, strings.Contains(string(f.Config), "user-token"))
	}
	// Sealed for run1: another run can't use the same row.
	if err := db.PutCredentials(ctx, "run2", sealed, now); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Fetcher(ctx, "run2", "alice", names, now.Add(time.Hour), Scope{}); err == nil || !strings.Contains(err.Error(), "can't be opened") {
		t.Fatalf("another run's sealed value: %v", err)
	}
	// A run without one (its row gone): the fetcher isn't made.
	if _, err := s.Fetcher(ctx, "run3", "alice", names, now.Add(time.Hour), Scope{}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("no credential at start: %v", err)
	}
	// Without a gateway key there's nothing to seal with.
	s.d.Fetcher.GatewayKey = nil
	s2 := New(s.d)
	if _, err := s2.SealCredentials(ctx, "run4", "alice", names, map[string]Credential{"events": {Value: "t"}}, now); err == nil {
		t.Fatal("sealed without a key")
	}
}

func TestCredentialJSON(t *testing.T) {
	var c map[string]Credential
	if err := json.Unmarshal([]byte(`{"events": {"value": "t", "expires_at": "2026-11-29T15:00:00Z"}}`), &c); err != nil ||
		c["events"].Value != "t" || c["events"].ExpiresAt.Year() != 2026 {
		t.Fatalf("%+v %v", c, err)
	}
	if err := json.Unmarshal([]byte(`{"events": {"value": "t", "token": "x"}}`), &c); err == nil {
		t.Fatal("an unknown field was accepted")
	}
}
