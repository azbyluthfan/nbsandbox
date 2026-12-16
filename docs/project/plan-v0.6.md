[Docs](../README.md) › [Project](README.md) › Design: v0.6

# Plan: v0.6

**Status (2026-12-16):** built and released in v0.6.0 (2026-11-30), in V1 to V10, in four pull requests merged in turn: V1 to V3, V4 to V7, V8 and V9, V10. Worker capacity (V9) was later superseded by `runs.worker_memory` (#102).

## Why

v0.6 makes nbsandbox fit a **backend that runs notebooks on its users' behalf**: an application that creates its users' spaces, starts runs with its own identity, and opens interactive sessions for its users with their exchanged tokens, while its own API applies each user's access rights to the data a notebook reads. What v0.5.0 lacks for that:

- **A user's credential for one run.** An `http` connection has one stored secret, sent for every run and session that uses it. An API that must see the user a run acts for can't be reached that way: a user's token lives minutes to an hour, can't be stored, and client credentials name a client, not a user.
- **Run limits.** Nothing limits runs per caller or per space creator. A retry loop or an agent calling repeatedly fills the queue, and every other run waits behind it. A limit per caller alone wouldn't help a backend whose runs all have one identity.
- **Scopes that separate sessions from runs.** `nbsandbox.runs` allows both, so a user's token that can open sessions can also start runs, outside the backend's own allowance.
- **Automation-safe space creation**, **usage for sessions**, **a fetcher sized for HTTP only**, **run sizes** and **packages on Kubernetes**.

## V1. A scope for sessions

- **`nbsandbox.sessions`**: open, use (cells, interrupt, restart, sync, the channel), end, and replace the credentials of interactive sessions.
- **`nbsandbox.runs`**: start, cancel and delete runs only.
- Reading runs and sessions stays under `nbsandbox.read`. Basic-auth users hold every scope except `nbsandbox.admin`, as today.
- **A breaking change, with no compatibility setting** (decided 2026-11-29): from 0.6, `nbsandbox.runs` no longer allows sessions, and a token that opens sessions needs `nbsandbox.sessions`. nbsandbox has no users yet, so keeping both for a release isn't worth a setting. The CHANGELOG's "Upgrading from 0.5.0" says so first, with the identity provider change it needs.
- **Where it shows:**
  - every session endpoint's scope in `api/openapi.yaml`;
  - gRPC's `SessionService`;
  - MCP's session tools;
  - the Keycloak test realm (`deploy/keycloak/realm.json`);
  - `docs/auth/overview.md`, and the Entra ID setup.

## V2. Creating spaces for automation

- **`Idempotency-Key`** on `POST /v1/spaces` (and gRPC `CreateSpace`), with the same rules as runs:
  - keyed by caller, kept for `runs.idempotency_window`;
  - the same key with the same body returns the space it created;
  - the same key with another body is refused with `422`, as for runs.
- **`members`** in the body, `[{"principal": "…", "role": "read" | "write" | "owner"}]`:
  - granted in the same transaction as the space, so the space never exists without them;
  - the creator is an owner whatever the list says;
  - the grants are listed in the creation's audit row.

## V3. Run limits

Two limits, so neither a runaway in someone's spaces nor a runaway caller of functions fills the queue (decided 2026-11-29):

| Limit | Counts | Keyed by |
|---|---|---|
| `quotas.max_runs` | runs **queued or running** in the spaces a creator owns, whoever started them; function calls not included | the space's creator (`spaces.owner`, its account), as for file quotas |
| `quotas.max_calls` | function calls **queued or running** that a caller started, across every function | the caller (`runs.owner` of a call) |

- **Why two:** a function call runs in its function's space, so one limit per creator would let callers of a popular function use up its publisher's limit. A call counts toward its caller instead. A run limit per caller alone wouldn't help a backend whose runs all have one identity.
- **Settings:**
  - both default to `0` (no limit);
  - overrides per caller ID in `quotas.owners` (`max_runs`, `max_calls`).
- **Over a limit:** refused when submitted, not queued:
  - status `429`, code `quota_exceeded`;
  - the message names which limit and how many are queued or running;
  - a `Retry-After` header.
- **Sessions** stay under `sessions.per_user` alone.
- **Atomic:** the check and the insert happen in one transaction, so concurrent submissions can't overshoot.
- **Not in v0.6:** a cap on one function's concurrent calls across all its callers. Many callers at once is load, not a runaway, and their calls queue.

## V4. A credential per run

### The connection

An `http` connection with `auth: header` can be made **per run**: `"credential": "per_run"` in its settings.

- It holds **no stored secret** (a secret given with it is refused).
- Every run, session and function call that uses it must supply its own credential.
- Its other settings behave as for any `http` connection: the header name and prefix (`Authorization: Bearer`), the `url` and the path rule, `ca`.

### Supplying it

```json
POST /v1/spaces/{id}/runs
{
  "notebook": "analysis.ipynb",
  "connection_credentials": {
    "events": { "value": "<token>", "expires_at": "2026-11-29T15:00:00Z" }
  }
}
```

- **Accepted by:** runs (REST, gRPC) and function calls. A name whose connection is per run and has no credential is refused (`400`). A credential for a name that isn't a per-run connection is refused too.
- **`expires_at`** is optional.
- **Never stored as data, returned, or logged:**
  - the run's record says only which names had a credential supplied;
  - the audit log records the names, never the values;

### Until the run ends

The credential is kept only until its run ends (decided 2026-11-29):

- **Encrypted in nbsandbox's database** (`run_credentials`), with AES-GCM under a key derived from `connections.gateway.key`, which every API and worker process already has. No new key to manage, no new permissions, and the same on both backends.
- **When the run starts,** its worker decrypts it into the fetcher's configuration: on Kubernetes the fetcher's configuration Secret, deleted with the run; on Docker the fetcher container's environment.
- **Deleted when the run ends,** and by the cleanup sweep for any left behind.
- The fetcher reads the credential from its configuration, so the value never enters the run.
- **Idempotency leaves it out:** an `Idempotency-Key` compares the notebook, parameters and environment, not the credentials. A retry with a refreshed token returns the original run, which keeps the credential it was submitted with.

### Expiry

- **Too late to start:** when a run starts, if `expires_at` falls before its start plus its time limit, it fails at once with code `credential_expired`, before any notebook code runs. The run's error names the connection.
- **Already expired:** a run whose `expires_at` has already passed when it is submitted is refused (`400`).
- **Without `expires_at`:** the credential is assumed valid, and an expired one reaches the notebook as the API's own `401`.

## V5. Connections the operator defines

Defined once, in settings, for every space. Each space opts in by name.

```yaml
connections:
  defined:
    - name: events
      type: http
      url: https://api.internal/v1/
      auth: header
      header: Authorization
      prefix: "Bearer "
      credential: per_run
```

- **Per run only.** An operator's connection holds no secret: every member supplies their own credential, so nobody reads with someone else's credential (or the operator's). nbsandboxd refuses to start with one that has a secret.
- **Its URL is pinned in settings.** Owners can't change it, so members' credentials go only where the operator set. Its host must still be in `connections.allowed`.
- **Opting in:**
  - an owner declares a name as the operator's connection: `"names": {"events": "defined:events"}`;
  - members bind nothing for that name;
  - every member's runs, sessions and calls use it, each with their own credential.
- Listed with `GET /v1/connections/defined` (`nbsandbox.read`): name, type and URL.

## V6. Replacing a session's credential

- **Opening:** a session takes `connection_credentials` like a run.
- **Replacing:** `PUT /v1/spaces/{id}/sessions/{session_id}/credentials/{name}` with `{"value": "…", "expires_at": "…"}`:
  - only by the session's opener (`nbsandbox.sessions`);
  - answers `204` once the new value is stored.
- **Kubernetes only** (decided 2026-11-29). A fetcher's per-run credentials are kept apart from its configuration: on Kubernetes a key of the fetcher's Secret, mounted as a directory (not a subPath), so nbsandboxd updates the Secret and the kubelet updates the file within its sync period (about a minute); the fetcher rereads it when it changes. No new network route into the fetcher.
  - **Docker can't:** the kernel reaches its fetcher by a fixed address in its hosts file (no DNS, on purpose), so the fetcher can't be recreated under it, and its credentials are in its environment. Replacing answers `409`; a Docker session keeps the credentials it was opened with, so open a new session with fresh ones.
  - The docs say to replace a credential at least 2 minutes before it expires.
- **The kernel and its state are kept.** A cell that got a `401` from an expired credential can simply be run again.
- **Ending:** the session's credentials are deleted when it ends.

## V7. A fetcher for HTTP only

- **Limits of its own:** a run whose names are all `http` connections gets a fetcher with `connections.fetcher_http_memory` and `connections.fetcher_http_cpus`. Other fetchers keep `fetcher_memory` and `fetcher_cpus`.
- **Nothing else loaded:** such a fetcher loads neither DuckDB nor Arrow Flight, and serves only the HTTP port (8816). Its NetworkPolicy and the run's environment leave out the Flight port.
- **Defaults from measurement.** Before the defaults are set, `docs/perf/fetchers.md` records an HTTP-only fetcher's memory and its throughput at 0.25, 0.5 and 1 CPU, proxying a large Arrow stream over TLS.

## V8. Usage for sessions

- **Sampled like runs:** a session's container or pod is sampled by the compute view's sampler, on Docker and Kubernetes.
- **Recorded when it ends:** CPU seconds and peak memory, plus its samples over its life, charted like a run's.
- **Listing ended sessions:** `GET /v1/spaces/{id}/sessions?status=ended&ended_after=<cursor>`, oldest first, with a cursor. gRPC has the same. A backend collects each session once, well within `sessions.retention`.
- **Who sees it:** a session's usage is visible to its opener and the space's owners, as its existence is today.

## V9. Run sizes

```yaml
limits:
  sizes:
    small: { memory: 2GiB, cpus: 1, timeout: 10m }
    large: { memory: 8GiB, cpus: 4, timeout: 30m }
  default_size: small
```

- **Each size** may set `memory`, `cpus`, `pids`, `tmp_size`, `shm_size` and `timeout`. What it leaves out comes from `limits`.
- **Without `sizes`,** `limits` is the one size, as today.
- **Choosing:** a run or function call names `size`.
  - The default size needs no scope.
  - Another size needs `nbsandbox.size.<name>`.
  - An unknown size is refused (`400`).
- **Sessions** always use the default size.
- **Recorded:** the run records its size, shown in its result, its usage and the compute view.
- **Worker capacity counts runs, not resources:** `runs.concurrency` stays a number of runs, whatever their size. On Docker, a worker must be sized for `runs.concurrency` runs of the largest size (`docs/deploy/scaling.md` says so); on Kubernetes, the scheduler places each pod by its size's requests. Capacity by resources comes later. *Superseded (#102): a worker on Docker now starts runs by their sizes' memory, `runs.worker_memory` ([operate/capacity.md](../operate/capacity.md#run-sizes)).*

## V10. Custom packages on Kubernetes

What `packages` does on Docker, on Kubernetes: a space's `requirements.txt` is built once into a package set its runs and sessions import, wheels only, from `packages.index_url`, checked against `packages.allowed`.

- **Builds:** a build Pod in the runs namespace, with the builder image, the run Pods' restrictions, and a `files` container that takes the request in and the set out through pods/exec. Its only egress is the egress gateway (a NetworkPolicy of the chart's), with a token for the index's hosts only: `index_url`'s, `files.pythonhosted.org` with public PyPI, and `packages.hosts`. So packages on Kubernetes need connections on.
- **Sets reach Pods by a copy per Pod** (decided 2026-11-29; corrected while building it): the worker unpacks a set once into its cache, as on Docker, and copies it into each run's and session's Pod through the `files` container before the notebook starts; the notebook mounts it read-only at `/opt/nbsandbox/packages`.
  - **Not an init container from the object store,** as first planned: an init container shares its Pod's network, so letting it reach the object store would let the notebook reach it too.
  - **Why not a per-node cache:** image volumes are on by default only from Kubernetes 1.35 (the supported range starts at 1.34), need containerd 2.1 or later, and a registry nbsandbox pushes to. A `hostPath` cache needs the runs namespace to allow `hostPath`, weakening its Pod Security level.
- **Checked:** the isolation report gains the Kubernetes rows the Docker report has for package sets: a build reaches only the index, and a run can't write to its set.

## Across V1 to V10

- **Upgrade notes** (CHANGELOG "Upgrading from 0.5.0"):
  - the sessions scope;
  - the API role's permission on Secrets;
  - the new settings;
  - `max_runs` and `max_calls` off by default.
- **Threat model:** rows for per-run credentials (stored until the run ends, never in the run), operators' connections (no secret, pinned URL), and Kubernetes package builds.
- **Isolation reports:** rows for a per-run credential (it doesn't enter the run, is gone after it ends, and an expired one fails before code runs), an operator's connection, and Kubernetes packages.
- **The soak** reads through a per-run credential and replaces it on a session.
