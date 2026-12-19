// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/contract"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/logs"
	"github.com/azbyluthfan/nbsandbox/internal/obs"
	"github.com/azbyluthfan/nbsandbox/internal/packages"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Errors the API maps to status codes.
var (
	ErrDockerUnavailable = errors.New("docker is unavailable; try again later")        // 503
	ErrSpaceBusy         = errors.New("the space already has a queued or running run") // 409
	// ErrSessionWriting: a read-write interactive session holds the space's
	// write lock (409). It is an ErrSpaceBusy (errors.Is).
	ErrSessionWriting      error = busyError("a read-write interactive session is open in the space: end it first")
	ErrNotFinished               = errors.New("the run has not finished")                              // 409
	ErrAlreadyFinished           = errors.New("the run has already finished")                          // 409
	ErrIdempotencyMismatch       = errors.New("Idempotency-Key was already used with another request") // 422
)

// DependencyError rejects a submission when dependency_check is "reject".
type DependencyError struct{ Warnings []deps.Warning }

func (e *DependencyError) Error() string {
	return fmt.Sprintf("the runner image does not provide %d of the notebook's dependencies", len(e.Warnings))
}

// Config configures the manager. Limits come from settings, never requests.
type Config struct {
	Image             string
	Runtime           string
	Limits            isolation.Limits
	SampleEvery       time.Duration // how often workers sample runs' usage (GET …/usage says it; default 5 s)
	Timeout           time.Duration
	Concurrency       int
	LogCap            int64
	Retention         time.Duration
	RetentionEvery    time.Duration // how often retention runs (default 1h)
	DependencyCheck   string        // warn | reject
	MaxParameters     int64         // bytes of parameters JSON (default 1 MiB)
	MaxOutput         int64         // bytes of the notebook's returned value (default 1 MiB)
	EventRetention    time.Duration // status events kept for replay (default 24h)
	IdempotencyWindow time.Duration // how long an Idempotency-Key returns the original run (default 24h)
	DiskCheckEvery    time.Duration // how often a running run's disk use is checked (default 5s)

	// Several processes (see seams.go).
	WorkerID      string        // names this worker in run leases (default "local")
	NoExecute     bool          // role "api": record and serve runs, never execute them
	SharedWorkers bool          // other workers may exist: share live logs, wait for leases to expire
	Lease         time.Duration // how long a worker's hold on a run lasts unless renewed (default 30s)
	QueuePoll     time.Duration // how often to look for work and cancels without a notification (default 2s)

	// RequireSchemas refuses to publish a function without input and output
	// schemas (functions.require_schemas).
	RequireSchemas bool
	// PackagesWait is how long a publish waits for the space's packages
	// to be built (default 15m).
	PackagesWait time.Duration

	// Sizes are what a run may choose (limits.sizes; docs/project/plan-v0.6.md,
	// V9), DefaultSize the one a run gets without choosing. Empty: one
	// size, Limits and Timeout.
	Sizes       map[string]Size
	DefaultSize string
	// WorkerMemory bounds the memory of the runs a worker holds together,
	// by their sizes' limits (runs.worker_memory, Docker): a run starts
	// only if its size fits in what is left. 0: runs are only counted.
	WorkerMemory int64

	// MaxRuns and MaxCalls are the run limits (quotas.max_runs, max_calls;
	// 0: no limit), RunLimits their overrides per caller ID.
	MaxRuns, MaxCalls int
	RunLimits         map[string]RunLimits
}

// RunLimits are one caller ID's run limits; zero fields keep the defaults.
type RunLimits struct{ MaxRuns, MaxCalls int }

// runLimit is the limit a submission is checked against: a function call
// counts toward its caller, any other run toward its space's creator.
func (m *Manager) runLimit(ctx context.Context, caller, spaceID, function string) (*store.RunLimit, error) {
	if function != "" {
		n := m.cfg.MaxCalls
		if o := m.cfg.RunLimits[caller].MaxCalls; o != 0 {
			n = o
		}
		if n <= 0 {
			return nil, nil
		}
		return &store.RunLimit{Key: caller, Max: n, Calls: true}, nil
	}
	if m.cfg.MaxRuns <= 0 && len(m.cfg.RunLimits) == 0 {
		return nil, nil
	}
	creator, err := m.d.DB.SpaceOwner(ctx, spaceID)
	if err != nil {
		return nil, err
	}
	n := m.cfg.MaxRuns
	if o := m.cfg.RunLimits[creator].MaxRuns; o != 0 {
		n = o
	}
	if n <= 0 {
		return nil, nil
	}
	return &store.RunLimit{Key: creator, Max: n}, nil
}

