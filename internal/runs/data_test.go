// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// fakeData binds "crm" in dev (the default) and prod, in every space.
type fakeData struct {
	mu     sync.Mutex
	gone   bool // the connections were deleted after submission
	got    map[string]string
	scope  connections.Scope
	perRun bool // crm takes a credential per run
}

// SealCredentials: with perRun, crm needs one; "sealed" is the value.
func (f *fakeData) SealCredentials(_ context.Context, _, _ string, names map[string]string,
	given map[string]connections.Credential, _ time.Time) ([]store.RunCredential, error) {
	var out []store.RunCredential
	for n, c := range given {
		if _, ok := names[n]; !ok || !f.perRun {
			return nil, &spaces.InvalidError{Msg: "connection_credentials: not a per-run name: " + n}
		}
		out = append(out, store.RunCredential{Name: n, Sealed: []byte(c.Value), ExpiresAt: c.ExpiresAt})
	}
	if _, ok := given["crm"]; f.perRun && !ok {
		return nil, &spaces.InvalidError{Msg: "connection_credentials: crm takes a credential per run"}
	}
	return out, nil
}

// PerRunNames: crm, with perRun.
func (f *fakeData) PerRunNames(_ context.Context, _ string, names map[string]string) ([]string, error) {
	if _, ok := names["crm"]; ok && f.perRun {
		return []string{"crm"}, nil
	}
	return nil, nil
}

func (f *fakeData) Resolve(_ context.Context, _, _, env string, _ []string) (string, map[string]string, error) {
	switch env {
	case "", "dev":
		return "dev", map[string]string{"crm": "conn-dev"}, nil
	case "prod":
		return "prod", map[string]string{"crm": "conn-prod"}, nil
	}
	return "", nil, &spaces.InvalidError{Msg: "no such environment"}
}

// Declared: the space declares crm, a postgresql name.
func (f *fakeData) Declared(context.Context, string) (map[string]string, error) {
	return map[string]string{"crm": "postgresql"}, nil
}

// Types: conn-prod is a postgresql connection; anything else mysql.
func (f *fakeData) Types(_ context.Context, _ string, names map[string]string) (map[string]string, error) {
	out := map[string]string{}
	for n, id := range names {
		out[n] = "mysql"
		if id == "conn-prod" || id == "conn-dev" {
			out[n] = "postgresql"
		}
	}
	return out, nil
}

func (f *fakeData) Fetcher(_ context.Context, runID, _ string, names map[string]string, _ time.Time, scope connections.Scope) (*isolation.Fetcher, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.gone {
		return nil, errors.New(`"crm"'s connection no longer exists`)
	}
	f.got, f.scope = names, scope
	return &isolation.Fetcher{Image: "fetcher:test", Token: "tok-" + runID}, nil
}

func TestRunsReadConnections(t *testing.T) {
	ctx := context.Background()
	data := &fakeData{}
	e := newEnvWith(t, func(d *Deps, _ *store.DB, _ string) { d.Data = data })
	var mu sync.Mutex
	var fetchers []*isolation.Fetcher
	ok := succeed(time.Millisecond)
	e.be.behave = func(ctx context.Context, spec isolation.RunSpec, out isolation.LineSink) (isolation.RunResult, error) {
		mu.Lock()
		fetchers = append(fetchers, spec.Fetcher)
		mu.Unlock()
		return ok(ctx, spec, out)
	}
	sp := e.space(t, "alice")

	v, _, err := e.m.Submit(ctx, "alice", sp, SubmitRequest{Notebook: "nb.ipynb", Environment: "prod"})
	if err != nil || v.Environment != "prod" {
		t.Fatalf("submit: %+v %v", v, err)
	}
	if got := e.wait(t, "alice", sp, v.ID, true); got.Status != StatusSucceeded {
		t.Fatalf("run: %+v", got)
	}
	if names, _ := e.db.RunConnections(ctx, v.ID); names["crm"] != "conn-prod" {
		t.Fatalf("recorded: %v", names)
	}
	data.mu.Lock()
	gotNames, scope := data.got, data.scope
	data.mu.Unlock()
	if gotNames["crm"] != "conn-prod" || len(fetchers) != 1 || fetchers[0] == nil || fetchers[0].Token != "tok-"+v.ID {
		t.Fatalf("fetcher: %v %+v", gotNames, fetchers)
	}
	// Writes are asked for as the run's caller, in its space (the role is
	// checked when the fetcher is made).
	if scope != (connections.Scope{SpaceID: sp}) {
		t.Fatalf("scope: %+v", scope)
	}

	// The default environment.
	v = e.submit(t, "alice", sp, "")
	if v.Environment != "dev" {
		t.Fatalf("default: %+v", v)
	}
	e.wait(t, "alice", sp, v.ID, true)

	// An unknown environment is the caller's mistake; nothing is queued.
	var inv *spaces.InvalidError
	if _, _, err := e.m.Submit(ctx, "alice", sp, SubmitRequest{Notebook: "nb.ipynb", Environment: "staging"}); !errors.As(err, &inv) {
		t.Fatalf("unknown environment: %v", err)
	}

	// A connection deleted while the run waited: it fails at start, and says why.
	data.mu.Lock()
	data.gone = true
	data.mu.Unlock()
	v = e.submit(t, "alice", sp, "")
	got := e.wait(t, "alice", sp, v.ID, true)
	if got.Status != StatusPlatformError || !strings.Contains(got.Message, "no longer exists") {
		t.Fatalf("connection gone: %+v", got)
	}
}

