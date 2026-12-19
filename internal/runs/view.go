// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/contract"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// ResultSchemaVersion versions result.json.
const ResultSchemaVersion = 2 // 2: output, function, version, notebook_sha256, cancel details

// Result is result.json: written once, by whoever recorded
// the run's terminal status, so it always agrees with the API.
type Result struct {
	SchemaVersion      int             `json:"schema_version"`
	RunID              string          `json:"run_id"`
	SpaceID            string          `json:"space_id"`
	Notebook           string          `json:"notebook"`
	NotebookSHA256     string          `json:"notebook_sha256,omitempty"`
	Function           string          `json:"function,omitempty"`
	Version            int             `json:"version,omitempty"`
	Parameters         json.RawMessage `json:"parameters"`
	Status             string          `json:"status"`
	ErrorKind          string          `json:"error_kind,omitempty"`
	Fault              string          `json:"fault,omitempty"`
	Retryable          bool            `json:"retryable"`
	Message            string          `json:"message,omitempty"`
	CancelledBy        string          `json:"cancelled_by,omitempty"`
	CancelReason       string          `json:"cancel_reason,omitempty"`
	Error              *CellError      `json:"error,omitempty"`
	Output             json.RawMessage `json:"output,omitempty"`         // succeeded runs; and a streamed run's items so far
	OutputMode         string          `json:"output_mode,omitempty"`    // stream, or "" for one value
	Items              *int            `json:"items,omitempty"`          // streamed runs: how many items
	OutputPartial      bool            `json:"output_partial,omitempty"` // a streamed run that ended before finishing its items
	Rendered           bool            `json:"rendered"`
	Partial            bool            `json:"partial"`
	LogTruncated       bool            `json:"log_truncated"`
	Size               string          `json:"size,omitempty"` // one of limits.sizes
	DependencyWarnings []deps.Warning  `json:"dependency_warnings,omitempty"`
	Usage              ResultUsage     `json:"usage"`
	Limits             ResultLimits    `json:"limits"`
	Image              ResultImage     `json:"image"`
	Runtime            string          `json:"runtime"`
	CreatedAt          time.Time       `json:"created_at"`
	StartedAt          *time.Time      `json:"started_at,omitempty"`
	FinishedAt         time.Time       `json:"finished_at"`
}

// ResultUsage is measured resource usage.
type ResultUsage struct {
	DurationSeconds float64  `json:"duration_seconds"`
	PeakMemoryBytes *int64   `json:"peak_memory_bytes,omitempty"`
	CPUSeconds      *float64 `json:"cpu_seconds,omitempty"`
	// PhasesSeconds is where the run's time went, by phase (see Phases).
	PhasesSeconds map[string]float64 `json:"phases_seconds,omitempty"`
}

// ResultLimits are the limits the run had.
type ResultLimits struct {
	MemoryBytes    int64   `json:"memory_bytes"`
	CPUs           float64 `json:"cpus"`
	PIDs           int64   `json:"pids"`
	TmpBytes       int64   `json:"tmp_bytes"`
	TimeoutSeconds float64 `json:"timeout_seconds"`
	LogBytes       int64   `json:"log_bytes"`
}

// ResultImage identifies the image the run ran in: its catalog name
// (docs/use/images.md), its reference (by digest for a catalog image) and
// its ID.
type ResultImage struct {
	Name string `json:"name,omitempty"`
	Ref  string `json:"ref"`
	ID   string `json:"id,omitempty"`
}

