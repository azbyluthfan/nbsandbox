// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

// Package sessions runs interactive sessions: a notebook's live kernel in a
// container with a run's isolation, reached over the container's stdio as
// Jupyter messages (docs/use/sessions.md).
//
// The API side records a session (store.OpenSession); a worker takes it
// (store.ClaimSession), checks out the space's files, starts the container
// and keeps it: it relays messages between the session's bridge and the
// connected clients, ends it when idle or past its maximum, writes a
// read-write session's file changes back, and re-attaches to its sessions
// after a restart.
package sessions

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Config is the session settings in effect.
type Config struct {
	Enabled        bool
	Image, Runtime string
	Limits         isolation.Limits
	Idle, Max      time.Duration
	WriteBack      time.Duration
	Retention      time.Duration
	PerUser        int
	PerWorker      int
	MaxMessage     int64
	WorkerID       string
	// NoExecute: this process doesn't hold sessions (an API node).
	NoExecute bool
	// Shared: other workers share the database (API and worker
	// processes); a session another live worker holds is left alone, and is
	// reached through it (Secret).
	Shared bool
	// Secret authenticates API nodes to workers (InternalHandler).
	Secret string
	// Tick is how often sessions are checked (idle, maximum, write-back,
	// ended elsewhere); 10s if zero.
	Tick time.Duration
	// StartTimeout bounds a session's start, until its kernel is ready;
	// 3 minutes if zero.
	StartTimeout time.Duration
	// CredentialsReplaceable: the backend replaces an open session's
	// credentials in its fetcher (Kubernetes).
	CredentialsReplaceable bool
}

// DB is the store the manager uses (*store.DB).
type DB interface {
	OpenSession(ctx context.Context, s store.Session, perUser int) (store.Session, bool, error)
	ClaimSession(ctx context.Context, worker string, perWorker int) (store.Session, bool, error)
	MarkSessionReady(ctx context.Context, id string) (bool, error)
	EndSession(ctx context.Context, id, reason, by string, at time.Time) (bool, error)
	GetSession(ctx context.Context, id string) (store.Session, error)
	AdoptSession(ctx context.Context, id, from, to string) (store.Session, error)
	OpenSessions(ctx context.Context, f store.SessionFilter) ([]store.Session, error)
	DeleteEndedSessionsBefore(ctx context.Context, t time.Time) (int64, error)
	Notify(ctx context.Context, channel, payload string) error
	SessionConnections(ctx context.Context, sessionID string) (map[string]string, error)
	PutCredentials(ctx context.Context, subject string, creds []store.RunCredential, now time.Time) error
	SessionSamples(ctx context.Context, sessionID string) ([]store.RunSample, error)
	SessionsUsage(ctx context.Context, ids []string) (map[string]store.SessionUsage, error)
	EndedSessions(ctx context.Context, spaceID, owner string, afterMS int64, afterID string, limit int) ([]store.Session, error)
}

// Spaces is the space service the manager uses (*spaces.Service).
type Spaces interface {
	Get(ctx context.Context, owner, id string) (spaces.Space, error)
	// Allowed checks the caller's role in the space (docs/project/plan-shared-spaces.md).
	Allowed(ctx context.Context, caller, id string, need spaces.Role) error
	Stat(ctx context.Context, owner, id, p string) (spaces.File, error)
	Checkout(ctx context.Context, spaceID, id string) (string, error)
	Sync(ctx context.Context, spaceID, id string) ([]store.Conflict, []string, error)
	Discard(spaceID, id string)
	WorkPath(spaceID, id string) string
	// Usage is the space's usage, working copies included (a read-write
	// session over its space's quota ends).
	Usage(ctx context.Context, id string) (spaces.Usage, error)
	InvalidateUsage(id string)
}

// Deps are the manager's collaborators.
type Deps struct {
	DB     DB
	Spaces Spaces
	// Backend runs sessions; nil where sessions can't run (an API node, or
	// a backend without sessions).
	Backend isolation.SessionBackend
	// Packages returns the space's package set folder on this worker ("" if
	// none), waiting while it is built. A note, if any, is shown in the
	// session (why it has no packages).
	Packages func(ctx context.Context, spaceID string) (dir, note string, err error)
	// Images chooses a session's image: its space's (nil: the runner
	// image, cfg.Image).
	Images *images.Chooser
	// Draining reports whether workers are drained: no session starts.
	Draining func() bool
	// Workers lists the live workers (with Shared): who else holds
	// sessions, and where API nodes reach them.
	Workers func(ctx context.Context) ([]store.Worker, error)
	// Data gives sessions their space's connections, as runs get theirs
	// (internal/connections; nil: connections are off).
	Data DataAccess
	// HTTP reaches other workers (nil: a default client).
	HTTP *http.Client
	Log  *slog.Logger
	Now  func() time.Time
}