func TestEnvironmentWithoutConnections(t *testing.T) {
	e := newEnv(t)
	sp := e.space(t, "alice")
	var inv *spaces.InvalidError
	if _, _, err := e.m.Submit(context.Background(), "alice", sp, SubmitRequest{Notebook: "nb.ipynb", Environment: "prod"}); !errors.As(err, &inv) {
		t.Fatalf("environment with connections off: %v", err)
	}
	v := e.submit(t, "alice", sp, "")
	if v.Environment != "" {
		t.Fatalf("environment: %+v", v)
	}
}

// A published version declares the names its space binds, and their
// types; an invocation reads only those, and only if its environment binds
// them alike.
func TestFunctionsReadDeclaredConnections(t *testing.T) {
	ctx := context.Background()
	data := &fakeData{}
	e := newEnvWith(t, func(d *Deps, _ *store.DB, _ string) { d.Data = data })
	sid := e.space(t, "alice")
	v, err := e.m.Publish(ctx, "alice", sid, "fn", PublishRequest{Notebook: "nb.ipynb"})
	if err != nil || v.Connections["crm"] != "postgresql" {
		t.Fatalf("publish: %+v %v", v, err)
	}
	run, _, err := e.m.Invoke(ctx, "alice", sid, "fn", InvokeRequest{Environment: "prod"})
	if err != nil || run.Environment != "prod" {
		t.Fatalf("invoke: %+v %v", run, err)
	}
	e.wait(t, "alice", sid, run.ID, true)
	if names, _ := e.db.RunConnections(ctx, run.ID); names["crm"] != "conn-prod" {
		t.Fatalf("recorded: %v", names)
	}
	var inv *spaces.InvalidError
	if _, _, err := e.m.Invoke(ctx, "alice", sid, "fn", InvokeRequest{Environment: "staging"}); !errors.As(err, &inv) {
		t.Fatalf("unknown environment: %v", err)
	}
}

func TestFunctionNeedsMatchingConnections(t *testing.T) {
	ctx := context.Background()
	e := newEnvWith(t, func(d *Deps, _ *store.DB, _ string) { d.Data = &fakeData{} })
	sid := e.space(t, "alice")
	cases := map[string]map[string]string{
		"not bound":    {"billing": "postgresql"},
		"another type": {"crm": "sqlserver"},
	}
	for name, declared := range cases {
		_, _, err := e.m.resolveData(ctx, "alice", sid, SubmitRequest{}, submission{function: "fn", connections: declared})
		var inv *spaces.InvalidError
		if !errors.As(err, &inv) || !strings.Contains(err.Error(), "fn needs connections") {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A function that reads nothing takes no environment.
	if _, _, err := e.m.resolveData(ctx, "alice", sid, SubmitRequest{Environment: "dev"}, submission{function: "fn"}); err == nil {
		t.Error("an environment for a function that reads nothing")
	}
	// Connections off: a function that reads some can't run.
	off := newEnv(t)
	if _, _, err := off.m.resolveData(ctx, "alice", sid, SubmitRequest{}, submission{function: "fn", connections: map[string]string{"crm": "postgresql"}}); err == nil {
		t.Error("ran with connections off")
	}
}

// A credential per run (docs/project/plan-v0.6.md, V4): required when the name's
// connection takes one, stored with the run, refused at start if it would
// expire before the run's time limit ends, and deleted when the run ends.
func TestRunCredentials(t *testing.T) {
	ctx := context.Background()
	data := &fakeData{perRun: true}
	e := newEnvWith(t, func(d *Deps, _ *store.DB, _ string) { d.Data = data })
	e.be.behave = succeed(50 * time.Millisecond)
	sid := e.space(t, "alice")
	var ie *spaces.InvalidError
	if _, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "nb.ipynb"}); !errors.As(err, &ie) {
		t.Fatalf("without the credential: %v", err)
	}

	// Long enough: it runs, and its credential is gone afterwards.
	long := e.m.d.Now().Add(time.Hour + e.m.cfg.Timeout)
	v, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "nb.ipynb",
		Credentials: map[string]connections.Credential{"crm": {Value: "tok", ExpiresAt: long}}})
	if err != nil {
		t.Fatal(err)
	}
	if creds, _ := e.db.Credentials(ctx, v.ID); creds["crm"].ExpiresAt.UnixMilli() != long.UnixMilli() {
		t.Fatalf("stored with the run: %+v", creds)
	}
	if got := e.wait(t, "alice", sid, v.ID, true); got.Status != StatusSucceeded {
		t.Fatalf("status %s", got.Status)
	}
	if creds, _ := e.db.Credentials(ctx, v.ID); len(creds) != 0 {
		t.Fatalf("credentials left after the run: %+v", creds)
	}

	// Expiring before the time limit ends: failed before it started.
	short := e.m.d.Now().Add(e.m.cfg.Timeout / 2)
	v, _, err = e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "nb.ipynb",
		Credentials: map[string]connections.Credential{"crm": {Value: "tok", ExpiresAt: short}}})
	if err != nil {
		t.Fatal(err)
	}
	e.wait(t, "alice", sid, v.ID, true)
	if r, _ := e.db.RunByID(ctx, v.ID); r.Status != StatusFailed || r.ErrorKind != KindCredentialExpired || r.Fault != FaultCaller ||
		!strings.Contains(r.Message, `"crm"`) {
		t.Fatalf("expiring credential: %s %s %s %q", r.Status, r.ErrorKind, r.Fault, r.Message)
	}
	for _, r := range e.be.startedRuns() {
		if r == v.ID {
			t.Fatal("the run with an expiring credential was started")
		}
	}
}
