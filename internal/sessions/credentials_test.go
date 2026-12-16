// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// credData reads "people", whose connection takes a credential per run;
// "sealed" values are the values themselves.
type credData struct{ db *store.DB }

func (d credData) Resolve(context.Context, string, string, string, []string) (string, map[string]string, error) {
	return "dev", map[string]string{"people": "conn-1"}, nil
}

func (d credData) Fetcher(ctx context.Context, id, _ string, _ map[string]string, _ time.Time, _ connections.Scope) (*isolation.Fetcher, error) {
	creds, err := d.Credentials(ctx, id)
	return &isolation.Fetcher{Image: "fetcher:test", Token: "t", Credentials: creds}, err
}

func (d credData) SealCredentials(_ context.Context, _, _ string, names map[string]string,
	given map[string]connections.Credential, _ time.Time) ([]store.RunCredential, error) {
	if _, ok := given["people"]; !ok && names["people"] != "" {
		return nil, &connections.InvalidError{Msg: "connection_credentials: people takes a credential per run"}
	}
	var out []store.RunCredential
	for n, c := range given {
		out = append(out, store.RunCredential{Name: n, Sealed: []byte(c.Value), ExpiresAt: c.ExpiresAt})
	}
	return out, nil
}

func (d credData) Credentials(ctx context.Context, subject string) (map[string]string, error) {
	creds, err := d.db.Credentials(ctx, subject)
	out := map[string]string{}
	for n, c := range creds {
		out[n] = string(c.Sealed)
	}
	return out, err
}

// updates records what UpdateFetcherCredentials was given.
var updates = struct {
	sync.Mutex
	got map[string]map[string]string
}{got: map[string]map[string]string{}}

func (b *fakeBackend) UpdateFetcherCredentials(_ context.Context, id string, creds map[string]string) error {
	updates.Lock()
	defer updates.Unlock()
	updates.got[id] = creds
	return nil
}

// A session's credentials (docs/project/plan-v0.6.md, V6): required when it opens,
// given to its fetcher, replaceable while it is open (where the backend
// can), and gone when it ends.
func TestSessionCredentials(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, func(c *Config) { c.CredentialsReplaceable = true })
	e.m.d.Data = credData{db: e.db}
	var ie *InvalidError
	if _, _, err := e.m.OpenWith(ctx, "alice", e.space, OpenRequest{Notebook: "a.ipynb"}); !errors.As(err, &ie) {
		t.Fatalf("without the credential: %v", err)
	}
	s, _, err := e.m.OpenWith(ctx, "alice", e.space, OpenRequest{Notebook: "a.ipynb",
		Credentials: map[string]connections.Credential{"people": {Value: "user-ann"}}})
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the session to be ready", func() bool { return e.session(t, s.ID).Status == store.SessionReady })
	e.backend.mu.Lock()
	got := e.backend.specs[len(e.backend.specs)-1].Fetcher
	e.backend.mu.Unlock()
	if got == nil || got.Credentials["people"] != "user-ann" {
		t.Fatalf("the fetcher's credentials: %+v", got)
	}

	// Replaced while open: stored, and given to the fetcher.
	if err := e.m.ReplaceCredential(ctx, "alice", e.space, s.ID, "people", connections.Credential{Value: "user-ann-2"}); err != nil {
		t.Fatal(err)
	}
	updates.Lock()
	pushed := updates.got[s.ID]["people"]
	updates.Unlock()
	if pushed != "user-ann-2" {
		t.Fatalf("pushed %q", pushed)
	}
	if c, _ := e.db.Credentials(ctx, s.ID); string(c["people"].Sealed) != "user-ann-2" {
		t.Fatalf("stored: %+v", c)
	}
	if err := e.m.ReplaceCredential(ctx, "alice", e.space, s.ID, "billing", connections.Credential{Value: "x"}); !errors.As(err, &ie) {
		t.Fatalf("a name it doesn't read: %v", err)
	}
	if err := e.m.ReplaceCredential(ctx, "bob", e.space, s.ID, "people", connections.Credential{Value: "x"}); err == nil {
		t.Fatal("someone else replaced it")
	}

	// Ended: its credentials are gone, and nothing can be replaced.
	if _, err := e.m.End(ctx, "alice", e.space, s.ID, "alice"); err != nil {
		t.Fatal(err)
	}
	if c, _ := e.db.Credentials(ctx, s.ID); len(c) != 0 {
		t.Fatalf("left after the end: %+v", c)
	}
	if err := e.m.ReplaceCredential(ctx, "alice", e.space, s.ID, "people", connections.Credential{Value: "x"}); !errors.Is(err, ErrEnded) {
		t.Fatalf("after the end: %v", err)
	}

	// Where the backend can't (Docker), replacing says so.
	e.m.cfg.CredentialsReplaceable = false
	if err := e.m.ReplaceCredential(ctx, "alice", e.space, s.ID, "people", connections.Credential{Value: "x"}); !errors.Is(err, ErrCredentialsFixed) {
		t.Fatalf("on Docker: %v", err)
	}
}