// Deps are the manager's collaborators.
type Deps struct {
	DB       *store.DB
	Spaces   *spaces.Service
	Backend  isolation.Backend
	Manifest func() *deps.Manifest // nil result: check skipped
	ImageID  func() string
	// Images chooses the image of each run: its space's (nil: the runner
	// image for every run).
	Images *images.Chooser
	// Packages builds spaces' package sets (nil or disabled: none).
	Packages *packages.Service
	// Data gives runs their external data (nil: connections are off).
	Data    DataAccess
	Metrics *obs.Metrics
	Log     *slog.Logger
	// Audit records what the cleanup does on its own: the spaces it deletes
	// because they expired (nil: not recorded).
	Audit *audit.Recorder
	Now   func() time.Time
	// Available reports whether some worker can run notebooks now; nil: this
	// process's own executor decides (Docker up, not shutting down).
	Available func() bool
}

// core is what both sides of the manager share: settings, collaborators,
// status wake-ups, and recording a run's terminal status.
type core struct {
	cfg     Config
	d       Deps
	wake    *memWakeups // per space: status events
	logWake *memWakeups // per run: live log lines (other nodes' runs)
}

func (c *core) logFor(r store.Run) *slog.Logger {
	return c.d.Log.With("run_id", r.ID, "space_id", r.SpaceID)
}

// Manager owns the run lifecycle. It is the submit side (see seams.go):
// validating and recording runs, queueing them, cancels, views, results,
// status streams, functions and retention. Execution is the executor's.
type Manager struct {
	*core
	cancels Canceller
	ex      *executor

	publishMu sync.Mutex // one publish or function delete at a time

	root       context.Context
	rootCancel context.CancelFunc
	background sync.WaitGroup // retention loop
}

// New creates a manager. Call Start to begin executing runs.
func New(cfg Config, d Deps) *Manager {
	if cfg.RetentionEvery == 0 {
		cfg.RetentionEvery = time.Hour
	}
	if cfg.MaxParameters == 0 {
		cfg.MaxParameters = DefaultMaxParamsBytes
	}
	if cfg.MaxOutput == 0 {
		cfg.MaxOutput = 1 << 20
	}
	if cfg.EventRetention == 0 {
		cfg.EventRetention = 24 * time.Hour
	}
	if cfg.IdempotencyWindow == 0 {
		cfg.IdempotencyWindow = 24 * time.Hour
	}
	if cfg.DiskCheckEvery == 0 {
		cfg.DiskCheckEvery = 5 * time.Second
	}
	if d.Now == nil {
		d.Now = time.Now
	}
	if d.Manifest == nil {
		d.Manifest = func() *deps.Manifest { return nil }
	}
	if cfg.PackagesWait == 0 {
		cfg.PackagesWait = 15 * time.Minute
	}
	if d.ImageID == nil {
		d.ImageID = func() string { return "" }
	}
	if cfg.WorkerID == "" {
		cfg.WorkerID = "local"
	}
	if cfg.Lease == 0 {
		cfg.Lease = 30 * time.Second
	}
	if cfg.QueuePoll == 0 {
		cfg.QueuePoll = 2 * time.Second
	}
	c := &core{cfg: cfg, d: d, wake: newMemWakeups(), logWake: newMemWakeups()}
	ex := newExecutor(c)
	m := &Manager{core: c, cancels: ex, ex: ex}
	if d.Packages != nil {
		d.Packages.OnFinished = m.packagesFinished
	}
	m.root, m.rootCancel = context.WithCancel(context.Background())
	return m
}

// Start starts the workers (unless NoExecute), the notification listener,
// the lease and metrics upkeep, and the retention loop. Runs execute once
// SetDockerUp(true) has been called.
func (m *Manager) Start(ctx context.Context) error {
	if err := m.d.DB.Ping(ctx); err != nil {
		return err
	}
	m.ex.updateMetrics()
	if !m.cfg.NoExecute {
		m.ex.start() //nolint:contextcheck // workers live as long as the manager (its root context), not Start's caller
	}
	for _, loop := range []func(context.Context){m.listen, m.maintenance} {
		m.background.Add(1)
		go func() {
			defer m.background.Done()
			loop(m.root) //nolint:contextcheck // as long as the manager
		}()
	}
	m.background.Add(1)
	go func() {
		defer m.background.Done()
		m.retentionLoop()
	}()
	return nil
}

// SetDockerUp is called by the Docker supervisor. While Docker
// is down nothing starts; when it comes back, leftover containers and
// half-finished runs are reconciled and the queue resumes.
func (m *Manager) SetDockerUp(up bool) { m.ex.setDockerUp(up) }

