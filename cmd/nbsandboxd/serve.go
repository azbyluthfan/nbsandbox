// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	goruntime "runtime"
	"sync"
	"syscall"
	"time"

	"golang.org/x/sys/unix"

	"github.com/azbyluthfan/nbsandbox/internal/api"
	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/blob/azstore"
	"github.com/azbyluthfan/nbsandbox/internal/blob/s3store"
	"github.com/azbyluthfan/nbsandbox/internal/completions"
	"github.com/azbyluthfan/nbsandbox/internal/compute"
	"github.com/azbyluthfan/nbsandbox/internal/config"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/gateway"
	"github.com/azbyluthfan/nbsandbox/internal/grpcapi"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/obs"
	"github.com/azbyluthfan/nbsandbox/internal/packages"
	"github.com/azbyluthfan/nbsandbox/internal/runs"
	"github.com/azbyluthfan/nbsandbox/internal/schedules"
	"github.com/azbyluthfan/nbsandbox/internal/sessions"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
	"github.com/azbyluthfan/nbsandbox/internal/ui"
	"github.com/azbyluthfan/nbsandbox/internal/uiauth"
)

// minFreeDisk is the free space below which the data directory is not ready.
const minFreeDisk = 512 << 20

// serveOptions lets tests observe and stop the service.
type serveOptions struct {
	getenv     func(string) string
	logOut     io.Writer
	onListen   func(addr string) // called once the API listener is open
	onUIListen func(addr string) // called once the web UI listener is open
	storage    pingStore         // tests: instead of the configured object storage
}

func serve(args []string) error {
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	return run(ctx, args, serveOptions{getenv: os.Getenv, logOut: os.Stderr})
}

