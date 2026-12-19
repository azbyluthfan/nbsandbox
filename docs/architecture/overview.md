[Docs](../README.md) › [Get started](../start/README.md) › Architecture

# Architecture: runs, fetchers and credentials

How nbsandbox is put together, what each part may reach, and how a credential travels while a notebook reads data. The details live on the pages linked from each section; this page is the map.

## The parts

```
             callers: web UI, HTTP/gRPC clients, MCP agents
                               │  HTTPS
                               ▼
   ┌──────────────────────── nbsandboxd ────────────────────────┐
   │  api role: API, web UI, streams     worker role: runs       │
   └──────┬──────────────────┬───────────────────────┬──────────┘
          │                  │                       │ Docker API (through a socket proxy)
          ▼                  ▼                       │ or the Kubernetes API
     PostgreSQL        object storage                ▼
     (the index,       (file contents,     ┌──── one reading run ─────┐
      queue, logs,      outputs, package   │  runner        fetcher   │──► egress gateway ──► your sources
      sealed secrets)   sets, bundles)     │ (notebook) ◄─► (DuckDB,  │     (allow-list,      (databases,
                                           │  no network    Flight)   │      signed tokens)    buckets, APIs)
                                           └──────────────────────────┘
```

| Part | What it is | What it may reach |
|---|---|---|
| **nbsandboxd** | the one Go binary: API, web UI, scheduler and workers. One process can do everything (`role: all`), or roles split across machines ([scaling out](../deploy/scaling.md)) | PostgreSQL, object storage, and (workers) Docker through a socket proxy's allowlist or the Kubernetes API |
| **PostgreSQL** | spaces, runs and their queue (`FOR UPDATE SKIP LOCKED` with leases), live logs, sessions, connections, audit log; the built-in secret store's sealed values | nothing |
| **Object storage** | the contents of spaces' files, runs' outputs, function bundles and package sets ([object storage](../deploy/object-storage.md)) | nothing; only nbsandboxd holds its credential |
| **Runner** | a run's or session's container (Pod on Kubernetes) with the notebook's kernel | **no network**; with connections, only its own fetcher |
| **Fetcher** | a second container per reading run, never running notebook code: DuckDB and Arrow Flight for SQL and files, an HTTP proxy for APIs | only the egress gateway |
| **Egress gateway** | a small Go proxy shared by all fetchers | only the endpoints a fetcher's signed token names, never loopback or link-local (cloud metadata) addresses |
| **Package builder** | builds a space's `requirements.txt` into a package set, the only place that downloads packages | the package index only, never a space's files or connections: on Docker over `packages.network`, on Kubernetes through the gateway ([packages](../use/packages.md)) |

## A run, start to end

1. **Queued.** The API checks the caller's token and role, and writes the run to the `runs` table.
2. **Claimed.** A worker claims it with a lease and a fencing token, so two workers never run it and a stale one can't write its result ([scaling out](../deploy/scaling.md)).
3. **Started.** The worker copies the space's files from object storage into the run's working copy, mounted at `/space`, and starts the runner: read-only root, all capabilities dropped, its own limits (memory, CPUs, PIDs, `/tmp`, time), and no network. If the run binds connections, the worker first starts its fetcher (below).
4. **Running.** Log lines go to the database in small batches; any API node streams them to viewers.
5. **Finished.** The worker records the result and outputs in object storage, writes changed files back to the space (only a run that may write it), and removes the containers, the fetcher and the run's network.

Interactive sessions are the same containers, kept alive with a kernel the API bridges to ([sessions](../use/sessions.md)). A function call is a run of a published, read-only bundle ([functions](../use/functions.md)).

## A reading run: runner, fetcher, gateway

A run that binds connections gets a fetcher, a network of its own, and two tokens:

| | Docker | Kubernetes |
|---|---|---|
| The run's network | an internal bridge network of its own, joined by the runner, the fetcher and the gateway; no way out | a deny-all NetworkPolicy on the runs namespace; two policies per run, runner → fetcher (the runner's egress and the fetcher's ingress), so the runner reaches only its fetcher; and one chart-wide policy letting every fetcher reach the gateway |
| A run without connections | network mode `none` | the deny-all policy alone |