// SubmitRequest is a new run.
type SubmitRequest struct {
	Notebook       string
	Parameters     json.RawMessage
	IdempotencyKey string
	ReadOnlySpace  bool // mount /space read-only (the run can't change the space's files)
	// Environment is the space environment the run reads its names in
	// ("": the space's default).
	Environment string
	// Credentials for names whose connection takes one per run, by name.
	// Not part of what an IdempotencyKey compares: a retry with a fresh
	// token returns the original run.
	Credentials map[string]connections.Credential
	// Size is one of limits.sizes ("": the default).
	Size string
	// Fire, for a run a schedule starts: the schedule and the fire time
	// (never set from a request).
	Fire *Fire
}

// Fire names the schedule and the fire time a run is for.
type Fire struct {
	ScheduleID string
	Time       time.Time
}

// ContractError rejects parameters that don't match the notebook's input
// contract, or a notebook whose contract is invalid (400).
type ContractError = contract.Error

// Submit validates and queues a run. Requests that
// are rejected never consume a run slot.
func (m *Manager) Submit(ctx context.Context, owner, spaceID string, req SubmitRequest) (View, bool, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return View{}, false, err
	}
	nb, err := m.d.Spaces.ReadNotebook(ctx, spaceID, req.Notebook)
	if err != nil {
		return View{}, false, err
	}
	params, err := NormalizeParameters(req.Parameters, m.cfg.MaxParameters)
	if err != nil {
		return View{}, false, err
	}
	c, err := resolveContract(nb, nil)
	if err != nil {
		return View{}, false, err
	}
	if err := c.ValidateInput(json.RawMessage(params)); err != nil {
		return View{}, false, err
	}
	return m.submit(ctx, owner, spaceID, req, submission{notebook: nb, params: params, outputSchema: c})
}

// clientApp is the application calling on its user's behalf, from the
// caller's token ("" for basic auth, or when the token doesn't say).
func clientApp(ctx context.Context) string {
	if p, ok := auth.From(ctx); ok {
		return p.Client
	}
	return ""
}

// resolveContract reads a notebook's contract (or uses the one given), and
// settles its output mode against the calls the notebook makes: refused if
// it calls both nbsandbox.output and nbsandbox.emit, or contradicts the
// declared mode.
func resolveContract(nb []byte, given *contract.Spec) (*contract.Contract, error) {
	spec := given
	if spec == nil {
		var err error
		if spec, err = contract.SpecFromNotebook(nb); err != nil {
			return nil, err
		}
	}
	var c *contract.Contract
	if spec != nil {
		var err error
		if c, err = contract.FromSpec(*spec); err != nil {
			return nil, err
		}
	}
	calls, err := contract.Scan(nb)
	if err != nil {
		return nil, err
	}
	return contract.Resolve(c, calls)
}

// submission is a validated run, ready to queue.
type submission struct {
	notebook     []byte
	params       string
	outputSchema *contract.Contract
	function     string
	version      int
	packageLock  string            // a published version's packages
	connections  map[string]string // a published version's names and their types
	// A published version's image: its name and the reference it was
	// published with.
	image, imageRef string
}