// Errors.
var (
	ErrDisabled    = errors.New("interactive sessions are turned off on this nbsandbox")
	ErrUnavailable = errors.New("interactive sessions can't run here (no worker with a backend that runs them)")
	ErrDraining    = errors.New("the workers are drained: no session starts until they are resumed")
	ErrNotHere     = errors.New("the session runs on another worker")
	ErrEnded       = errors.New("the session has ended")
	ErrLimit       = store.ErrSessionLimit
)

// InvalidError is a request the caller can fix.
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// Manager starts, holds and ends sessions.
type Manager struct {
	cfg Config
	d   Deps

	mu   sync.Mutex
	live map[string]*live // the sessions this process holds
	wake chan struct{}
	stop chan struct{}
	done sync.WaitGroup
	once sync.Once
}

// New returns a manager. Start begins holding sessions on a worker.
func New(cfg Config, d Deps) *Manager {
	if cfg.Tick <= 0 {
		cfg.Tick = 10 * time.Second
	}
	if cfg.StartTimeout <= 0 {
		cfg.StartTimeout = 3 * time.Minute
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Log == nil {
		d.Log = slog.Default()
	}
	if d.Draining == nil {
		d.Draining = func() bool { return false }
	}
	return &Manager{cfg: cfg, d: d, live: map[string]*live{}, wake: make(chan struct{}, 1), stop: make(chan struct{})}
}

// Enabled reports whether sessions are on.
func (m *Manager) Enabled() bool { return m != nil && m.cfg.Enabled }

// Holds reports whether this process holds sessions (a worker with a
// backend that runs them).
// HeldIDs lists the sessions this process holds now (for the compute view's
// samples).
func (m *Manager) HeldIDs() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]string, 0, len(m.live))
	for id := range m.live {
		out = append(out, id)
	}
	return out
}

func (m *Manager) Holds() bool {
	return m.Enabled() && !m.cfg.NoExecute && m.d.Backend != nil
}

// Wake tells the worker loop a session may be waiting for it.
func (m *Manager) Wake() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

// Open returns the notebook's open session, or starts one. mode is
// store.SessionReadWrite (the default) or store.SessionReadOnly; a
// read-write session is given only while nothing else can write the space,
// otherwise the session is read-only (Session.Mode says which).
// DataAccess resolves a session's names and makes its fetcher.
type DataAccess interface {
	Resolve(ctx context.Context, caller, spaceID, environment string, only []string) (string, map[string]string, error)
	Fetcher(ctx context.Context, id, owner string, names map[string]string, expires time.Time, scope connections.Scope) (*isolation.Fetcher, error)
	// SealCredentials checks and seals a session's per-run credentials
	// (docs/project/plan-v0.6.md, V4, V6); Credentials opens them again.
	SealCredentials(ctx context.Context, subject, owner string, names map[string]string,
		given map[string]connections.Credential, now time.Time) ([]store.RunCredential, error)
	Credentials(ctx context.Context, subject string) (map[string]string, error)
}

// ErrCredentialsFixed: the backend can't replace an open session's
// credentials (Docker: its fetcher's are in its environment).
var ErrCredentialsFixed = errors.New("replacing an open session's credentials needs the Kubernetes backend: on Docker, a session keeps the credentials it was opened with; open a new session with fresh ones")

// Open opens a session on the notebook, reading the space's names in
// environment ("": the space's default), or returns the notebook's open
// session (which keeps the environment it was opened in).
func (m *Manager) Open(ctx context.Context, owner, spaceID, notebook, mode, environment string) (store.Session, bool, error) {
	return m.OpenWith(ctx, owner, spaceID, OpenRequest{Notebook: notebook, Mode: mode, Environment: environment})
}

// OpenRequest is a session to open: its notebook, mode, environment, and
// credentials for its names whose connection takes one per run. An open
// session is returned as it is: replace a credential with
// ReplaceCredential.
type OpenRequest struct {
	Notebook, Mode, Environment string
	Credentials                 map[string]connections.Credential
}

