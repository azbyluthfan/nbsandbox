// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package isolation

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/deps"
)

// Backend executes one run in isolation.
//
// Run blocks until the run ends. Cancelling ctx stops the run: the backend
// stops the container (SIGTERM, then SIGKILL after Limits.StopGrace) using a
// fresh context, and reports Stopped. Output lines go to out as they are
// produced. Status classification is not the backend's job; it happens in
// internal/runs so every backend is judged by the same rules.
type Backend interface {
	Name() string
	Run(ctx context.Context, spec RunSpec, out LineSink) (RunResult, error)
	// Orphans lists run containers that exist (running or not).
	Orphans(ctx context.Context) ([]Orphan, error)
	// Kill stops and removes a run's container, if any.
	Kill(ctx context.Context, runID string) error
}

// RunSpec is what to run and with which limits. Limits come from service
// configuration, never from requests.
type RunSpec struct {
	RunID, SpaceID string
	SpaceDir       string // host folder mounted at /space: the space's files, or a published bundle
	SpaceReadOnly  bool   // mount /space read-only (function invocations, or on request)
	RunDir         string // host folder mounted at /run, writable: this run's outputs only
	Notebook       string // shown in logs; the run executes /run/input.ipynb, its snapshot
	Image          string
	Runtime        string // "" (runc) or "runsc"
	Limits         Limits
	MaxOutputBytes int64 // the most nbsandbox.output may write (nbsandboxd checks again)
	// DiskBytes, if set, bounds what the run may hold in /space and /run
	// together, for backends whose files the run manager can't watch on
	// the host (Kubernetes): over it, the run is stopped with DiskExceeded.
	DiskBytes int64
	// OutputMode is how the notebook returns its result: single or stream
	// (NBSANDBOX_OUTPUT_MODE, read by the nbsandbox module).
	OutputMode string
	// PackagesDir, if set, is the space's package set (installed packages),
	// mounted read-only at PackagesPath; the kernel adds it to sys.path
	// after the image's own packages.
	PackagesDir string
	// Fetcher, if set, is the run's reader of external data: a second
	// container the run reaches at the address in FetcherEnv, on a
	// network only the two and the gateway share. Nil: the run reads
	// nothing outside.
	Fetcher *Fetcher
}

// Fetcher is a run's fetcher (docs/project/plan-data-access.md): it holds the
// run's credentials, which the runner never sees, and reaches the run's
// sources only through the egress gateway.
type Fetcher struct {
	Image string
	// Config is the fetcher's configuration, credentials included: given
	// to the fetcher alone (NBSANDBOX_FETCHER_CONFIG_JSON), never logged.
	Config []byte
	// Token is what the runner presents to the fetcher
	// (NBSANDBOX_FETCHER_TOKEN).
	Token string
	// Gateway is the gateway's container (Docker): joined to the run's
	// network so the fetcher can reach it. On Kubernetes, the gateway's
	// address (connections.gateway.address), which the worker resolves:
	// fetchers have no DNS.
	Gateway string
	// Mounts are credentials the fetcher reads from files, mounted from
	// the platform's secrets (Kubernetes Secrets): nbsandboxd never reads
	// them. The configuration names each file (FetcherSecretsDir/Path).
	Mounts []SecretMount
	// Hosts are names the fetcher resolves to its own loopback addresses
	// (name → 127.0.0.x), where it forwards them to the gateway: drivers
	// that check a certificate against the name they connected to.
	Hosts map[string]string
	// MemoryBytes and NanoCPUs are the fetcher's own limits.
	MemoryBytes, NanoCPUs int64
	// SpillBytes bounds where DuckDB spills what doesn't fit in memory: a
	// directory on disk of this fetcher's own (FetcherSpillDir), not its
	// /tmp, which is in memory. Removed with the fetcher; the runner never
	// mounts it. 0: no such directory, DuckDB spills to /tmp.
	SpillBytes int64
	// VaultLogin: the fetcher logs in to Vault itself (Kubernetes auth), as
	// ServiceAccount, with a token for Vault's audience at
	// FetcherVaultTokenPath; nothing else of the service account.
	VaultLogin     bool
	ServiceAccount string
	// Credentials are the run's or session's own credentials for its
	// per-run connections, by name (docs/project/plan-v0.6.md, V4), kept apart from
	// Config so they can be replaced while a session is open
	// (FetcherCredentialsUpdater): on Docker NBSANDBOX_FETCHER_CREDENTIALS_JSON,
	// on Kubernetes a file the fetcher rereads when it changes.
	Credentials map[string]string
	// HTTPOnly: every source is an HTTP API, so the fetcher serves only its
	// HTTP port (no DuckDB, no Arrow Flight): the runner gets no Flight
	// address and the Flight port stays closed.
	HTTPOnly bool
	// Records, if set, is given each write the fetcher records while it
	// runs (its output lines starting FetcherRecordPrefix; the line whole):
	// backends follow the fetcher's output for them until it is removed
	// (docs/project/plan-writes.md). Nothing else of its output after it
	// serves goes anywhere.
	Records func(line string)
}