func (m *Manager) submit(ctx context.Context, owner, spaceID string, req SubmitRequest, sub submission) (View, bool, error) {
	nb, params := sub.notebook, sub.params
	if err := CheckLanguage(nb); err != nil {
		return View{}, false, err
	}
	img, err := m.chooseImage(ctx, spaceID, sub)
	if err != nil {
		return View{}, false, err
	}
	pkgs, err := m.packageSet(ctx, spaceID, sub)
	if err != nil {
		return View{}, false, err
	}
	env, names, err := m.resolveData(ctx, owner, spaceID, req, sub)
	if err != nil {
		return View{}, false, err
	}
	var warnings []deps.Warning
	man := m.d.Manifest()
	if !img.Default() {
		man = img.Manifest
	}
	if man != nil {
		var unsure bool
		warnings, unsure = withoutProvided(deps.Check(man, m.d.Spaces, spaceID, req.Notebook, nb), pkgs)
		if len(warnings) > 0 && m.cfg.DependencyCheck == "reject" && !unsure {
			return View{}, false, &DependencyError{Warnings: warnings}
		}
	}
	if available := m.d.Available; (available != nil && !available()) || (available == nil && !m.ex.accepting()) {
		return View{}, false, ErrDockerUnavailable
	}

	var idem *store.Idempotency
	if req.IdempotencyKey != "" {
		if len(req.IdempotencyKey) > 255 {
			return View{}, false, &spaces.InvalidError{Msg: "Idempotency-Key is longer than 255 characters"}
		}
		target := req.Notebook
		if req.Environment != "" {
			target += "@" + req.Environment
		}
		if sub.function != "" {
			target = fmt.Sprintf("function:%s:%d", sub.function, sub.version)
		}
		idem = &store.Idempotency{Owner: owner, Key: req.IdempotencyKey, BodyHash: bodyHash(target, params),
			Since: m.d.Now().Add(-m.cfg.IdempotencyWindow)}
	}
	var warnJSON string
	if len(warnings) > 0 {
		b, _ := json.Marshal(warnings)
		warnJSON = string(b)
	}
	// The notebook snapshot is stored before the row and recorded with it:
	// a queued run executes the notebook as it was now, whatever happens to
	// the file afterwards, on whichever worker starts it.
	size, err := m.chooseSize(ctx, req.Size)
	if err != nil {
		return View{}, false, err
	}
	newID := spaces.NewID()
	creds, err := m.sealCredentials(ctx, newID, owner, names, req.Credentials)
	if err != nil {
		return View{}, false, err
	}
	runFiles, err := m.d.Spaces.CreateRun(ctx, newID, nb, []byte(params))
	if err != nil {
		return View{}, false, err
	}
	var outputSchema string
	if sub.outputSchema.HasOutput() {
		outputSchema = string(sub.outputSchema.OutputJSON)
	}
	sum := sha256.Sum256(nb)
	nr := store.NewRun{
		ID: newID, SpaceID: spaceID, Owner: owner, Notebook: req.Notebook,
		ParametersJSON: params, DependencyWarnings: warnJSON, CreatedAt: m.d.Now(),
		Function: sub.function, Version: sub.version, NotebookSHA256: hex.EncodeToString(sum[:]), Files: runFiles,
		OutputSchema: outputSchema, OutputMode: sub.outputSchema.GetMode(), ClientApp: clientApp(ctx),
		ReadOnlySpace: req.ReadOnlySpace || sub.function != "", PackageKey: pkgs.Key,
		Environment: env, Connections: names, Credentials: creds, Size: size,
	}
	if req.Fire != nil {
		t := req.Fire.Time
		nr.ScheduleID, nr.FireTime = req.Fire.ScheduleID, &t
	}
	if nr.Limit, err = m.runLimit(ctx, owner, spaceID, sub.function); err != nil {
		return View{}, false, err
	}
	pos := 1
	if n, err := m.d.DB.QueueLength(ctx); err == nil {
		pos = n + 1
	}
	var le *store.RunLimitError
	id, replay, seq, err := m.d.DB.SubmitRunWithEvent(ctx, nr, idem,
		m.event(store.Run{ID: nr.ID, SpaceID: spaceID, Function: nr.Function, Version: nr.Version}, StatusQueued, pos, nil))
	// On a refusal or a replay the stored snapshot is unreferenced: the
	// cleanup removes it.
	switch {
	case errors.Is(err, store.ErrWritingSession):
		return View{}, false, ErrSessionWriting
	case errors.Is(err, store.ErrActiveRun):
		return View{}, false, ErrSpaceBusy
	case errors.Is(err, store.ErrIdempotencyMismatch):
		return View{}, false, ErrIdempotencyMismatch
	case errors.As(err, &le):
		return View{}, false, &LimitError{Msg: le.Error()}
	case err != nil:
		return View{}, false, err
	}
	if seq > 0 {
		m.wake.Notify(spaceID)
	}
	if !replay {
		m.ex.signal() // a local worker needn't wait for the notification
		m.d.Spaces.Touch(ctx, spaceID)
	}
	if pkgs.Key != "" && !replay {
		// The set may have failed while the run was being recorded: then
		// nobody else will fail the run.
		m.failIfPackagesFailed(ctx, id, pkgs.Key)
	}
	v, err := m.Get(ctx, owner, spaceID, id)
	return v, replay, err
}