func (c *core) buildResult(ctx context.Context, r store.Run, out Outcome, ws *WrapperStatus, res isolation.RunResult,
	started *time.Time, finished time.Time, truncated bool) Result {
	lim, timeout := c.cfg.sizeOf(r.Size)
	rs := Result{
		SchemaVersion: ResultSchemaVersion, RunID: r.ID, SpaceID: r.SpaceID, Notebook: r.Notebook,
		NotebookSHA256: r.NotebookSHA256, Function: r.Function, Version: r.Version,
		Parameters: json.RawMessage(r.ParametersJSON), Status: out.Status, ErrorKind: out.ErrorKind,
		Fault: out.Fault, Retryable: Retryable(out.Status), Message: out.Message, Error: out.Cell,
		Rendered: out.Rendered, LogTruncated: truncated, Size: r.Size,
		Limits: ResultLimits{
			MemoryBytes: lim.MemoryBytes, CPUs: float64(lim.NanoCPUs) / 1e9, PIDs: lim.PIDs,
			TmpBytes: lim.TmpfsBytes, TimeoutSeconds: timeout.Seconds(), LogBytes: c.cfg.LogCap,
		},
		Image:   ResultImage{Name: images.Default, Ref: c.cfg.Image, ID: c.d.ImageID()},
		Runtime: runtimeName(c.cfg.Runtime), CreatedAt: r.CreatedAt.UTC(), StartedAt: utc(started), FinishedAt: finished.UTC(),
	}
	if r.DependencyWarnings != "" {
		_ = json.Unmarshal([]byte(r.DependencyWarnings), &rs.DependencyWarnings)
	}
	if out.Status == StatusCancelled {
		rs.CancelledBy, rs.CancelReason = r.CancelledBy, r.CancelReason
	}
	if started != nil {
		rs.Usage.DurationSeconds = finished.Sub(*started).Seconds()
		if !res.Started.IsZero() && res.Finished.After(res.Started) {
			rs.Usage.DurationSeconds = res.Finished.Sub(res.Started).Seconds()
		}
	}
	if ws != nil {
		rs.Usage.PeakMemoryBytes = ws.CGroup.MemoryPeakBytes
		if ws.CGroup.CPUUsageUsec != nil {
			s := float64(*ws.CGroup.CPUUsageUsec) / 1e6
			rs.Usage.CPUSeconds = &s
		}
	}
	// An OOM kill means the run's memory reached its limit. Where nothing
	// recorded the peak (gVisor and Kubernetes kill the whole container,
	// the runner with it), the limit is the peak.
	if out.Status == StatusOOM && rs.Usage.PeakMemoryBytes == nil && lim.MemoryBytes > 0 {
		peak := lim.MemoryBytes
		rs.Usage.PeakMemoryBytes = &peak
	}
	// A sampled peak (gVisor) can read above the run's limit: gVisor sees
	// the whole Pod's limit, sidecar included. Never report more than the run had.
	if p := rs.Usage.PeakMemoryBytes; p != nil && lim.MemoryBytes > 0 && *p > lim.MemoryBytes {
		peak := lim.MemoryBytes
		rs.Usage.PeakMemoryBytes = &peak
	}
	if r.OutputMode == contract.ModeStream {
		rs.OutputMode = contract.ModeStream
		if items, err := c.streamedItems(ctx, r); err == nil {
			n := len(items)
			rs.Items = &n
			if n > 0 || out.Status == StatusSucceeded {
				rs.Output, _ = json.Marshal(items)
			}
			rs.OutputPartial = out.Status != StatusSucceeded && n > 0
		} else {
			c.logFor(r).Error("read the run's items", "error", err)
		}
	}
	// A run that didn't succeed but saved some cells keeps a partial notebook.
	if out.Status != StatusSucceeded {
		if f, _, err := c.d.Spaces.OpenRunFile(ctx, r.SpaceID, r.ID, spaces.RunOutput); err == nil {
			_ = f.Close()
			rs.Partial = true
		}
	}
	return rs
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func runtimeName(r string) string {
	if r == "" {
		return "runc"
	}
	return r
}

// View is a run as the API shows it.
type View struct {
	ID             string `json:"id"`
	SpaceID        string `json:"space_id"`
	Notebook       string `json:"notebook"`
	NotebookSHA256 string `json:"notebook_sha256,omitempty"`
	Function       string `json:"function,omitempty"`
	Version        int    `json:"version,omitempty"`
	ReadOnlySpace  bool   `json:"read_only_space"`
	// Owner is who started it (in a shared space, any member with write).
	Owner  string `json:"owner"`
	Client string `json:"client,omitempty"` // the application that started it on its user's behalf
	// Environment is the space environment the run read its names in.
	Environment string `json:"environment,omitempty"`
	// Size is the run's size, one of limits.sizes.
	Size string `json:"size,omitempty"`
	// Worker is the worker that holds or held it ("" before one took it).
	Worker string `json:"worker,omitempty"`
	// Schedule is the schedule that started it, and FireTime the fire time
	// it was for (absent for other runs).
	Schedule      *ScheduleRef    `json:"schedule,omitempty"`
	FireTime      *time.Time      `json:"fire_time,omitempty"`
	Parameters    json.RawMessage `json:"parameters"`
	Status        string          `json:"status"`
	ErrorKind     string          `json:"error_kind,omitempty"`
	Fault         string          `json:"fault,omitempty"`
	Retryable     bool            `json:"retryable"`
	Message       string          `json:"message,omitempty"`
	CancelledBy   string          `json:"cancelled_by,omitempty"`
	CancelReason  string          `json:"cancel_reason,omitempty"`
	OutputBytes   int64           `json:"output_bytes,omitempty"`
	QueuePosition int             `json:"queue_position,omitempty"` // 1 = next to start
	// WaitingFor, while queued, says what the run waits for: "packages"
	// (its space's package set is being built).
	WaitingFor         string         `json:"waiting_for,omitempty"`
	DependencyWarnings []deps.Warning `json:"dependency_warnings,omitempty"`
	CreatedAt          time.Time      `json:"created_at"`
	StartedAt          *time.Time     `json:"started_at,omitempty"`
	FinishedAt         *time.Time     `json:"finished_at,omitempty"`
	Result             *Result        `json:"result,omitempty"`
	// Writes are what the run wrote through writable connections, as its
	// fetcher recorded them (docs/connect/writes.md); one run's view only.
	Writes []Write `json:"writes,omitempty"`
}

// Write is one of a run's writes to an external source.
type Write struct {
	Connection string   `json:"connection"` // the space's name for it
	Type       string   `json:"type"`
	Op         string   `json:"op"`            // append, upsert, write_file or create_table
	Target     string   `json:"target"`        // schema.table, or the object's path in its bucket or container
	Key        []string `json:"key,omitempty"` // a keyed append's or an upsert's key columns, a created table's primary key
	Rows       int64    `json:"rows"`
	// Inserted, Updated and Skipped: rows into a table, null where the
	// database doesn't tell them apart and for files.
	Inserted *int64 `json:"inserted"`
	Updated  *int64 `json:"updated"`
	Skipped  *int64 `json:"skipped"`
	// Created: a create_table's, whether it created the table (false: it
	// was there already, as asked); absent for the other ops.
	Created *bool     `json:"created,omitempty"`
	Bytes   int64     `json:"bytes"` // Arrow bytes the fetcher received
	At      time.Time `json:"at"`
}

// ScheduleRef names a run's schedule: its ID, and its name while it exists.
type ScheduleRef struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// nameSchedules fills in the names of the views' schedules (one lookup).
func (m *Manager) nameSchedules(ctx context.Context, vs []View) {
	var ids []string
	for _, v := range vs {
		if v.Schedule != nil {
			ids = append(ids, v.Schedule.ID)
		}
	}
	if len(ids) == 0 {
		return
	}
	names, err := m.d.DB.ScheduleNames(ctx, ids)
	if err != nil {
		m.d.Log.Warn("name the runs' schedules", "error", err)
		return
	}
	for i := range vs {
		if s := vs[i].Schedule; s != nil {
			s.Name = names[s.ID]
		}
	}
}

func (m *Manager) view(ctx context.Context, r store.Run, withResult bool) View {
	v := View{
		ID: r.ID, SpaceID: r.SpaceID, Notebook: r.Notebook, NotebookSHA256: r.NotebookSHA256,
		Function: r.Function, Version: r.Version, ReadOnlySpace: !r.WritesSpace, Owner: r.Owner, Client: r.ClientApp, Environment: r.Environment, Size: r.Size,
		Worker:     r.Worker,
		Parameters: json.RawMessage(r.ParametersJSON),
		Status:     r.Status, ErrorKind: r.ErrorKind, Fault: r.Fault, Retryable: Retryable(r.Status), Message: r.Message,
		CancelledBy: r.CancelledBy, CancelReason: r.CancelReason, OutputBytes: r.OutputBytes,
		CreatedAt: r.CreatedAt.UTC(), StartedAt: utc(r.StartedAt), FinishedAt: utc(r.FinishedAt),
	}
	if r.ScheduleID != "" {
		v.Schedule, v.FireTime = &ScheduleRef{ID: r.ScheduleID}, utc(r.FireTime)
	}
	if r.DependencyWarnings != "" {
		_ = json.Unmarshal([]byte(r.DependencyWarnings), &v.DependencyWarnings)
	}
	if r.Status == StatusQueued {
		if pos, err := m.d.DB.QueuePosition(ctx, r.ID); err == nil {
			v.QueuePosition = pos
		}
		if r.PackageKey != "" && m.d.Packages != nil {
			if ps, err := m.d.Packages.Status(ctx, r.PackageKey); err == nil && ps.Status != store.PackagesReady {
				v.WaitingFor = "packages"
			}
		}
	}
	if withResult && r.Environment != "" {
		v.Writes = m.writes(ctx, r.ID)
	}
	if withResult && r.Terminal() {
		if b, err := m.d.Spaces.ReadRunFile(ctx, r.SpaceID, r.ID, spaces.RunResult, m.cfg.MaxOutput+1<<20); err == nil {
			var res Result
			if json.Unmarshal(b, &res) == nil && res.Status == r.Status {
				v.Result = &res
			}
		}
	}
	return v
}

// writes are a run's writes, or none if they can't be read now.
func (m *Manager) writes(ctx context.Context, runID string) []Write {
	ws, err := m.d.DB.RunWrites(ctx, runID)
	if err != nil {
		m.d.Log.Warn("read a run's writes", "run_id", runID, "error", err)
		return nil
	}
	out := make([]Write, 0, len(ws))
	for _, w := range ws {
		out = append(out, Write{Connection: w.Name, Type: w.Type, Op: w.Op, Target: w.Target, Key: w.Key, Rows: w.Rows,
			Inserted: w.Inserted, Updated: w.Updated, Skipped: w.Skipped, Created: w.Created, Bytes: w.Bytes, At: w.WrittenAt.UTC()})
	}
	return out
}

// Get returns one run with its result.
func (m *Manager) Get(ctx context.Context, owner, spaceID, runID string) (View, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return View{}, err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if errors.Is(err, store.ErrNotFound) {
		return View{}, spaces.ErrNotFound
	}
	if err != nil {
		return View{}, err
	}
	vs := []View{m.view(ctx, r, true)}
	m.nameSchedules(ctx, vs)
	return vs[0], nil
}

// ListFilter narrows a run listing; zero fields match everything.
type ListFilter struct {
	Status        string     // one of the statuses (KnownStatus)
	Owner         string     // only runs this caller started
	Function      string     // only invocations of this function
	ScheduleID    string     // only the runs this schedule started
	CreatedAfter  *time.Time // exclusive
	CreatedBefore *time.Time // exclusive
}

var knownStatuses = map[string]bool{
	StatusQueued: true, StatusRunning: true, StatusSucceeded: true, StatusFailed: true,
	StatusOOM: true, StatusKernelDied: true, StatusTimeout: true, StatusCancelled: true,
	StatusInterrupted: true, StatusPlatformError: true,
}

// KnownStatus reports whether s is a run status.
func KnownStatus(s string) bool { return knownStatuses[s] }

// List returns one page of a space's runs (without results).
func (m *Manager) List(ctx context.Context, owner, spaceID string, f ListFilter, cursor string, limit int) ([]View, string, error) {
	if f.Status != "" && !KnownStatus(f.Status) {
		return nil, "", &spaces.InvalidError{Msg: "unknown status " + f.Status}
	}
	if f.Function != "" && !spaces.ValidFunctionName(f.Function) {
		return nil, "", &spaces.InvalidError{Msg: "function is not a valid function name"}
	}
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return nil, "", err
	}
	page, err := m.d.DB.ListRuns(ctx, spaceID, store.RunFilter{Status: f.Status, Owner: f.Owner, Function: f.Function, ScheduleID: f.ScheduleID, CreatedAfter: f.CreatedAfter, CreatedBefore: f.CreatedBefore}, cursor, limit)
	if errors.Is(err, store.ErrBadCursor) {
		return nil, "", &spaces.InvalidError{Msg: "invalid cursor"}
	}
	if err != nil {
		return nil, "", err
	}
	out := make([]View, 0, len(page.Items))
	for _, r := range page.Items {
		out = append(out, m.view(ctx, r, false))
	}
	m.nameSchedules(ctx, out)
	return out, page.NextCursor, nil
}