// run starts the service and blocks until ctx is cancelled (a signal in
// production), then shuts down gracefully.
func run(ctx context.Context, args []string, opt serveOptions) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	configPath := fs.String("config", opt.getenv("NBSANDBOX_CONFIG"), "settings.yaml path (env NBSANDBOX_CONFIG)")
	if err := fs.Parse(args); err != nil {
		return err
	}

	// 1. Configuration: invalid settings stop the service before anything starts.
	cfg, err := config.Load(*configPath, opt.getenv)
	if err != nil {
		return fmt.Errorf("configuration:\n%w", err)
	}
	logger, err := obs.NewLogger(opt.logOut, cfg.LogLevel)
	if err != nil {
		return err
	}
	logger.Info("nbsandboxd starting", "version", version, "listen", cfg.Listen, "data_dir", cfg.DataDir,
		"docker_host", cfg.Docker.Host, "runtime", runtimeName(cfg.Docker.Runtime), "image", cfg.Docker.Image)

	catalog := newCatalog(cfg)
	for _, e := range catalog.List()[1:] {
		logger.Info("catalog image", "name", e.Name, "ref", e.Ref, "scope", e.Scope, "trusted", e.Trusted)
	}
	for _, w := range cfg.ImageWarnings() {
		logger.Warn(w)
	}

	// 2. Data directory and database.
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	if err := checkWritable(cfg.DataDir); err != nil {
		return err
	}
	db, err := store.Open(ctx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()

	blobs := opt.storage
	if blobs == nil {
		if blobs, err = openStorage(ctx, cfg.Storage); err != nil {
			return err
		}
	}
	logger.Info("object storage ready", "kind", cfg.Storage.Kind)
	owners := map[string]spaces.OwnerLimits{}
	for _, o := range cfg.Quotas.Owners {
		owners[o.Owner] = spaces.OwnerLimits{MaxSpaces: o.MaxSpaces, MaxSpaceBytes: int64(o.MaxSpaceBytes)}
	}
	// Each caller's groups as last seen, for roles granted to groups
	// (checks without a request use them while auth.groups_max_age allows).
	groups := &auth.Groups{Store: db, MaxAge: cfg.Auth.GroupsMaxAge, Log: logger}
	spaceSvc, err := spaces.New(spaces.Config{
		DataDir: cfg.DataDir, MaxFile: int64(cfg.Uploads.MaxFile), MaxSpace: int64(cfg.Uploads.MaxSpace),
		MaxSpaces: cfg.Quotas.MaxSpaces, Owners: owners, IdempotencyWindow: cfg.Runs.IdempotencyWindow,
		DefaultExpiry: cfg.Spaces.DefaultExpiry, MaxExpiry: cfg.Spaces.MaxExpiry, MinExpiry: cfg.Spaces.MinExpiry,
		Groups: groups, GroupProviders: cfg.GroupProviders(),
		CheckImage: catalog.CheckChoice,
	}, db, blobs, logger)
	if err != nil {
		return err
	}

	// 3. Authentication: users.yaml (basic auth and the web UI) and/or
	// bearer tokens from an OpenID Connect provider.
	authn := &auth.Authenticator{Log: logger, Groups: groups}
	var users *auth.Users
	if cfg.UsersFile != "" && cfg.NeedsUsers() {
		if users, err = auth.LoadUsers(cfg.UsersFile); err != nil {
			return err
		}
		logger.Info("users loaded", "count", users.Count(), "basic_auth", cfg.Auth.BasicEnabled())
		if demo := users.DemoUsers(); len(demo) > 0 {
			logger.Warn("the users file has the repository's demo users, whose passwords are public: for local development only, never deploy them",
				"users", demo, "file", cfg.UsersFile)
		}
	}
	// One login limiter for every way to send a users.yaml password (basic
	// auth on the API, the web UI's sign-in form).
	limiter := auth.NewLoginLimiter(cfg.Auth.LoginLimit.Allowance())
	if cfg.Auth.BasicEnabled() {
		authn.Users = users
		authn.Limiter = limiter
		authn.LimitByAddress = cfg.Auth.ByAddress()
	}
	if authn.TrustedProxies, err = auth.NewTrustedProxies(cfg.Auth.TrustedProxies); err != nil {
		return err // validated at load; kept for safety
	}
	if cfg.Auth.OIDC != nil {
		if authn.OIDC, err = auth.NewVerifier(*cfg.Auth.OIDC, nil); err != nil {
			return err
		}
		logger.Info("bearer tokens accepted", "issuer", cfg.Auth.OIDC.Issuer, "audience", cfg.Auth.OIDC.Audience,
			"introspection", cfg.Auth.OIDC.Introspection != nil)
	}

	// 4. The backend (Docker or Kubernetes), on processes that run
	// notebooks. Unreachable is fine; a missing configured runtime is not.
	metrics := obs.NewMetrics()
	id := workerID(cfg)
	logger.Info("role", "role", cfg.Role, "worker_id", id, "backend", cfg.Backend)
	if m := cfg.WorkerMemory(); m > 0 && cfg.Executes() {
		logger.Info("runs fit in the worker's memory", "concurrency", cfg.Runs.Concurrency, "worker_memory", config.Size(m).String())
	}
	var (
		sup      backendSupervisor
		backend  isolation.Backend
		onChange = func(bool) {} // set once the run manager exists
	)
	dockerChanged := make(chan struct{}, 1)
	upChanged := func(up bool) {
		onChange(up)
		select { // tell the API nodes now
		case dockerChanged <- struct{}{}:
		default:
		}
	}
	if cfg.Executes() {
		var closeBackend func()
		var err error
		backend, sup, closeBackend, err = newBackend(cfg, id, catalog.Refs(), logger, metrics, upChanged)
		if err != nil {
			return err
		}
		defer closeBackend()
	}

	// 5. Runs. The supervisor tells the manager when Docker comes and goes:
	// the queue pauses while it's down, and leftovers are reconciled when it
	// returns. An API node learns about the workers from the database.
	// The default size's limits (every session's, and a run's that names
	// no size), and each size's (limits.sizes).
	def := cfg.Limits.Of(cfg.Limits.DefaultSize)
	limits := isolationLimits(cfg, def)
	sizes := map[string]runs.Size{}
	for name := range cfg.Limits.Sizes {
		l := cfg.Limits.Of(name)
		sizes[name] = runs.Size{Limits: isolationLimits(cfg, l), Timeout: l.Timeout}
	}
	runDeps := runs.Deps{DB: db, Spaces: spaceSvc, Backend: backend, Metrics: metrics, Log: logger}
	conns, err := newConnections(cfg, db, logger, groups)
	if err != nil {
		return fmt.Errorf("connections: %w", err)
	}
	// The audit log, made before any worker starts: writes through runs'
	// fetchers are recorded there too.
	recorder := audit.New(audit.Config{Enabled: cfg.Audit.Enabled, Retention: cfg.Audit.Retention, Downloads: cfg.Audit.Downloads},
		db, logger, metrics.AuditFailures)
	runDeps.Audit = recorder // the spaces the cleanup deletes because they expired
	if conns != nil {
		conns.SetAudit(recorder)
		runDeps.Data = conns
	}
	comps := completions.NewPublisher(context.WithoutCancel(ctx), blobs, logger)
	pubs := newImagePublishers(context.WithoutCancel(ctx), blobs, comps, logger)
	runtime := func(name string) (api.RuntimeInfo, error) { //nolint:contextcheck // the index is stored under the publisher's own (process) context
		e, ok := catalog.Get(name)
		if !ok {
			return api.RuntimeInfo{}, &images.UnknownError{Name: name}
		}
		st := sup.Status()
		base, err := runtimeInfo(cfg, st, comps)
		if err != nil || e.Name == images.Default {
			return base, err
		}
		s := st.StateOf(e.Ref)
		w := workerImage{ID: s.Image.ID, RepoDigests: s.Image.RepoDigests, Manifest: s.Manifest, Completions: pubs.ref(st, e.Ref)}
		if s.Err != nil {
			w.Err = s.Err.Error()
		}
		return imageRuntime(base, e, w)
	}
	chooser := &images.Chooser{
		Catalog:    catalog,
		SpaceImage: db.SpaceImage,
		HasRequirements: func(ctx context.Context, spaceID string) bool {
			return spaceSvc.HasFile(ctx, spaceID, images.RequirementsFile)
		},
	}
	if sup != nil {
		runDeps.Manifest = func() *deps.Manifest { return sup.Status().Manifest }
		runDeps.ImageID = func() string { return sup.Status().Image.ID }
		chooser.State = func(ref string) isolation.ImageState { return sup.Status().StateOf(ref) }
		if w, ok := sup.(isolation.ImageWanter); ok {
			chooser.Want = w.Want
		}
	} else {
		workers := &workerView{db: db, within: cfg.Runs.Lease, catalog: catalog}
		runDeps.Manifest, runDeps.Available, runtime = workers.Manifest, workers.Available, workers.Runtime
		runDeps.ImageID = workers.ImageID
		chooser.State = workers.ImageState
	}
	runDeps.Images = chooser
	// Package sets: every node computes their keys; workers on Docker build
	// them.
	var builder isolation.PackageBuilder
	if pb, ok := backend.(isolation.PackageBuilder); ok && cfg.Executes() {
		builder = pb
	}
	pkgs := packages.New(packages.Config{
		Enabled: cfg.Packages.Enabled, IndexURL: cfg.Packages.IndexURL, Allowed: cfg.Packages.Allowed,
		MaxSize: int64(cfg.Packages.MaxSize), BuildTimeout: cfg.Packages.BuildTimeout, Retention: cfg.Packages.Retention,
		CacheSize: int64(cfg.Packages.CacheSize), BuilderImage: cfg.Packages.BuilderImage, Network: cfg.Packages.Network,
		Runtime: cfg.Docker.Runtime, Limits: limits, DataDir: cfg.DataDir, WorkerID: id, Platform: "linux/" + goruntime.GOARCH,
		Gateway: buildGateway(cfg),
	}, db, blobs, builder, logger)
	runDeps.Packages = pkgs
	if cfg.Packages.Enabled {
		logger.Info("custom packages per space", "index", cfg.Packages.IndexURL, "allowed", len(cfg.Packages.Allowed),
			"builds_here", builder != nil, "builder_image", cfg.Packages.BuilderImage, "network", cfg.Packages.Network)
	}
	mgr := runs.New(runs.Config{
		Image: cfg.Docker.Image, Runtime: runtimeLabel(cfg), Limits: limits, Timeout: def.Timeout, SampleEvery: sampleEvery(cfg),
		Sizes: sizes, DefaultSize: cfg.Limits.DefaultSize,
		Concurrency: cfg.Runs.Concurrency, WorkerMemory: cfg.WorkerMemory(), LogCap: int64(cfg.Limits.LogCap), Retention: cfg.Runs.Retention,
		DependencyCheck: cfg.Runs.DependencyCheck, MaxParameters: int64(cfg.Runs.MaxParameters),
		MaxOutput: int64(cfg.Runs.MaxOutput), EventRetention: cfg.Runs.EventRetention,
		IdempotencyWindow: cfg.Runs.IdempotencyWindow, RetentionEvery: cfg.Runs.CleanupEvery,
		WorkerID: id, NoExecute: !cfg.Executes(), SharedWorkers: cfg.Role != config.RoleAll, Lease: cfg.Runs.Lease,
		RequireSchemas: cfg.Functions.RequireSchemas,
		MaxRuns:        cfg.Quotas.MaxRuns, MaxCalls: cfg.Quotas.MaxCalls, RunLimits: runLimits(cfg),
	}, runDeps)
	// Interactive sessions: held by workers whose backend runs them.
	var sessBackend isolation.SessionBackend
	if sb, ok := backend.(isolation.SessionBackend); ok && cfg.Executes() {
		sessBackend = sb
	}
	if cfg.Sessions.Enabled && !cfg.SessionsOn() {
		logger.Warn("interactive sessions are off: with API and worker processes, set sessions.secret (NBSANDBOX_SESSIONS_SECRET), the same on every process")
	}
	sess := sessions.New(sessions.Config{
		Enabled: cfg.SessionsOn(), Image: cfg.Docker.Image, Runtime: runtimeLabel(cfg), Limits: limits, Secret: cfg.Sessions.Secret,
		Idle: cfg.Sessions.Idle, Max: cfg.Sessions.Max, WriteBack: cfg.Sessions.WriteBack, Retention: cfg.Sessions.Retention,
		PerUser: cfg.Sessions.PerUser, PerWorker: cfg.Sessions.PerWorker, MaxMessage: int64(cfg.Sessions.MaxMessage),
		WorkerID: id, NoExecute: !cfg.Executes(), Shared: cfg.Role != config.RoleAll,
		CredentialsReplaceable: cfg.Backend == "kubernetes",
	}, sessions.Deps{
		DB: db, Spaces: spaceSvc, Backend: sessBackend, Log: logger, Data: sessionData(conns), Images: chooser,
		Packages: sessionPackages(pkgs, spaceSvc, runDeps.ImageID),
		Draining: func() bool {
			d, err := db.GetDrain(context.WithoutCancel(ctx))
			return err == nil && d.Draining
		},
		Workers: func(ctx context.Context) ([]store.Worker, error) { return db.LiveWorkers(ctx, 3*cfg.Runs.Lease) },
	})
	if err := spaceSvc.CheckConsistency(ctx); err != nil {
		return err
	}
	if err := mgr.Start(ctx); err != nil {
		return err
	}
	go pkgs.Run(ctx) // builds only on a worker with package sets on
	// The compute view's samples: what this worker's runs and sessions use
	// (backends that can say; docs/project/plan-compute-view.md).
	usage := func() compute.Totals { return compute.Totals{} }
	if r, ok := backend.(isolation.UsageReader); ok && cfg.Executes() {
		sampler := &compute.Sampler{Reader: r, Runs: mgr.Holding, RunLimits: mgr.HeldLimits, Sessions: sess.HeldIDs, Store: db, Limits: limits, Log: logger,
			Every: sampleEvery(cfg), Thin: time.Hour, Now: time.Now}
		go sampler.Run(ctx)
		usage = sampler.Totals
	}
	if err := sess.Start(ctx); err != nil {
		return err
	}
	if sess.Holds() {
		go db.Listen(context.WithoutCancel(ctx), logger, func(string, string) { sess.Wake() }, store.ChanSessions)
		logger.Info("interactive sessions", "idle", cfg.Sessions.Idle, "max", cfg.Sessions.Max,
			"per_user", cfg.Sessions.PerUser, "per_worker", cfg.Sessions.PerWorker)
	}
	// The background work outlives the signal: it stops only after the
	// graceful shutdown below, so it doesn't inherit ctx's cancellation.
	bg := context.WithoutCancel(ctx)
	supCtx, stopSup := context.WithCancel(bg)
	defer stopSup()
	checks := []obs.Checker{
		obs.CheckFunc{CheckName: "db", Fn: db.Ping},
		obs.CheckFunc{CheckName: "storage", Fn: blobs.Ping},
		obs.CheckFunc{CheckName: "data_dir", Fn: func(context.Context) error { return checkDataDir(cfg.DataDir) }},
	}
	var published chan struct{}
	if sup != nil {
		onChange = mgr.SetDockerUp
		if err := sup.CheckStartup(ctx); err != nil {
			return err
		}
		go sup.Run(supCtx)
		if w, ok := sup.(isolation.ImageWanter); ok && cfg.Executes() {
			go wantVersionImages(supCtx, db.FunctionImageRefs, catalog, w, logger)
		}
		checks = append(checks,
			obs.CheckFunc{CheckName: "docker", Fn: sup.DockerCheck},
			obs.CheckFunc{CheckName: "runner_image", Fn: runnerImageCheck(sup)},
			obs.CheckFunc{CheckName: "runtime", Fn: sup.RuntimeCheck})
		if cfg.Executes() { // a single process too: the compute view lists it
			published = make(chan struct{})
			go func() {
				defer close(published)
				publishWorker(supCtx, db, id, sessionAddr(cfg, sess, id), cfg, sup, pubs, usage, dockerChanged, logger)
			}()
		}
	}

	// 6. HTTP. Closing shuttingDown ends open log streams with a final event,
	// so they don't hold up the HTTP shutdown.
	shuttingDown := make(chan struct{})
	health := obs.NewHealth(3*time.Second, checks...)
	go recorder.Run(ctx, cfg.Runs.CleanupEvery)
	// Schedules (docs/use/schedules.md): API nodes fire them; off
	// (schedules.enabled: false), they can still be listed, paused and
	// deleted, and none fires.
	var sched *schedules.Service
	if cfg.Serves() {
		sched = schedules.New(schedules.Config{Enabled: cfg.Schedules.Enabled, MinInterval: cfg.Schedules.MinInterval,
			MaxPerSpace: cfg.Schedules.MaxPerSpace, MaxPerCreator: cfg.Schedules.MaxPerCreator, Poll: cfg.Schedules.Poll},
			schedules.Deps{DB: db, Spaces: spaceSvc, Runs: mgr, Audit: recorder, Log: logger})
		if cfg.Schedules.Enabled {
			sched.Start(ctx)
		}
	}
	deps := api.Deps{
		Connections: conns,
		Schedules:   sched,
		Auth:        authn, Users: users, Health: health, Metrics: metrics, Logger: logger, Spaces: spaceSvc, Audit: recorder,
		MaxUpload:  int64(cfg.Uploads.MaxSpace) + 1<<20, // quota plus multipart overhead
		MaxRunBody: int64(cfg.Runs.MaxParameters) + 64<<10,
		Runs:       mgr,
		Sessions:   sess,
		Shutdown:   shuttingDown,
		Runtime:    runtime,
		Images:     catalog,
		Workers: func(ctx context.Context) ([]compute.Worker, error) {
			return compute.Workers(ctx, db, 3*cfg.Runs.Lease, time.Now())
		},
		Completions: func(ctx context.Context, ref completions.Ref) (io.ReadCloser, error) {
			return completions.Open(ctx, blobs, ref)
		},
	}
	var closeOnce sync.Once
	newServer := func(h http.Handler) *http.Server {
		s := &http.Server{
			Handler: h,
			// No ReadTimeout/WriteTimeout: uploads and SSE streams are
			// long-lived; handlers set their own deadlines.
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
			MaxHeaderBytes:    64 << 10,
			// Requests must not be cancelled by the shutdown signal itself;
			// Shutdown lets them finish.
			BaseContext: func(net.Listener) context.Context { return bg },
			ErrorLog:    slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		}
		// gRPC needs HTTP/2; without TLS here (the proxy in front terminates it).
		s.Protocols = new(http.Protocols)
		s.Protocols.SetHTTP1(true)
		s.Protocols.SetHTTP2(true)
		s.Protocols.SetUnencryptedHTTP2(true)
		s.RegisterOnShutdown(func() { closeOnce.Do(func() { close(shuttingDown) }) })
		return s
	}
	serveErr := make(chan error, 2)
	listen := func(addr string, s *http.Server, name string, hook func(string)) error {
		ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		go func() { serveErr <- s.Serve(ln) }()
		logger.Info(name+" listening", "addr", ln.Addr().String())
		if hook != nil {
			hook(ln.Addr().String())
		}
		return nil
	}
	handler := withGRPC(api.NewHandler(deps), grpcapi.Handler(grpcapi.Deps{
		Auth: authn, Spaces: spaceSvc, Runs: mgr, Runtime: runtime, Images: catalog, Logger: logger, Shutdown: shuttingDown,
		Completions: deps.Completions, Audit: recorder, Sessions: sess, Connections: conns, Workers: deps.Workers,
		Schedules: sched,
	}))
	if !cfg.Serves() {
		handler = workerHandler(health, metrics)
	}
	srv := newServer(handler)
	if err := listen(cfg.Listen, srv, "nbsandboxd", opt.onListen); err != nil {
		return err
	}
	// The optional web UI on its own listener, with or without sign-in.
	var uiSrv *http.Server
	if cfg.UI.Enabled && cfg.Serves() {
		sessions, err := uiauth.New(cfg.UI.SignIn(), uiauth.Deps{
			Store: db, Verifier: authn.OIDC, Log: logger, Audit: recorder, Groups: groups,
			Basic: &auth.Authenticator{Users: users, Limiter: limiter, LimitByAddress: cfg.Auth.ByAddress(),
				TrustedProxies: authn.TrustedProxies, Log: logger},
		})
		if err != nil {
			return err
		}
		if sessions == nil {
			if !config.IsLoopback(cfg.UI.Listen) {
				logger.Warn("the web UI has no sign-in (ui.auth: none) and listens beyond loopback: anyone who reaches it acts as any user",
					"addr", cfg.UI.Listen)
			}
		} else {
			go sessions.Run(ctx, 10*time.Minute)
			logger.Info("web UI sign-in", "auth", cfg.UI.Auth, "public_url", cfg.UI.PublicURL)
		}
		uiSrv = newServer(api.NewUIHandler(deps, ui.Static(), sessions))
		if err := listen(cfg.UI.Listen, uiSrv, "web UI", opt.onUIListen); err != nil {
			return err
		}
	}

	// A worker of a cluster serves its sessions to the API nodes on an
	// internal listener (authenticated with the shared secret).
	var sessSrv *http.Server
	if cfg.Role == config.RoleWorker && sess.Holds() {
		sessSrv = newServer(sess.InternalHandler())
		if err := listen(cfg.Sessions.Listen, sessSrv, "sessions (internal)", nil); err != nil {
			return err
		}
	}

	// 7. Run until a signal, then shut down gracefully.
	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}
	logger.Info("shutting down", "grace", cfg.ShutdownGrace.String())
	shutdownCtx, cancel := context.WithTimeout(bg, 15*time.Second)
	defer cancel()
	// Stop accepting requests, then stop dequeuing, wait up to the grace
	// period for active runs, and stop the rest as interrupted. Open log
	// streams get a final event.
	for _, s := range []*http.Server{srv, uiSrv, sessSrv} {
		if s == nil {
			continue
		}
		if err := s.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
			logger.Warn("http shutdown", "error", err)
		}
	}
	if sched != nil {
		sched.Stop() // no fire is left half-submitted; a pending one is taken again
	}
	mgr.Shutdown(cfg.ShutdownGrace)
	sess.Shutdown(shutdownCtx) // sessions keep running; the next start re-attaches
	stopSup()
	if published != nil {
		<-published
	}
	logger.Info("nbsandboxd stopped")
	return nil
}