// record makes a terminal status visible, consistently, even when a
// cancel races completion. result.json is written first: the API only shows it once the
// database says the run is terminal, and only if the statuses match, so a
// reader never sees a finished run without its result. If another writer won
// the terminal transition, result.json is rewritten to match the winner.
//
// f fences the transition: a worker passes its lease token, a cancel of a
// queued run passes QueuedOnly.
func (c *core) record(ctx context.Context, r store.Run, out Outcome, result Result, f store.Fence) bool {
	c.writeResult(ctx, r, result)
	// The run's files go to object storage before the final status is
	// visible, so whoever sees "finished" finds them.
	if err := c.d.Spaces.StoreRunOutputs(ctx, r.SpaceID, r.ID, f.Token); err != nil {
		c.logFor(r).Error("store the run's outputs", "error", err)
	}
	cr := callerResult(result)
	var won bool
	var seq int64
	err := retryDB(ctx, func() error {
		var err error
		won, seq, err = c.d.DB.FinishRunWithEvent(ctx, r.ID, f, store.Outcome{
			Status: out.Status, ErrorKind: out.ErrorKind, Fault: out.Fault, Message: out.Message, FinishedAt: result.FinishedAt,
			OutputBytes: int64(len(result.Output)),
		}, c.event(r, out.Status, 0, &cr))
		return err
	})
	if err != nil {
		c.logFor(r).Error("record run outcome", "error", err)
		return false
	}
	if seq > 0 {
		c.wake.Notify(r.SpaceID)
	}
	if !won {
		if cur, err := c.d.DB.RunByID(ctx, r.ID); err == nil && cur.Terminal() {
			result.Status, result.ErrorKind, result.Fault, result.Message, result.Error = cur.Status, cur.ErrorKind, cur.Fault, cur.Message, nil
			result.Retryable, result.Output = Retryable(cur.Status), nil
			result.CancelledBy, result.CancelReason = cur.CancelledBy, cur.CancelReason
			if cur.FinishedAt != nil {
				result.FinishedAt = cur.FinishedAt.UTC()
			}
			c.writeResult(ctx, r, result)
		}
		c.logFor(r).Warn("run already had a terminal status; keeping it", "would_be", out.Status)
		return false
	}
	// A run's end is use too: an expiring space's expiry counts from then.
	c.d.Spaces.Touch(ctx, r.SpaceID)
	return true
}

func (c *core) readStatus(ctx context.Context, r store.Run) *WrapperStatus {
	b, err := c.d.Spaces.ReadRunFile(ctx, r.SpaceID, r.ID, spaces.RunStatus, 1<<20)
	if err != nil {
		return nil
	}
	var ws WrapperStatus
	if json.Unmarshal(b, &ws) != nil || ws.SchemaVersion != deps.SupportedStatusSchema || ws.State == "" {
		return nil
	}
	return &ws
}

func (c *core) writeResult(ctx context.Context, r store.Run, res Result) {
	b, _ := json.MarshalIndent(res, "", "  ")
	if err := c.d.Spaces.WriteRunFile(ctx, r.SpaceID, r.ID, spaces.RunResult, append(b, '\n')); err != nil {
		c.logFor(r).Error("write result.json", "error", err)
	}
}

// MaxCancelReason bounds the reason a caller may give for a cancel.
const MaxCancelReason = 500

// Cancel cancels a queued or running run. A queued run is
// finished at once; a running one is stopped asynchronously. by (the
// caller) and reason are recorded and reported with the result.
func (m *Manager) Cancel(ctx context.Context, owner, spaceID, runID, by, reason string) (View, error) {
	if len(reason) > MaxCancelReason {
		return View{}, &spaces.InvalidError{Msg: fmt.Sprintf("reason is longer than %d bytes", MaxCancelReason)}
	}
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return View{}, err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	}
	if err != nil {
		return View{}, err
	}
	if err := m.ownRun(ctx, owner, r, "cancel"); err != nil {
		return View{}, err
	}
	return m.cancel(ctx, r, by, reason)
}

// ownRun returns nil if caller may change run r: it is theirs, or they are
// an owner of its space.
func (m *Manager) ownRun(ctx context.Context, caller string, r store.Run, what string) error {
	if r.Owner == caller {
		return nil
	}
	if err := m.d.Spaces.Allowed(ctx, caller, r.SpaceID, spaces.RoleOwner); err != nil {
		var f *spaces.ForbiddenError
		if errors.As(err, &f) {
			return &spaces.ForbiddenError{Need: spaces.RoleOwner,
				Msg: fmt.Sprintf("only who started this run (%s), or an owner of the space, can %s it", r.Owner, what)}
		}
		return err
	}
	return nil
}

// cancel cancels the run r (whose owner the caller has checked).
func (m *Manager) cancel(ctx context.Context, r store.Run, by, reason string) (View, error) {
	owner, spaceID, runID := r.Owner, r.SpaceID, r.ID
	if r.Terminal() {
		return View{}, ErrAlreadyFinished
	}
	if _, err := m.d.DB.RequestCancel(ctx, runID, by, reason); err != nil {
		return View{}, err
	}
	r.CancelledBy, r.CancelReason = by, reason

	// The request is in the database first, so whichever side gets there
	// first wins. A run executing here is stopped now; one executing on
	// another worker is stopped by it (notified now, or at its next check).
	// A run still queued is finished here, unless a worker starts it at
	// the same moment: then that worker stops it.
	if m.cancels.Cancel(runID, ErrCancelled) {
		return m.Get(ctx, owner, spaceID, runID)
	}
	if err := m.d.DB.Notify(ctx, store.ChanCancel, runID); err != nil {
		m.logFor(r).Warn("notify the run's worker of the cancel", "error", err) // it polls too
	}
	if r.Status == StatusQueued {
		out := Outcome{Status: StatusCancelled, ErrorKind: KindCancelled, Fault: FaultCaller, Message: "cancelled before it started"}
		if m.record(ctx, r, out, m.buildResult(ctx, r, out, nil, isolation.RunResult{}, nil, m.d.Now(), false), store.Fence{QueuedOnly: true}) &&
			m.d.Metrics != nil {
			m.d.Metrics.RunsTotal.WithLabelValues(StatusCancelled).Inc()
		}
	}
	return m.Get(ctx, owner, spaceID, runID)
}

