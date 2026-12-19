// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/auth/authtest"
	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/compute"
	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/obs"
	"github.com/azbyluthfan/nbsandbox/internal/packages"
	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/schedules"
	"github.com/azbyluthfan/nbsandbox/internal/secrets"
	"github.com/azbyluthfan/nbsandbox/internal/sessions"
	"github.com/azbyluthfan/nbsandbox/internal/sessions/sessiontest"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
	"github.com/azbyluthfan/nbsandbox/internal/store/storetest"
)

type testEnv struct {
	handler  http.Handler
	logs     *bytes.Buffer
	metrics  *obs.Metrics
	ready    *bool
	spaces   *spaces.Service
	deps     Deps
	runs     *runs.Manager
	backend  *fakeBackend
	shutdown chan struct{}
	db       *store.DB
}

// Small limits so the upload-limit tests stay fast: 1 KiB per file, 4 KiB per space.
const (
	testMaxFile  = 1 << 10
	testMaxSpace = 4 << 10
)

func newEnv(t *testing.T) testEnv {
	t.Helper()
	return newEnvWithIDP(t, nil)
}

// newEnvWithIDP also accepts bearer tokens from idp (when not nil).
func newEnvWithIDP(t *testing.T, idp *authtest.IDP) testEnv {
	t.Helper()
	return newEnvFull(t, idp, nil)
}

// newEnvFull also gives the run manager package sets, when pkgs makes them.
func newEnvFull(t *testing.T, idp *authtest.IDP, pkgs func(db *store.DB, dataDir string) *packages.Service) testEnv {
	t.Helper()
	var users strings.Builder
	users.WriteString("users:\n")
	for _, u := range []string{"alice", "bob", "root"} {
		h, _ := bcrypt.GenerateFromPassword([]byte(u+"-password"), bcrypt.MinCost)
		fmt.Fprintf(&users, "  - username: %s\n    password_hash: %q\n    admin: %t\n", u, h, u == "root")
		if u == "bob" {
			users.WriteString("    groups: [analysts]\n") // TestSpaceGroups
		}
	}
	us, err := auth.ParseUsers([]byte(users.String()))
	if err != nil {
		t.Fatal(err)
	}
	ready := true
	health := obs.NewHealth(time.Second, obs.CheckFunc{CheckName: "docker", Fn: func(context.Context) error {
		if !ready {
			return errors.New("docker unreachable")
		}
		return nil
	}})
	data := t.TempDir()
	db := storetest.Open(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	svc, err := spaces.New(spaces.Config{DataDir: data, MaxFile: testMaxFile, MaxSpace: testMaxSpace}, db, blob.NewMemory(), logger)
	if err != nil {
		t.Fatal(err)
	}
	m := obs.NewMetrics()
	backend := &fakeBackend{}
	var pkgSvc *packages.Service
	if pkgs != nil {
		pkgSvc = pkgs(db, data)
	}
	mgr := runs.New(runs.Config{Image: "nbsandbox-runner:test", Concurrency: 2, Timeout: 10 * time.Second, LogCap: 1 << 20,
		Retention: 24 * time.Hour, DependencyCheck: "warn",
		Limits: isolation.Limits{MemoryBytes: 2 << 30, NanoCPUs: 1e9, PIDs: 256, TmpfsBytes: 256 << 20, StopGrace: 50 * time.Millisecond}},
		runs.Deps{DB: db, Spaces: svc, Backend: backend, Metrics: m, Log: logger, Packages: pkgSvc,
			ImageID: func() string { return "sha256:runner-test" }})
	if err := mgr.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	mgr.SetDockerUp(true)
	t.Cleanup(func() { mgr.Shutdown(0) })
	shutdown := make(chan struct{})
	authn := &auth.Authenticator{Users: us, Limiter: auth.NewLoginLimiter(5, time.Minute)}
	if idp != nil {
		authn.OIDC = idp.Verifier(t)
	}
	sess := sessions.New(sessions.Config{Enabled: true, Image: "nbsandbox-runner:test", Idle: time.Hour, Max: 8 * time.Hour,
		WriteBack: time.Hour, Retention: time.Hour, PerUser: 2, PerWorker: 4, MaxMessage: 1 << 20, WorkerID: "w1",
		Tick: 50 * time.Millisecond, StartTimeout: 5 * time.Second},
		sessions.Deps{DB: db, Spaces: svc, Backend: &sessiontest.Backend{}, Log: logger})
	if err := sess.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Shutdown(context.Background()) })
	rec := audit.New(audit.Config{Enabled: true, Retention: time.Hour, Downloads: true}, db, logger, m.AuditFailures)
	builtin, err := secrets.NewBuiltin(base64.StdEncoding.EncodeToString(bytes.Repeat([]byte("k"), 32)), db)
	if err != nil {
		t.Fatal(err)
	}
	conns := connections.New(connections.Deps{DB: db, Secrets: builtin, Allowed: connections.NewAllowed([]string{"*.internal"}), Log: logger})
	sched := schedules.New(schedules.Config{Enabled: true, MaxPerSpace: 20, MaxPerCreator: 100},
		schedules.Deps{DB: db, Spaces: svc, Runs: mgr, Audit: rec, Log: logger})
	deps := Deps{Connections: conns, Schedules: sched, Auth: authn, Users: us, Health: health, Metrics: m, Logger: logger, Spaces: svc, MaxUpload: testMaxSpace + 64<<10, Audit: rec,
		Images: images.NewCatalog("nbsandbox-runner:test", images.Entry{Name: "docs", Ref: testImageRef, Description: "Documents",
			Scope: "nbsandbox.image.docs"}),
		Runs: mgr, Sessions: sess, Shutdown: shutdown, StreamHeartbeat: 50 * time.Millisecond, Runtime: func(string) (RuntimeInfo, error) {
			var ri RuntimeInfo
			ri.Image.Ref, ri.PythonVersion, ri.Packages, ri.Runtime = "nbsandbox-runner:test", "3.13.18", map[string]string{"pandas": "3.1.1"}, "runc"
			return ri, nil
		},
		Workers: func(ctx context.Context) ([]compute.Worker, error) {
			return compute.Workers(ctx, db, time.Minute, time.Now())
		},
	}
	return testEnv{handler: checkSpec(t, NewHandler(deps), nil), logs: &logs, metrics: m, ready: &ready, spaces: svc, deps: deps, runs: mgr, backend: backend,
		shutdown: shutdown, db: db}
}