// runtimeInfo is GET /v1/runtime: the image nbsandboxd actually runs, read from
// Docker, and the limits in effect.
func runtimeInfo(cfg config.Settings, st isolation.Status, comps *completions.Publisher) (api.RuntimeInfo, error) {
	if !st.Up || st.Manifest == nil {
		return api.RuntimeInfo{}, runs.ErrDockerUnavailable
	}
	var info api.RuntimeInfo
	info.Image.Name, info.Image.Ref, info.Image.ID, info.Image.RepoDigests = images.Default, cfg.Docker.Image, st.Image.ID, st.Image.RepoDigests
	if info.Image.RepoDigests == nil {
		info.Image.RepoDigests = []string{}
	}
	info.PythonVersion = st.Manifest.PythonVersion
	info.Packages = st.Manifest.Distributions
	info.Modules = st.Manifest.Modules()
	info.Runtime = runtimeLabel(cfg)
	info.Docker.Version, info.Docker.OperatingSystem = st.Info.ServerVersion, st.Info.OperatingSystem
	runtimeLimits := func(l config.Limits) api.RuntimeLimits {
		return api.RuntimeLimits{
			MemoryBytes: int64(l.Memory), CPUs: l.CPUs, PIDs: l.PIDs,
			TmpBytes: int64(l.TmpSize), TimeoutSeconds: l.Timeout.Seconds(), LogBytes: int64(l.LogCap),
			MaxFileBytes: int64(cfg.Uploads.MaxFile), MaxSpaceBytes: int64(cfg.Uploads.MaxSpace), Concurrency: cfg.Runs.Concurrency,
		}
	}
	info.Limits = runtimeLimits(cfg.Limits.Of(cfg.Limits.DefaultSize))
	if len(cfg.Limits.Sizes) > 0 {
		info.DefaultSize, info.Sizes = cfg.Limits.DefaultSize, map[string]api.RuntimeLimits{}
		for name := range cfg.Limits.Sizes {
			info.Sizes[name] = runtimeLimits(cfg.Limits.Of(name))
		}
	}
	if comps != nil {
		info.Completions = comps.Ref(st.Completions)
	}
	return info, nil
}