// Active reports whether the space has a queued or running run.
func (m *Manager) Active(ctx context.Context, spaceID string) bool {
	for _, st := range []string{StatusQueued, StatusRunning} {
		page, err := m.d.DB.ListRuns(ctx, spaceID, store.RunFilter{Status: st}, "", 1)
		if err == nil && len(page.Items) > 0 {
			return true
		}
	}
	return false
}

// UsageView is a run's resource use over its life (GET …/usage): sampled by
// its worker every few seconds while it runs (docs/project/plan-compute-view.md).
type UsageView struct {
	IntervalSeconds int           `json:"interval_seconds"`
	Limits          UsageLimits   `json:"limits"`
	Samples         []UsageSample `json:"samples"`
}

// UsageLimits are what the run may use.
type UsageLimits struct {
	MemoryBytes int64   `json:"memory_bytes"`
	CPUs        float64 `json:"cpus"`
}

// UsageSample is the run at one moment.
type UsageSample struct {
	At          time.Time `json:"at"`
	MemoryBytes int64     `json:"memory_bytes"`
	CPUs        float64   `json:"cpus"` // used since the previous sample
	// WrittenBytes is written to disk since the run started; absent when
	// the backend can't say.
	WrittenBytes *int64 `json:"written_bytes,omitempty"`
}