func (e testEnv) do(method, path string, body io.Reader, user, pass string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, body)
	if user != "" {
		req.SetBasicAuth(user, pass)
	}
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)
	return rec
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder) ErrorDetail {
	t.Helper()
	var b ErrorBody
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("not a JSON error body: %q", rec.Body.String())
	}
	return b.Error
}

// No or wrong credentials → 401.
func TestV1RequiresAuth(t *testing.T) {
	e := newEnv(t)
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"none":  e.do(http.MethodGet, "/v1/spaces", nil, "", ""),
		"wrong": e.do(http.MethodGet, "/v1/spaces", nil, "alice", "nope"),
	} {
		if rec.Code != http.StatusUnauthorized || decodeError(t, rec).Code != CodeUnauthorized {
			t.Errorf("%s: code %d body %s", name, rec.Code, rec.Body)
		}
	}
	// Authenticated, unknown endpoint → JSON 404 (unauthenticated it is 401,
	// so unknown paths reveal nothing).
	if rec := e.do(http.MethodGet, "/v1/nope", nil, "", ""); rec.Code != http.StatusUnauthorized {
		t.Fatalf("unknown path without auth: %d", rec.Code)
	}
	rec := e.do(http.MethodGet, "/v1/nope", nil, "alice", "alice-password")
	if rec.Code != http.StatusNotFound || decodeError(t, rec).Code != CodeNotFound {
		t.Fatalf("authenticated: code %d body %s", rec.Code, rec.Body)
	}
}

// Too many failed sign-ins: 429 too_many_requests with Retry-After, before
// the password is checked.
func TestFailedSignInsAreLimited(t *testing.T) {
	e := newEnv(t)
	for i := range 5 {
		if rec := e.do(http.MethodGet, "/v1/spaces", nil, "alice", "guess"); rec.Code != http.StatusUnauthorized {
			t.Fatalf("failure %d: %d", i, rec.Code)
		}
	}
	rec := e.do(http.MethodGet, "/v1/spaces", nil, "alice", "alice-password")
	if rec.Code != http.StatusTooManyRequests || decodeError(t, rec).Code != CodeTooManyRequests || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("after 5 failures: %d %s %v", rec.Code, rec.Body, rec.Header())
	}
}