// FetcherRecordPrefix starts a line a fetcher prints for each write
// (fetcher.py's RECORD), signed with the run's record key.
const FetcherRecordPrefix = "fetcher: write "

// FetcherCredentialsUpdater is a backend that can replace an open
// session's (or run's) fetcher credentials in place (Kubernetes: the
// fetcher's Secret, which the kubelet updates in the pod within its sync
// period). Docker can't: its fetcher's credentials are in its environment.
type FetcherCredentialsUpdater interface {
	UpdateFetcherCredentials(ctx context.Context, id string, creds map[string]string) error
}

// FetcherVaultTokenPath is where a fetcher finds its service account token
// for Vault, and FetcherVaultAudience the audience it is for.
const (
	FetcherVaultTokenPath = "/var/run/secrets/nbsandbox/vault/token" //nolint:gosec // a path, not a credential
	FetcherVaultAudience  = "vault"
)

// SecretMount is one credential mounted into the fetcher: the Secret's
// name and key, at FetcherSecretsDir/Path.
type SecretMount struct {
	Secret, Key, Path string
}

// FetcherSpillDir is where a fetcher's disk spill is mounted
// (Fetcher.SpillBytes); the fetcher's image has it, owned by its user.
const FetcherSpillDir = "/spill"

// FetcherSecretsDir is where a fetcher's mounted credentials are.
const FetcherSecretsDir = "/etc/nbsandbox-fetcher/secrets" //nolint:gosec // a folder, not a credential

// The fetcher's port, and the environment variables that tell a run where
// its fetcher is (a grpc:// URL) and the token it presents.
const (
	FetcherPort     = 8815
	FetcherEnv      = "NBSANDBOX_FETCHER"
	FetcherTokenEnv = "NBSANDBOX_FETCHER_TOKEN" //nolint:gosec // a variable's name, not a credential
	// FetcherHTTPPort is where a fetcher serves the run's HTTP APIs, and
	// FetcherHTTPEnv the run's variable with its base address
	// (http://host:port/; a connection's base URL adds its name and "/").
	FetcherHTTPPort = 8816
	FetcherHTTPEnv  = "NBSANDBOX_FETCHER_HTTP"
)

// RunnerScript is the runner's entry point in every runner image (and in
// every image built FROM it), ManifestScript the script that prints its
// manifest.
const (
	RunnerScript   = "/opt/nbsandbox/nbsandbox_runner.py"
	ManifestScript = "/opt/nbsandbox/export_manifest.py"
)

// PackagesPath is where a run sees its space's package set.
const PackagesPath = "/opt/nbsandbox/packages"

// BuildSpec is one package set build: the builder image, with network, the
// request in InDir (read-only, at /in) and the result written to OutDir
// (at /out). No space files.
type BuildSpec struct {
	ID      string // names the container; unique per build
	Worker  string // the worker building it (labels the container)
	InDir   string
	OutDir  string
	Image   string // the builder image
	Runtime string
	Network string // the Docker network (build containers are the only ones with network)
	Limits  Limits
	// Gateway is how a Kubernetes build reaches the package index: the
	// egress gateway's address and a token for the index's hosts only
	// (docs/project/plan-v0.6.md, V10). Docker builds use Network instead.
	Gateway, GatewayToken string
}

// Usage is a run's or session's container at one moment
// (docs/project/plan-compute-view.md).
type Usage struct {
	MemoryBytes  int64  // its working set: in use, less file pages it could give back
	CPUNanos     uint64 // CPU time used since it started
	WrittenBytes int64  // written to disk since it started; -1 when the backend can't say
	// CPUs, with Rate, is CPU use as the backend reports it: cores over its
	// own recent window (Kubernetes' metrics API), not a running total.
	CPUs float64
	Rate bool
}

// UsageReader is a backend that can read a run's or session's usage now.
type UsageReader interface {
	RunUsage(ctx context.Context, runID string) (Usage, error)
	SessionUsage(ctx context.Context, sessionID string) (Usage, error)
}

// PackageBuilder is a backend that can build package sets (Docker).
type PackageBuilder interface {
	BuildPackages(ctx context.Context, spec BuildSpec, out LineSink) (RunResult, error)
	// RemoveBuildOrphans removes the build containers worker left behind
	// (an earlier life of the same worker).
	RemoveBuildOrphans(ctx context.Context, worker string) error
}

// Limits are the per-run resource limits.
type Limits struct {
	MemoryBytes int64
	NanoCPUs    int64
	PIDs        int64
	TmpfsBytes  int64
	ShmBytes    int64
	LogBytes    int64 // Docker's own log storage cap
	StopGrace   time.Duration
}

// LineSink receives output lines (without the trailing newline).
type LineSink interface {
	Line(text string)
}