- **The fetcher token** (random, per run) is what the notebook presents to its fetcher, in `NBSANDBOX_FETCHER_TOKEN`. It opens that fetcher only, and only while the run lasts. It is not a credential to any source.
- **The gateway token** is signed by nbsandboxd with `connections.gateway.key` (HMAC) and names the run, the `host:port` endpoints of its connections, and an expiry. Only the fetcher has it. The gateway refuses any other endpoint, whatever the fetcher asks.

So the notebook asks its fetcher; the fetcher connects through the gateway; the gateway lets it reach only this run's sources. The integration tests check each of these limits ([what a run can and can't reach](../connect/overview.md#what-a-run-can-and-cant-reach)).

### Writes

Through a connection its owner made [writable](../connect/writes.md), a run can also write: `nbsandbox.append`, `nbsandbox.upsert`, `nbsandbox.create_table` and `nbsandbox.write_file` send the data (or, to create a table, its columns) to the fetcher (Arrow Flight `DoPut`, with the fetcher token), and the fetcher writes it with the connection's credential, through the same gateway and endpoints:

```
runner ──DoPut (rows, fetcher token)──► fetcher ──INSERT / MERGE / COPY TO──► gateway ──► the source
                                          │
                                          └─ signed record ──► worker ──► the run's writes, the audit log
```

- Whether the run may write is decided when its fetcher is made: writes on (`connections.writes.enabled`), the caller has `write` in the space, and it isn't a read-only session. Otherwise the fetcher gets only the reason, and every attachment stays read-only.
- The fetcher checks each write against the connection's targets (tables, schemas to create tables in, or a folder), receives it whole and counts it against the run's cap (`connections.writes.max_bytes`), then builds the statement itself. `nbsandbox.sql()` still takes one `SELECT`.
- The fetcher prints a record of each write, signed with a key of the run's own; the worker follows the fetcher's output, checks the signature, and records it on the run (`writes` in its view) and in the audit log (`connection.write`).

## How a credential is used

A connection's credential reaches the run's fetcher, never the runner:

| Step | Where the credential is |
|---|---|
| At rest | the operator's secret provider: sealed in PostgreSQL with `connections.secrets.master_key` (built-in), a Kubernetes Secret in the runs namespace, or Vault/OpenBao. A per-run credential is sealed for its run only. |
| Run starts (built-in, Docker) | the worker opens it and passes it in the fetcher's environment; the fetcher drops it from its environment once read |
| Run starts (built-in, Kubernetes) | the worker opens it into a Secret of the run's own, mounted only by the fetcher Pod |
| Run starts (Kubernetes Secrets) | the fetcher Pod mounts the connection's Secret; nbsandboxd never uses its value (it fetches a referenced Secret only to check that it exists and has the key) |
| Run starts (Vault/OpenBao) | the fetcher logs in with its service account and reads it itself, through the gateway |
| While the run lasts | in the fetcher's memory: it connects to the database or storage itself, or adds the credential to each HTTP request the notebook sends through it |
| Run ends | removed with the fetcher; the run's own Secret and its per-run credentials are deleted |

A notebook, even a hostile one, can use the data its connections allow while the run lasts, but can't read or take away a credential. Why credentials are never handed to notebook code, and the "injected" mode that would, are in the [data access design](../design/data-access.md#two-modes-mediated-and-injected).

nbsandbox's **own** credentials are separate: the object storage key and the database password live only in nbsandboxd's environment or come from the cloud's identity ([object storage](../deploy/object-storage.md)), and never reach a run, a fetcher or a package build.

## Where to go next

- [Threat model](../security/threat-model.md): each asset, trust boundary and threat, with its mitigation and test.
- [Connections overview](../connect/overview.md): connections from the user's side.
- [nbsandbox on Kubernetes](../deploy/kubernetes.md): what a run Pod looks like, and which network plugins enforce the policies.
- [Turning connections on](../connect/setup.md): the gateway, fetchers and keys for operators.