// OpenWith is Open with credentials.
func (m *Manager) OpenWith(ctx context.Context, owner, spaceID string, req OpenRequest) (store.Session, bool, error) {
	notebook, mode, environment := req.Notebook, req.Mode, req.Environment
	if !m.Enabled() {
		return store.Session{}, false, ErrDisabled
	}
	switch mode {
	case "":
		mode = store.SessionReadWrite
	case store.SessionReadWrite, store.SessionReadOnly:
	default:
		return store.Session{}, false, &InvalidError{Msg: `mode must be "read-write" or "read-only"`}
	}
	if spaces.IsScript(notebook) {
		return store.Session{}, false, &InvalidError{Msg: notebook + " is a Python script: interactive sessions are for notebooks (.ipynb); " +
			"start a run to execute a script"}
	}
	if !strings.HasSuffix(notebook, ".ipynb") {
		return store.Session{}, false, &InvalidError{Msg: "notebook must be a .ipynb file in the space"}
	}
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return store.Session{}, false, err
	}
	f, err := m.d.Spaces.Stat(ctx, owner, spaceID, notebook)
	if err != nil {
		return store.Session{}, false, err
	}
	if f.Type != spaces.TypeFile {
		return store.Session{}, false, &InvalidError{Msg: "notebook must be a .ipynb file in the space"}
	}
	if m.d.Draining() {
		return store.Session{}, false, ErrDraining
	}
	if m.d.Images != nil { // refused now rather than when a worker starts it
		if _, err := m.d.Images.ForSpace(ctx, spaceID); err != nil {
			return store.Session{}, false, err
		}
	}
	var env string
	var names map[string]string
	switch {
	case m.d.Data != nil:
		if env, names, err = m.d.Data.Resolve(ctx, owner, spaceID, environment, nil); err != nil {
			return store.Session{}, false, err
		}
	case environment != "":
		return store.Session{}, false, &InvalidError{Msg: "environment: connections are off on this nbsandbox"}
	}
	id := spaces.NewID()
	var creds []store.RunCredential
	switch {
	case m.d.Data != nil && len(names) > 0:
		if creds, err = m.d.Data.SealCredentials(ctx, id, owner, names, req.Credentials, m.d.Now()); err != nil {
			return store.Session{}, false, asInvalid(err)
		}
	case len(req.Credentials) > 0:
		return store.Session{}, false, &InvalidError{Msg: "connection_credentials: this session reads no connections"}
	}
	s, created, err := m.d.DB.OpenSession(ctx, store.Session{
		ID: id, SpaceID: spaceID, Owner: owner, Notebook: path.Clean(notebook), Mode: mode, CreatedAt: m.d.Now(),
		Environment: env, Connections: names, Credentials: creds,
	}, m.cfg.PerUser)
	if err != nil {
		return store.Session{}, false, err
	}
	if created {
		m.Wake()
	}
	return s, created, nil
}

// Get returns one of the owner's sessions in the space, open or ended.
func (m *Manager) Get(ctx context.Context, owner, spaceID, id string) (store.Session, error) {
	s, err := m.d.DB.GetSession(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	if s.Owner != owner || s.SpaceID != spaceID {
		return store.Session{}, store.ErrNotFound
	}
	return s, nil
}

// List returns the caller's open sessions in the space; for an owner of
// the space, everyone's (which they can end, not attach to).
func (m *Manager) List(ctx context.Context, owner, spaceID string) ([]store.Session, error) {
	sp, err := m.d.Spaces.Get(ctx, owner, spaceID)
	if err != nil {
		return nil, err
	}
	f := store.SessionFilter{SpaceID: spaceID, Owner: owner}
	if sp.Role == spaces.RoleOwner {
		f.Owner = ""
	}
	return m.d.DB.OpenSessions(ctx, f)
}

// All returns every open session, or those one worker holds ("": all;
// administrators).
func (m *Manager) All(ctx context.Context, worker string) ([]store.Session, error) {
	return m.d.DB.OpenSessions(ctx, store.SessionFilter{Worker: worker})
}

// End ends one of the caller's sessions, or, for an owner of the space,
// anyone's. by is who ended it (recorded).
func (m *Manager) End(ctx context.Context, owner, spaceID, id, by string) (store.Session, error) {
	s, err := m.Get(ctx, owner, spaceID, id)
	if errors.Is(err, store.ErrNotFound) {
		if s, err = m.d.DB.GetSession(ctx, id); err != nil || s.SpaceID != spaceID {
			return store.Session{}, store.ErrNotFound
		}
		if m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleOwner) != nil {
			return store.Session{}, store.ErrNotFound // another member's session: theirs alone
		}
	} else if err != nil {
		return store.Session{}, err
	}
	return m.end(ctx, s, "ended by "+by, by)
}