// LineFunc adapts a function to a LineSink.
type LineFunc func(string)

// Line implements LineSink.
func (f LineFunc) Line(s string) { f(s) }

// RunResult is the container-level evidence about how a run ended.
type RunResult struct {
	ContainerID string
	ExitCode    int
	OOMKilled   bool // Docker's flag; any OOM kill in the container's cgroup
	Started     time.Time
	Finished    time.Time
	Stopped     bool // nbsandboxd stopped it because ctx was cancelled
	Removed     bool // the container was removed afterwards
	// DiskExceeded: the run went over its disk allowance and the platform
	// stopped it (Kubernetes evicts a Pod over its ephemeral storage).
	DiskExceeded bool
}

// Orphan is a run container found by its label.
type Orphan struct {
	RunID       string
	SpaceID     string
	ContainerID string
	Running     bool
}

// Errors returned by Run. Both mean the notebook was not at fault.
var (
	// ErrStart: the run never started (image missing, create or start failed,
	// Docker unreachable). Maps to platform_error.
	ErrStart = errors.New("run could not be started")
	// ErrDockerLost: Docker became unreachable while the run was active. The
	// container may still exist; reconciliation cleans it up.
	ErrDockerLost = errors.New("docker became unreachable during the run")
)

// Status is a backend supervisor's latest view of what runs notebooks:
// Docker, or the Kubernetes API.
type Status struct {
	Up         bool
	Since      time.Time // when Up last changed
	DockerErr  error     // why the backend is unreachable or unusable (nil when Up)
	ImageErr   error     // runner image problem (nil when present)
	RuntimeErr error     // configured runtime problem (nil when available)
	Info       Info
	Image      Image
	Manifest   *deps.Manifest // the runner image's manifest; nil if unknown or unsupported
	// Completions is the runner image's completion index for editors
	// (gzipped JSON, CompletionsPath); nil until read, or if the image has none.
	Completions []byte
	// Ref is the runner image's reference (docker.image): the catalog's
	// default image, whose state the fields above are.
	Ref string
	// Images are the catalog's other images, and the digests published
	// function versions pinned, by reference (docs/project/plan-images.md).
	Images map[string]ImageState
}

// ImageState is what a backend knows about one runner image.
type ImageState struct {
	Image    Image          // its ID and digests (empty until present)
	Manifest *deps.Manifest // read by running the image; nil until read
	// Completions is its completion index for editors; nil until read, or
	// if it has none.
	Completions []byte
	// Err says why runs can't use it now (missing, being pulled, no
	// manifest, a contract this nbsandboxd doesn't speak); nil when ready.
	Err error
}

// ErrImageUnknown: the backend hasn't been asked for this image yet.
var ErrImageUnknown = errors.New("not known to this worker yet")

// StateOf is the state of the image ref: the runner image's for "" or
// Ref, a catalog image's otherwise.
func (s Status) StateOf(ref string) ImageState {
	if ref == "" || ref == s.Ref {
		st := ImageState{Image: s.Image, Manifest: s.Manifest, Completions: s.Completions, Err: s.ImageErr}
		if !s.Up && st.Err == nil {
			st.Err = errors.New("the backend is unreachable")
		}
		return st
	}
	st, ok := s.Images[ref]
	if !ok {
		return ImageState{Err: ErrImageUnknown}
	}
	if !s.Up && st.Err == nil {
		st.Err = errors.New("the backend is unreachable")
	}
	return st
}

// ImagesCheck is the catalog images' part of the "runner_image" readiness
// check: nil when each is ready, otherwise what is wrong with each.
func ImagesCheck(images map[string]ImageState) error {
	var errs []string
	for _, ref := range slices.Sorted(maps.Keys(images)) {
		if err := images[ref].Err; err != nil {
			errs = append(errs, err.Error())
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return errors.New(strings.Join(errs, "; "))
}

// ImageWanter is a backend supervisor that can be asked for more images
// than its catalog: a published function version's digest, on first use.
type ImageWanter interface {
	Want(refs ...string)
}

// RunEventsFile is the file in the run's folder the runner and the notebook
// append events to (items, progress, cell starts and ends), one JSON line
// each, read by nbsandboxd while the run works.
const RunEventsFile = ".nbsandbox-events.jsonl"

// CompletionsPath is where a runner image keeps its completion index, and
// MaxCompletions how large it may be.
const (
	CompletionsPath = "/opt/nbsandbox/completions.json.gz"
	MaxCompletions  = 4 << 20 // base64 in a Pod's log stays under the kubelet's 10 MiB rotation
)

// Info describes the backend's platform.
type Info struct {
	ServerVersion   string
	OperatingSystem string
	KernelVersion   string
	CgroupVersion   string
	Runtimes        []string
}

// Image is what nbsandboxd knows about the runner image.
type Image struct {
	ID          string
	RepoDigests []string
	Labels      map[string]string
}