func TestOperationalEndpointsNeedNoAuth(t *testing.T) {
	e := newEnv(t)
	for _, p := range []string{"/healthz", "/readyz", "/metrics"} {
		if rec := e.do(http.MethodGet, p, nil, "", ""); rec.Code != http.StatusOK {
			t.Errorf("%s: code %d", p, rec.Code)
		}
	}
}

// Readiness follows the docker check; liveness doesn't.
func TestReadinessFollowsChecks(t *testing.T) {
	e := newEnv(t)
	*e.ready = false
	if rec := e.do(http.MethodGet, "/readyz", nil, "", ""); rec.Code != http.StatusServiceUnavailable ||
		!strings.Contains(rec.Body.String(), "docker unreachable") {
		t.Fatalf("readyz while down: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(http.MethodGet, "/healthz", nil, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("healthz while down: %d", rec.Code)
	}
	*e.ready = true
	if rec := e.do(http.MethodGet, "/readyz", nil, "", ""); rec.Code != http.StatusOK {
		t.Fatalf("readyz after recovery: %d", rec.Code)
	}
}

func TestUnknownPathIsJSON404(t *testing.T) {
	rec := newEnv(t).do(http.MethodGet, "/nope", nil, "", "")
	if rec.Code != http.StatusNotFound || decodeError(t, rec).Code != CodeNotFound {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
}

func TestRequestIDAndAccessLog(t *testing.T) {
	e := newEnv(t)
	req := httptest.NewRequest(http.MethodGet, "/v1/nope", nil)
	req.SetBasicAuth("alice", "alice-password")
	req.Header.Set("X-Request-ID", "test-123")
	rec := httptest.NewRecorder()
	e.handler.ServeHTTP(rec, req)

	if rec.Header().Get("X-Request-ID") != "test-123" {
		t.Fatalf("request id not echoed: %q", rec.Header().Get("X-Request-ID"))
	}
	logs := e.logs.String()
	for _, want := range []string{`"request_id":"test-123"`, `"user":"alice"`, `"status":404`, `"path":"/v1/nope"`} {
		if !strings.Contains(logs, want) {
			t.Errorf("access log missing %s: %s", want, logs)
		}
	}
	if strings.Contains(logs, "alice-password") || strings.Contains(logs, "Basic ") {
		t.Fatalf("access log leaked credentials: %s", logs)
	}

	// A generated ID when the client sends none.
	if id := e.do(http.MethodGet, "/healthz", nil, "", "").Header().Get("X-Request-ID"); len(id) != 16 {
		t.Fatalf("generated request id %q", id)
	}
}

func TestRequestMetricUsesRoutePattern(t *testing.T) {
	e := newEnv(t)
	e.do(http.MethodGet, "/healthz", nil, "", "")
	rec := e.do(http.MethodGet, "/metrics", nil, "", "")
	if !strings.Contains(rec.Body.String(), `nbsandbox_http_requests_total{code="200",route="GET /healthz"} 1`) {
		t.Fatalf("metric not labelled by pattern:\n%s", grep(rec.Body.String(), "nbsandbox_http_requests_total"))
	}
}

func TestPanicBecomes500(t *testing.T) {
	var logs bytes.Buffer
	h := recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/x", nil)
	req = req.WithContext(obs.WithLogger(req.Context(), slog.New(slog.NewJSONHandler(&logs, nil))))
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || decodeError(t, rec).Code != CodeInternal {
		t.Fatalf("code %d body %s", rec.Code, rec.Body)
	}
	if !strings.Contains(logs.String(), "boom") {
		t.Fatal("panic not logged")
	}
}

func TestBodyLimit(t *testing.T) {
	h := limitBody(DefaultMaxBody, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.ReadAll(r.Body); err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				WriteError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, "too large")
				return
			}
		}
		w.WriteHeader(http.StatusOK)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/x", strings.NewReader(strings.Repeat("x", DefaultMaxBody+1))))
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("code %d", rec.Code)
	}
}

func grep(s, sub string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, sub) {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}
