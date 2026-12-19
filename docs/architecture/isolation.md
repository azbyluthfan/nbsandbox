[Docs](../README.md) › [Architecture](README.md) › How a run is isolated

# How a run is isolated

What keeps a notebook inside its container or Pod, where in the code each control is set, and how each is tested. The [overview](overview.md) shows what a run may reach and how its fetcher and the gateway work; the [threat model](../security/threat-model.md) lists every threat with its mitigation and test. This page is the mechanism: the backend interface, the two backends, runner images, and the tests.

## The backend interface

A worker never talks to Docker or Kubernetes directly: it hands a `RunSpec` to an `isolation.Backend` (`internal/isolation/isolation.go`).

```go
type Backend interface {
	Name() string
	Run(ctx context.Context, spec RunSpec, out LineSink) (RunResult, error) // blocks until the run ends
	Orphans(ctx context.Context) ([]Orphan, error)                          // run containers that exist
	Kill(ctx context.Context, runID string) error                           // stop and remove one
}
```

- **`RunSpec`** names the run, its `/space` folder (and whether it is read-only), its `/run` folder, the image, the runtime, the `Limits` (memory, CPUs, PIDs, `/tmp`, `/dev/shm`, log size, stop grace), the package set and the fetcher. Limits always come from settings, never from a request.
- **Cancelling `ctx`** stops the run: `SIGTERM`, then a kill after `StopGrace`, and `RunResult` says it was stopped.
- **`RunResult`** is evidence only (exit code, out of memory, stopped). Classifying it into a status is `internal/runs`' job, so every backend is judged by the same rules ([runs](runs.md#states)).
- **Optional interfaces** add what a backend can do: `SessionBackend` (`internal/isolation/session.go`, [sessions](sessions.md)), `UsageReader`, `PackageBuilder`, `FetcherCredentialsUpdater`.

The backend is chosen by `backend` in settings (`cmd/nbsandboxd/backend.go`), with a supervisor that watches Docker or the Kubernetes API. While it isn't usable, workers claim nothing and the API answers new runs with `503`.

## Docker

**nbsandboxd → Docker** goes through a **socket proxy**, never the socket itself. The Compose files run one with an allowlist of Docker API calls (`deploy/docker-compose.yml`, service `socket-proxy`):

| Method | Allowed |
|---|---|
| `GET` | ping, version, info, container list, a container's `json`, `logs`, `stats`; an image's `json`; networks |
| `POST` | container create, `start`, `stop`, `kill`, `wait`, `attach`; network create, connect, disconnect; image pull (`images/create`) |
| `DELETE` | containers, networks |
| bind mounts | only from the data folder's `spaces` and `packages` |

The proxy can't restrict other create options (privileged mode, for example): that is a known limitation, listed under [nbsandboxd → Docker](../security/threat-model.md#nbsandboxd--docker).

**A run's container** is built by `buildContainerConfig` in `internal/isolation/docker/spec.go`, a pure function so each control has its own unit test:

| Control | Setting |
|---|---|
| Command | `python /opt/nbsandbox/nbsandbox_runner.py <notebook>`, set by nbsandboxd, whatever the image's `ENTRYPOINT` |
| User | `1000:1000`, whatever the image's `USER` |
| Privileges | all capabilities dropped, `no-new-privileges`, not privileged |
| File system | read-only root; `/tmp` a size-limited tmpfs (`nosuid,nodev`); `/dev/shm` sized |
| Mounts | `/space` (read-write or read-only), `/run`, the package set read-only; nothing else |
| Environment | an allowlist: nothing from nbsandboxd's own environment |
| Network | `none` (loopback only); with connections, an internal bridge network of the run's own, shared only with its fetcher |
| Namespaces | private IPC and PID; `init` so signals reach the runner |
| Limits | memory with swap equal to it (no swap), CPUs, PIDs; Docker's own log capped |
| Labels | `nbsandbox.run` and `nbsandbox.space`, by which orphans are found and removed |

A session's container is the same configuration with the session bridge as its command and standard input open (`internal/isolation/docker/session.go`).