func runtimeName(r string) string {
	if r == "" {
		return "runc (default)"
	}
	return r
}

// checkWritable fails startup if the data directory cannot be written.
func checkWritable(dir string) error {
	f, err := os.CreateTemp(dir, ".write-check-*")
	if err != nil {
		return fmt.Errorf("data dir %s is not writable: %w", dir, err)
	}
	name := f.Name()
	_ = f.Close()
	return os.Remove(name)
}

// checkDataDir is the "data_dir" readiness check: present, a directory, and
// with enough free space.
func checkDataDir(dir string) error {
	info, err := os.Stat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s is not a directory", dir)
	}
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return err
	}
	free := st.Bavail * uint64(st.Bsize) //nolint:gosec,unconvert // Bsize type differs per OS; never negative
	if free < minFreeDisk {
		return fmt.Errorf("only %d MiB free in %s (need %d MiB)", free>>20, dir, minFreeDisk>>20)
	}
	return nil
}

// pingStore is a blob store that can report whether it is reachable.
type pingStore interface {
	blob.Store
	Ping(context.Context) error
}

// openStorage connects to the configured object storage. Its settings may
// hold secrets (keys, connection strings), so errors never include them.
func openStorage(ctx context.Context, st config.Storage) (pingStore, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	switch st.Kind {
	case "s3":
		return s3store.New(ctx, st.S3)
	case "azure":
		return azstore.New(ctx, st.Azure)
	}
	return nil, fmt.Errorf("storage.kind %q is not s3 or azure", st.Kind)
}