// EndAny ends any session (administrators).
func (m *Manager) EndAny(ctx context.Context, id, by, reason string) (store.Session, error) {
	s, err := m.d.DB.GetSession(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	if reason == "" {
		reason = "ended by an administrator"
	}
	return m.end(ctx, s, reason, by)
}

// EndSpace ends every open session of a space (before it is deleted).
func (m *Manager) EndSpace(ctx context.Context, spaceID, by string) error {
	open, err := m.d.DB.OpenSessions(ctx, store.SessionFilter{SpaceID: spaceID})
	if err != nil {
		return err
	}
	for _, s := range open {
		if _, err := m.end(ctx, s, "the space was deleted", by); err != nil {
			return err
		}
	}
	return nil
}

// end ends a session: its container stopped and its changes written back,
// then its record ended. Here if this process holds it; otherwise by the
// worker holding it, asked to (so the answer comes once the changes are
// in). If that worker can't be reached, the record is ended, and the
// worker stops the session when it next looks.
func (m *Manager) end(ctx context.Context, s store.Session, reason, by string) (store.Session, error) {
	if !s.Open() {
		return s, nil
	}
	if l := m.get(s.ID); l != nil {
		l.end(ctx, reason, by)
		return m.d.DB.GetSession(ctx, s.ID)
	}
	if s.Worker != "" {
		_, err := m.remoteAction(ctx, s, "end", url.Values{"reason": {reason}, "by": {by}})
		if err == nil {
			return m.d.DB.GetSession(ctx, s.ID)
		}
		m.d.Log.Warn("ask the worker holding a session to end it; ending its record", "session_id", s.ID, "worker", s.Worker, "error", err)
	}
	if _, err := m.d.DB.EndSession(ctx, s.ID, reason, by, m.d.Now()); err != nil {
		return store.Session{}, err
	} else if err := m.d.DB.Notify(ctx, store.ChanSessions, s.ID); err != nil {
		m.d.Log.Warn("tell the workers a session ended", "session_id", s.ID, "error", err)
	}
	return m.d.DB.GetSession(ctx, s.ID)
}

// Attach connects a client to one of the owner's open sessions: here if
// this process holds it, otherwise through the worker that does. A session
// still starting is waited for.
func (m *Manager) Attach(ctx context.Context, owner, spaceID, id string) (Conn, store.Session, error) {
	s, err := m.Get(ctx, owner, spaceID, id)
	if err != nil {
		return nil, store.Session{}, err
	}
	l, s, err := m.find(ctx, s)
	if err != nil {
		return nil, s, err
	}
	if l != nil {
		return l.subscribe(), s, nil
	}
	c, err := m.remoteAttach(ctx, s)
	return c, s, err
}

// Interrupt stops the cell an owner's session is running.
func (m *Manager) Interrupt(ctx context.Context, owner, spaceID, id string) error {
	return m.act(ctx, owner, spaceID, id, "interrupt", func(l *live) error { return l.control("interrupt_request", nil) })
}

// Restart starts the session's kernel again: its variables are gone.
func (m *Manager) Restart(ctx context.Context, owner, spaceID, id string) error {
	return m.act(ctx, owner, spaceID, id, "restart", func(l *live) error {
		return l.control("shutdown_request", map[string]any{"restart": true})
	})
}

// SyncFiles writes a read-write session's file changes to the space now.
func (m *Manager) SyncFiles(ctx context.Context, owner, spaceID, id string) ([]store.Conflict, error) {
	s, err := m.Get(ctx, owner, spaceID, id)
	if err != nil {
		return nil, err
	}
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return nil, err // their role changed since they opened it
	}
	if s.Mode != store.SessionReadWrite {
		return nil, &InvalidError{Msg: "a read-only session has no changes to write back"}
	}
	l, s, err := m.find(ctx, s)
	if err != nil {
		return nil, err
	}
	if l != nil {
		return l.sync(ctx)
	}
	body, err := m.remoteAction(ctx, s, "sync", nil)
	if err != nil {
		return nil, err
	}
	return conflictsFrom(body)
}