**Runtimes.** `docker.runtime` is `runc` (Docker's default) or `runsc` ([gVisor](../isolation/gvisor.md)), for every run on that server; a request can't choose it. If the configured runtime isn't registered with Docker, runs don't start: there is never a fallback to `runc`. Under gVisor the process limit is `RLIMIT_NPROC` inside the sandbox, with the host's PIDs limit kept as a backstop (`gvisorPIDs`), since gVisor's own threads count against the host's ([how runs differ under gVisor](../isolation/gvisor.md#how-runs-differ-under-gvisor)).

## Kubernetes

Workers start each run as a **Pod** in the runs namespace through the Kubernetes API (`internal/isolation/kubernetes/pod.go`). The details for operators are in [nbsandbox on Kubernetes](../deploy/kubernetes.md#what-a-run-pod-looks-like).

| Control | Setting |
|---|---|
| Containers | `runner` waits until its files are in, then runs the runner; `files` idles (`sleep infinity`, small fixed resources) so the worker can copy files in and out through `pods/exec` |
| Volumes | `emptyDir` for `/space` and `/run` (with an ephemeral-storage limit), in-memory `/tmp` and `/dev/shm`; no host paths, no shared storage |
| `securityContext` | non-root uid 1000, all capabilities dropped, no privilege escalation, read-only root, seccomp `RuntimeDefault` |
| Identity | no service-account token, no service links, no host network, PID or IPC; DNS set to nothing (`dnsPolicy: None`, a loopback nameserver) |
| Resources | requests equal limits (Guaranteed); the scheduler places the Pod by its size |
| Runtime | `runtimeClassName` from `kubernetes.runtime_class` (`runs.runtimeClass` in Helm), if set; never silently replaced |
| Images | `imagePullSecrets` from `kubernetes.image_pull_secrets`, Secrets of the runs namespace |

**Network.** The chart puts a deny-all NetworkPolicy on the runs namespace and enforces the `restricted` Pod Security Standard there (`deploy/helm/nbsandbox/templates/runs.yaml`). A reading run gets two NetworkPolicies of its own, so its runner reaches only its fetcher (`buildFetcherPolicies` in `internal/isolation/kubernetes/fetcher.go`); a chart policy lets fetchers reach the gateway.

**Policies have to be enforced to mean anything.** At start and every 10 minutes, each worker runs a probe Pod labelled like a run that tries the API server, the cloud metadata address, the internet, the worker and its node's kubelet. If anything answers, the worker refuses runs and reports it on `/readyz` ([the network probe](../deploy/kubernetes.md#the-network-probe)). A cluster whose network plugin ignores NetworkPolicy fails closed.

## Runner images and the catalog

Every run and session runs in the runner image (`runner-image/`), named `default`. An operator can offer more in `images.catalog`, each built `FROM` the runner image ([images](../operate/images.md), [design](../design/images.md)). nbsandboxd checks the catalog at startup (`validateImages` in `internal/config/config.go`) and refuses to start when:

- a `ref` isn't pinned by digest, or isn't under `images.allowed_registries`;
- a name is `default` or not a valid name;
- an image isn't `trusted` and runs have no sandbox (gVisor on Docker, or a RuntimeClass on Kubernetes).

Hardening doesn't depend on the image: the user, the command, the working directory, the capabilities, `no-new-privileges` and the read-only root are set by nbsandboxd for every image, so a derived image's `USER`, `ENTRYPOINT`, setuid binaries or file capabilities gain nothing. Before an image is used, each worker reads its manifest in a one-off container or Pod with the run's restrictions and checks that it speaks a contract this release accepts; until then runs in spaces using it get `503`. A function version keeps the digest it was published with ([runtimes and trust](../operate/images.md#runtimes-and-trust)).

## How it is tested

| Layer | What | Where |
|---|---|---|
| Unit | each container and Pod setting pinned by its own test (`buildContainerConfig`, `buildPod`) | `internal/isolation/docker/backend_test.go`, `internal/isolation/kubernetes/backend_test.go` and neighbours |
| Conformance | every backend passes one suite: lifecycle and exit codes, ordered live output, cancel within the grace period, out-of-memory evidence, orphans listed and killed | `internal/isolation/backendtest`, run by both backends' `conformance_integration_test.go` (Docker under each runtime) |
| Integration | a hostile probe notebook and resource workloads run through the real API: what a run can read, write and reach, its limits, cancel and failures, sessions, connections | `tests/integration` (`isolation_test.go` and others), `tests/probes`, `tests/workloads` |
| Reports | the integration findings rendered by `nbsandbox-report` into the isolation reports: `make report` (Docker), `make report-linux` (runc and gVisor), `make report-k8s` (Kubernetes) | [isolation reports](../isolation/README.md) |
| Your deployment | `nbsandbox-report check` runs the isolation, resource and failure checks against a running deployment through its public API | [check your deployment](../deploy/check-deployment.md) |

The reports record what each test observed, not what it assumed. The weekly CI run produces the Linux and Kubernetes reports with both runtimes.

## Where to go next

- [Threat model](../security/threat-model.md#notebook--everything-else): each threat to and from a notebook, with its test.
- [gVisor](../isolation/gvisor.md): installing it, its costs, and how runs differ under it.
- [nbsandbox on Kubernetes](../deploy/kubernetes.md#with-a-sandbox-runtimeclass-gvisor-kata): sandbox RuntimeClasses and process limits.
- [Runs and workers](runs.md): what calls the backend, and how its result is classified.