// runtimeLabel names what isolates runs: the Docker runtime, or the
// Kubernetes RuntimeClass ("runc" when neither is set).
func runtimeLabel(cfg config.Settings) string {
	switch {
	case cfg.Backend == "kubernetes" && cfg.Kubernetes.RuntimeClass != "":
		return cfg.Kubernetes.RuntimeClass
	case cfg.Backend != "kubernetes" && cfg.Docker.Runtime != "":
		return cfg.Docker.Runtime
	}
	return "runc"
}

// runLimits are quotas.owners' run limits, by caller ID.
func runLimits(cfg config.Settings) map[string]runs.RunLimits {
	out := map[string]runs.RunLimits{}
	for _, o := range cfg.Quotas.Owners {
		if o.MaxRuns != 0 || o.MaxCalls != 0 {
			out[o.Owner] = runs.RunLimits{MaxRuns: o.MaxRuns, MaxCalls: o.MaxCalls}
		}
	}
	return out
}

// isolationLimits are a size's limits, as the backends take them.
func isolationLimits(cfg config.Settings, l config.Limits) isolation.Limits {
	return isolation.Limits{
		MemoryBytes: int64(l.Memory), NanoCPUs: int64(l.CPUs * 1e9), PIDs: l.PIDs,
		TmpfsBytes: int64(l.TmpSize), ShmBytes: int64(l.ShmSize), LogBytes: int64(l.LogCap),
		StopGrace: cfg.Runs.StopGrace,
	}
}

// buildGateway gives a Kubernetes package build the egress gateway's
// address and a token for the package index's hosts only (nil on Docker,
// or without connections: the gateway is theirs).
func buildGateway(cfg config.Settings) func(string, time.Time) (string, string) {
	if cfg.Backend != "kubernetes" || !cfg.Connections.Enabled || !cfg.Packages.Enabled {
		return nil
	}
	key, err := config.GatewayKey(cfg.Connections.Gateway.Key)
	if err != nil {
		return nil // newConnections refuses to start without it
	}
	hosts := cfg.Packages.BuildHosts()
	return func(id string, exp time.Time) (string, string) {
		return cfg.Connections.Gateway.Address, gateway.Sign(key, gateway.Claims{Run: "build-" + id, Allow: hosts, Exp: exp.Unix()})
	}
}