// Reconcile cleans up after a restart of nbsandboxd or Docker:
// containers of runs nbsandboxd isn't executing are stopped and removed, and
// runs left in "running" are finished as interrupted.
func (m *Manager) Reconcile(ctx context.Context) { m.ex.reconcile(ctx) }

// Shutdown stops taking runs, waits up to grace for active runs, then stops
// the rest; they end as interrupted. Queued runs stay
// queued and resume at the next start.
func (m *Manager) Shutdown(grace time.Duration) {
	m.ex.shutdown(grace)
	m.rootCancel()
	// Nothing the manager started may outlive it (it would touch the
	// database after the caller closes it).
	m.background.Wait()
}

// RunRetention deletes finished runs older than the retention period, the
// schedules' fires as old, and expired idempotency keys.
func (m *Manager) RunRetention(ctx context.Context) {
	now := m.d.Now()
	old, err := m.d.DB.FinishedBefore(ctx, now.Add(-m.cfg.Retention))
	if err != nil {
		m.d.Log.Warn("retention: list runs", "error", err)
		return
	}
	for _, r := range old {
		if err := m.d.Spaces.RemoveRun(r.SpaceID, r.ID); err != nil {
			m.logFor(r).Warn("retention: remove run files", "error", err)
			continue
		}
		if err := m.d.DB.DeleteRun(ctx, r.SpaceID, r.ID); err != nil {
			m.logFor(r).Warn("retention: delete run", "error", err)
		}
	}
	if len(old) > 0 {
		m.d.Log.Info("retention: deleted old runs", "count", len(old))
	}
	// Schedules' fires are kept as long as runs are.
	if n, err := m.d.DB.DeleteFiresBefore(ctx, now.Add(-m.cfg.Retention)); err != nil {
		m.d.Log.Warn("retention: schedules' fires", "error", err)
	} else if n > 0 {
		m.d.Log.Info("retention: deleted old fires", "count", n)
	}
	if _, err := m.d.DB.DeleteEndedCredentials(ctx, now.Add(-time.Minute)); err != nil {
		m.d.Log.Warn("retention: credentials of ended runs and sessions", "error", err)
	}
	if _, err := m.d.DB.DeleteIdempotencyBefore(ctx, now.Add(-m.cfg.IdempotencyWindow)); err != nil {
		m.d.Log.Warn("retention: idempotency keys", "error", err)
	}
	if _, err := m.d.DB.DeleteEventsBefore(ctx, now.Add(-m.cfg.EventRetention)); err != nil {
		m.d.Log.Warn("retention: status events", "error", err)
	}
	m.expireSpaces(ctx)
	if n, err := m.d.Spaces.CollectGarbage(ctx, spaces.CleanupGrace); err != nil {
		m.d.Log.Warn("retention: unreferenced file contents", "error", err)
	} else if n > 0 {
		m.d.Log.Info("retention: removed unreferenced file contents", "objects", n)
	}
}

// expireSpaces deletes the spaces past their expiry (spaces.DeleteExpired),
// each with a log line and an audit row: actor nbsandbox, via cleanup.
// Their files' contents go with CollectGarbage, right after.
func (m *Manager) expireSpaces(ctx context.Context) {
	gone, err := m.d.Spaces.DeleteExpired(ctx)
	if err != nil {
		m.d.Log.Warn("retention: expired spaces", "error", err)
		return
	}
	for _, sp := range gone {
		m.d.Log.Info("retention: deleted an expired space", "space_id", sp.ID, "owner", sp.Owner,
			"expires_after", spaces.FormatExpiry(sp.ExpiresAfter), "expired_at", sp.ExpiresAt.UTC())
		actx := audit.WithNote(audit.WithVia(context.WithoutCancel(ctx), "cleanup"))
		audit.SetDetail(actx, fmt.Sprintf("unused for %s (expires_after); owner %s", spaces.FormatExpiry(sp.ExpiresAfter), sp.Owner))
		m.d.Audit.Record(actx, audit.Entry{Actor: audit.ActorSystem, Method: "system", Action: audit.ActionExpireSpace,
			SpaceID: sp.ID, Target: sp.Name, Status: http.StatusNoContent})
	}
}