// act does something to a session, here or through its worker.
func (m *Manager) act(ctx context.Context, owner, spaceID, id, action string, here func(*live) error) error {
	s, err := m.Get(ctx, owner, spaceID, id)
	if err != nil {
		return err
	}
	l, s, err := m.find(ctx, s)
	if err != nil {
		return err
	}
	if l != nil {
		return here(l)
	}
	_, err = m.remoteAction(ctx, s, action, nil)
	return err
}

// find locates an open session: the live one if this process holds it,
// else its record once a worker holds it and it is ready (nil live: reach
// it through that worker). A session still starting is waited for.
func (m *Manager) find(ctx context.Context, s store.Session) (*live, store.Session, error) {
	if !s.Open() {
		return nil, s, ErrEnded
	}
	if l := m.get(s.ID); l != nil {
		return l, s, nil
	}
	if s.Worker == m.cfg.WorkerID && m.Holds() || s.Worker == "" && !m.cfg.Shared && m.Holds() {
		l, err := m.waitLive(ctx, s.ID)
		return l, s, err
	}
	if !m.cfg.Shared {
		return nil, s, ErrNotHere
	}
	s, err := m.waitReady(ctx, s.ID)
	if err != nil {
		return nil, s, err
	}
	if s.Worker == m.cfg.WorkerID && m.Holds() {
		l, err := m.waitLive(ctx, s.ID)
		return l, s, err
	}
	return nil, s, nil
}

// waitReady waits for a session to be ready on some worker.
func (m *Manager) waitReady(ctx context.Context, id string) (store.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.StartTimeout)
	defer cancel()
	t := time.NewTicker(200 * time.Millisecond)
	defer t.Stop()
	for {
		s, err := m.d.DB.GetSession(ctx, id)
		switch {
		case err != nil:
			return s, err
		case !s.Open():
			return s, fmt.Errorf("%w: %s", ErrEnded, s.EndReason)
		case s.Status == store.SessionReady && s.Worker != "":
			return s, nil
		}
		select {
		case <-ctx.Done():
			return s, fmt.Errorf("the session hasn't started: %w", ctx.Err())
		case <-t.C:
		}
	}
}

func (m *Manager) get(id string) *live {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.live[id]
}

// waitLive waits for a session this process is starting.
func (m *Manager) waitLive(ctx context.Context, id string) (*live, error) {
	ctx, cancel := context.WithTimeout(ctx, m.cfg.StartTimeout)
	defer cancel()
	m.Wake()
	t := time.NewTicker(100 * time.Millisecond)
	defer t.Stop()
	for {
		if l := m.get(id); l != nil {
			return l, nil
		}
		select {
		case <-ctx.Done():
			s, err := m.d.DB.GetSession(context.WithoutCancel(ctx), id)
			if err == nil && !s.Open() {
				return nil, fmt.Errorf("%w: %s", ErrEnded, s.EndReason)
			}
			return nil, fmt.Errorf("the session hasn't started: %w", ctx.Err())
		case <-t.C:
		}
		if s, err := m.d.DB.GetSession(ctx, id); err == nil && !s.Open() {
			return nil, fmt.Errorf("%w: %s", ErrEnded, s.EndReason)
		}
	}
}

// asInvalid makes the connections service's refusals the sessions'.
func asInvalid(err error) error {
	var ie *connections.InvalidError
	if errors.As(err, &ie) {
		return &InvalidError{Msg: ie.Msg}
	}
	return err
}

// ReplaceCredential replaces the credential of one of an open session's
// per-run names (its opener only; docs/project/plan-v0.6.md, V6): stored, then given
// to its fetcher, which uses it within about a minute (the kubelet's sync).
// Kubernetes only: ErrCredentialsFixed on Docker.
func (m *Manager) ReplaceCredential(ctx context.Context, owner, spaceID, id, name string, cred connections.Credential) error {
	if !m.cfg.CredentialsReplaceable {
		return ErrCredentialsFixed
	}
	s, err := m.Get(ctx, owner, spaceID, id)
	if err != nil {
		return err
	}
	if !s.Open() {
		return ErrEnded
	}
	if m.d.Data == nil {
		return &InvalidError{Msg: "connections are off on this nbsandbox"}
	}
	names, err := m.d.DB.SessionConnections(ctx, s.ID)
	if err != nil {
		return err
	}
	connID, ok := names[name]
	if !ok {
		return &InvalidError{Msg: fmt.Sprintf("%q isn't a name this session reads", name)}
	}
	sealed, err := m.d.Data.SealCredentials(ctx, s.ID, s.Owner, map[string]string{name: connID},
		map[string]connections.Credential{name: cred}, m.d.Now())
	if err != nil {
		return asInvalid(err)
	}
	if err := m.d.DB.PutCredentials(ctx, s.ID, sealed, m.d.Now()); err != nil {
		return err
	}
	return m.act(ctx, owner, spaceID, id, "credentials", func(l *live) error { return m.pushCredentials(ctx, l.s.ID) })
}