// Usage returns one of the owner's runs' samples.
func (m *Manager) Usage(ctx context.Context, owner, spaceID, runID string) (UsageView, error) {
	if err := m.d.Spaces.Allowed(ctx, owner, spaceID, spaces.RoleRead); err != nil {
		return UsageView{}, err
	}
	r, err := m.d.DB.GetRun(ctx, spaceID, runID)
	if errors.Is(err, store.ErrNotFound) {
		return UsageView{}, spaces.ErrNotFound
	} else if err != nil {
		return UsageView{}, err
	}
	lim, _ := m.cfg.sizeOf(r.Size)
	ss, err := m.d.DB.RunSamples(ctx, runID)
	if err != nil {
		return UsageView{}, err
	}
	v := UsageView{IntervalSeconds: int(cmp.Or(m.cfg.SampleEvery, 5*time.Second) / time.Second), Samples: make([]UsageSample, 0, len(ss)),
		Limits: UsageLimits{MemoryBytes: lim.MemoryBytes, CPUs: float64(lim.NanoCPUs) / 1e9}}
	for _, s := range ss {
		v.Samples = append(v.Samples, UsageSample{At: s.At.UTC(), MemoryBytes: s.MemoryBytes, CPUs: float64(s.CPUMillicores) / 1000,
			WrittenBytes: s.WrittenBytes})
	}
	return v, nil
}