func (m *Manager) retentionLoop() {
	t := time.NewTicker(m.cfg.RetentionEvery)
	defer t.Stop()
	run := func() {
		// One node at a time is enough; the others skip this round.
		if _, err := m.d.DB.TryExclusive(m.root, retentionLock, m.RunRetention); err != nil && m.root.Err() == nil {
			m.d.Log.Warn("retention", "error", err)
		}
	}
	run()
	for {
		select {
		case <-m.root.Done():
			return
		case <-t.C:
			run()
		}
	}
}

// retentionLock is the advisory lock key of the retention pass.
const retentionLock = 7_310_003

// Delete removes a finished run's outputs and record.
func (m *Manager) Delete(ctx context.Context, owner, spaceID, runID string) error {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if errors.Is(err, store.ErrNotFound) {
		return spaces.ErrNotFound
	}
	if err != nil {
		return err
	}
	if err := m.ownRun(ctx, owner, r, "delete"); err != nil {
		return err
	}
	if !r.Terminal() {
		return ErrNotFinished
	}
	if err := m.d.Spaces.RemoveRun(spaceID, runID); err != nil {
		return err
	}
	if err := m.d.DB.DeleteRun(ctx, spaceID, runID); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// OpenOutput opens output.ipynb, output.html, log.txt, or an artifact.
func (m *Manager) OpenOutput(ctx context.Context, owner, spaceID, runID, rel string) (*os.File, os.FileInfo, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return nil, nil, err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if err != nil {
		return nil, nil, spaces.ErrNotFound
	}
	f, info, err := m.d.Spaces.OpenRunFile(ctx, spaceID, runID, rel)
	if errors.Is(err, spaces.ErrNotFound) && rel == spaces.RunLog && (!r.Terminal() || r.Worker != "") {
		// Running on another worker (or it went away before storing its
		// log): the lines it shipped so far.
		return m.chunkedLog(ctx, runID)
	}
	return f, info, err
}

// chunkedLog is a run's log so far from its live log chunks, as a file.
func (m *Manager) chunkedLog(ctx context.Context, runID string) (*os.File, os.FileInfo, error) {
	chunks, err := m.d.DB.LogChunks(ctx, runID, 0)
	if err != nil {
		return nil, nil, err
	}
	if len(chunks) == 0 {
		return nil, nil, spaces.ErrNotFound
	}
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString(c.Text)
	}
	return m.d.Spaces.TempFile(spaces.RunLog, strings.NewReader(b.String()))
}

// PromoteArtifact copies one of a run's artifacts into the space's files.
func (m *Manager) PromoteArtifact(ctx context.Context, owner, spaceID, runID, artifact, to string) (spaces.File, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleWrite); err != nil {
		return spaces.File{}, err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if err != nil {
		return spaces.File{}, spaces.ErrNotFound
	}
	if err := m.ownRun(ctx, owner, r, "copy files from"); err != nil {
		return spaces.File{}, err
	}
	return m.d.Spaces.PromoteArtifact(ctx, owner, spaceID, runID, artifact, to)
}

// Artifacts lists a run's artifacts.
func (m *Manager) Artifacts(ctx context.Context, owner, spaceID, runID string) ([]spaces.File, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return nil, err
	}
	if _, err := m.d.DB.GetRun(ctx, spaceID, runID); err != nil {
		return nil, spaces.ErrNotFound
	}
	return m.d.Spaces.ListRunArtifacts(ctx, spaceID, runID)
}

// Logs returns the live log hubs of executing runs.
func (m *Manager) Logs() *logs.Registry { return m.ex.logs }

// Holding lists the runs this process holds now (for the compute view's
// samples).
func (m *Manager) Holding() []string {
	m.ex.mu.Lock()
	defer m.ex.mu.Unlock()
	out := make([]string, 0, len(m.ex.active))
	for id := range m.ex.active {
		out = append(out, id)
	}
	return out
}

// HeldLimits are the limits of a run this worker holds: its size's (the
// compute view's reserved totals).
func (m *Manager) HeldLimits(id string) isolation.Limits {
	m.ex.mu.Lock()
	a := m.ex.active[id]
	m.ex.mu.Unlock()
	size := ""
	if a != nil {
		size = a.size
	}
	l, _ := m.cfg.sizeOf(size)
	return l
}