// pushCredentials gives a held session's fetcher its credentials as stored.
func (m *Manager) pushCredentials(ctx context.Context, id string) error {
	u, ok := m.d.Backend.(isolation.FetcherCredentialsUpdater)
	if !ok {
		return ErrCredentialsFixed
	}
	creds, err := m.d.Data.Credentials(ctx, id)
	if err != nil {
		return err
	}
	return u.UpdateFetcherCredentials(ctx, id, creds)
}

// Usage is a session's resource use (docs/project/plan-v0.6.md, V8): the sum of
// its samples, and the samples themselves.
type Usage struct {
	Sum     store.SessionUsage
	Samples []store.RunSample
}

// viewable returns a session in the space that caller may see the usage
// of: their own, or anyone's for an owner of the space.
func (m *Manager) viewable(ctx context.Context, caller, spaceID, id string) (store.Session, error) {
	s, err := m.d.DB.GetSession(ctx, id)
	if err != nil {
		return store.Session{}, err
	}
	if s.SpaceID != spaceID {
		return store.Session{}, store.ErrNotFound
	}
	if s.Owner == caller {
		return s, nil
	}
	sp, err := m.d.Spaces.Get(ctx, caller, spaceID)
	if err != nil || sp.Role != spaces.RoleOwner {
		return store.Session{}, store.ErrNotFound
	}
	return s, nil
}

// Usage returns a session's usage: its opener's, or any for an owner.
func (m *Manager) Usage(ctx context.Context, caller, spaceID, id string) (store.Session, Usage, error) {
	s, err := m.viewable(ctx, caller, spaceID, id)
	if err != nil {
		return store.Session{}, Usage{}, err
	}
	samples, err := m.d.DB.SessionSamples(ctx, s.ID)
	if err != nil {
		return store.Session{}, Usage{}, err
	}
	sum, err := m.d.DB.SessionsUsage(ctx, []string{s.ID})
	if err != nil {
		return store.Session{}, Usage{}, err
	}
	return s, Usage{Sum: sum[s.ID], Samples: samples}, nil
}

// MaxEndedPage is the most ended sessions one Ended call returns.
const MaxEndedPage = 100

// Ended lists the space's ended sessions with their usage, in the order
// they ended, after cursor ("": from the first): the caller's own, or
// everyone's for an owner of the space. A backend collects each session
// once, passing the next cursor; ended sessions are kept for
// sessions.retention.
func (m *Manager) Ended(ctx context.Context, caller, spaceID, cursor string, limit int) ([]store.Session, map[string]store.SessionUsage, string, error) {
	sp, err := m.d.Spaces.Get(ctx, caller, spaceID)
	if err != nil {
		return nil, nil, "", err
	}
	owner := caller
	if sp.Role == spaces.RoleOwner {
		owner = ""
	}
	var afterMS int64
	var afterID string
	if cursor != "" {
		ms, id, ok := strings.Cut(cursor, "_")
		n, err := strconv.ParseInt(ms, 10, 64)
		if !ok || err != nil || !spaces.ValidID(id) {
			return nil, nil, "", &InvalidError{Msg: "ended_after: not a cursor this API gave (next_cursor)"}
		}
		afterMS, afterID = n, id
	}
	if limit <= 0 || limit > MaxEndedPage {
		limit = MaxEndedPage
	}
	list, err := m.d.DB.EndedSessions(ctx, spaceID, owner, afterMS, afterID, limit)
	if err != nil {
		return nil, nil, "", err
	}
	ids := make([]string, len(list))
	for i, s := range list {
		ids[i] = s.ID
	}
	usage, err := m.d.DB.SessionsUsage(ctx, ids)
	if err != nil {
		return nil, nil, "", err
	}
	next := cursor
	if n := len(list); n > 0 {
		next = strconv.FormatInt(list[n-1].EndedAt.UnixMilli(), 10) + "_" + list[n-1].ID
	}
	return list, usage, next, nil
}