// RunStatus returns a run's current status (for log streaming), after
// checking the caller owns the space.
func (m *Manager) RunStatus(ctx context.Context, owner, spaceID, runID string) (string, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return "", err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if errors.Is(err, store.ErrNotFound) {
		return "", spaces.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return r.Status, nil
}

// Draining reports whether the manager is shutting down.
func (m *Manager) Draining() bool { return m.ex.isDraining() }

// busyError is a refusal because something else writes the space: it is
// an ErrSpaceBusy, with its own message.
type busyError string

func (e busyError) Error() string        { return string(e) }
func (e busyError) Is(target error) bool { return target == ErrSpaceBusy }

// dbRetryFor is how long a write that must not be lost (a run's final
// status, an item of its output) keeps trying through a database outage.
const dbRetryFor = 20 * time.Second

// retryDB runs write until it succeeds, ctx ends, or dbRetryFor passes,
// backing off between tries: a database restart or failover shouldn't
// fail a run.
func retryDB(ctx context.Context, write func() error) error {
	deadline := time.Now().Add(dbRetryFor)
	wait := 250 * time.Millisecond
	for {
		err := write()
		if err == nil || ctx.Err() != nil || time.Now().Add(wait).After(deadline) {
			return err
		}
		select {
		case <-ctx.Done():
			return err
		case <-time.After(wait):
		}
		wait = min(2*wait, 2*time.Second)
	}
}

// LimitError: the run limit that applies is reached (quotas.max_runs or
// max_calls). Answered with 429 and Retry-After; nothing was queued.
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

// LimitRetryAfter is the Retry-After a LimitError is answered with: runs
// end on their own time, so a short fixed wait.
const LimitRetryAfter = 10

// Size is one of limits.sizes: a run's limits and time limit.
type Size struct {
	Limits  isolation.Limits
	Timeout time.Duration
}

// ScopeSizePrefix: a size other than the default needs the scope
// nbsandbox.size.<name>.
const ScopeSizePrefix = "nbsandbox.size."

// ErrSizeForbidden: the caller's token lacks the size's scope (403).
type ErrSizeForbidden struct{ Size string }

func (e *ErrSizeForbidden) Error() string {
	return fmt.Sprintf("size %q needs the scope %s%s", e.Size, ScopeSizePrefix, e.Size)
}

// sizeOf is a run's limits and time limit: its size's, or the one size.
func (c Config) sizeOf(name string) (isolation.Limits, time.Duration) {
	if z, ok := c.Sizes[name]; ok {
		return z.Limits, z.Timeout
	}
	if z, ok := c.Sizes[c.DefaultSize]; ok {
		return z.Limits, z.Timeout
	}
	return c.Limits, c.Timeout
}

// chooseSize settles a new run's size: the default if it names none; one
// of the sizes, with its scope, otherwise.
func (m *Manager) chooseSize(ctx context.Context, name string) (string, error) {
	if len(m.cfg.Sizes) == 0 {
		if name != "" {
			return "", &spaces.InvalidError{Msg: "size: this nbsandbox has no sizes (limits.sizes); every run gets the same limits"}
		}
		return "", nil
	}
	if name == "" || name == m.cfg.DefaultSize {
		return m.cfg.DefaultSize, nil
	}
	if _, ok := m.cfg.Sizes[name]; !ok {
		known := make([]string, 0, len(m.cfg.Sizes))
		for n := range m.cfg.Sizes {
			known = append(known, n)
		}
		sort.Strings(known)
		return "", &spaces.InvalidError{Msg: fmt.Sprintf("size must be one of %s, got %q", strings.Join(known, ", "), name)}
	}
	if p, ok := auth.From(ctx); ok && !p.Has(ScopeSizePrefix+name) {
		return "", &ErrSizeForbidden{Size: name}
	}
	return name, nil
}

// chooseImage checks the image a new run would get now (its space's: still
// offered, usable by the caller, ready on the workers). The run takes the
// space's image again when it starts.
func (m *Manager) chooseImage(ctx context.Context, spaceID string, sub submission) (images.Chosen, error) {
	switch {
	case m.d.Images == nil:
		return images.Chosen{Name: images.Default, Ref: m.cfg.Image}, nil
	case sub.function != "": // a published version: its own image
		return m.d.Images.ForVersion(ctx, sub.image, sub.imageRef)
	}
	return m.d.Images.ForSpace(ctx, spaceID)
}

// pinImage is the image a version being published keeps.
func (m *Manager) pinImage(ctx context.Context, spaceID string) (images.Chosen, error) {
	if m.d.Images == nil {
		return images.Chosen{Name: images.Default}, nil
	}
	return m.d.Images.Pin(ctx, spaceID)
}
