[Docs](../README.md) › [Architecture](README.md) › Interactive sessions

# Interactive sessions

How a session's kernel is started, reached, timed out, kept across restarts and written back. A session is a notebook's live kernel in a container with a run's isolation ([overview](overview.md)); how to use one is in [use/sessions.md](../use/sessions.md), and what a deployment needs in [operating sessions](../operate/sessions.md). The code is in `internal/sessions/` (the manager, the worker loop, the relay), `internal/isolation/session.go` (the backend interface) and `runner-image/session_bridge.py` (the bridge in the container).

## The path of a message

```
browser / API client ──WebSocket──► API node ──(cluster: internal listener)──► worker
                                                                                │ container stdio (attach)
                                                                                ▼
                                                            session bridge ──ipc sockets──► IPython kernel
```

- **The session bridge** is the container's main process. It starts an IPython kernel over Unix sockets inside the container and speaks to nbsandboxd over the container's **standard input and output**: one Jupyter message (JSON, no binary buffers) per line.
- **Why stdio:** the container has no network, not even to nbsandboxd; there are no socket files shared through bind mounts; and the same channel works on Kubernetes (`pods/attach`). nbsandboxd can attach again after it restarts, and the kernel keeps running meanwhile.
- **Nothing listens in the container.** The backend attaches to it: Docker through the socket proxy (`POST /containers/{id}/attach`), Kubernetes through `pods/attach`.

## Opening a session

1. **The API records it** (`Manager.OpenWith`, `store.OpenSession`). The notebook must be a `.ipynb` file and the caller needs `write` in the space. In one transaction the store returns the caller's open session on that notebook if there is one, checks `sessions.per_user`, and decides the mode (below). The new session has status `starting` and waits for a worker; the workers are notified.
2. **A worker claims it** (`store.ClaimSession`): the oldest waiting session, `FOR UPDATE SKIP LOCKED`, only while the worker holds fewer than `sessions.per_worker` and the workers aren't drained.
3. **The worker launches it** (`launch` in `internal/sessions/worker.go`): checks out the space's files into a working copy, finds the space's package set, makes its fetcher if the space binds connections, picks the space's image, and calls `StartSession`. The container gets the run's hardening and limits (the default size's), with the bridge as its entrypoint ([isolation](isolation.md)).
4. **Ready.** When the bridge reports the kernel ready, the session becomes `ready`. A session that isn't ready within the start timeout (3 minutes), or can't start, ends with the reason.

## The bridge and what passes

Messages are filtered twice: by nbsandboxd (`CheckClientMessage` in `internal/sessions/protocol.go`) and by the bridge (`ALLOWED_IN`, `ALLOWED_OUT`).

| From clients | Allowed |
|---|---|
| `shell` | `execute_request`, `complete_request`, `inspect_request`, `is_complete_request`, `kernel_info_request` |
| `control` | `interrupt_request` |

Anything else (input replies, comms and widgets, history, a client's own `shutdown_request`) is refused with a message on the `bridge` channel. A client's message is at most 1 MiB; an output larger than `sessions.max_message` (2 MiB) becomes a notice. Restart and interrupt are nbsandboxd's own control messages, sent through the API's endpoints: restart is a `shutdown_request` with `"restart": true`; the bridge interrupts with `SIGINT` to the kernel. The protocol a client speaks is in [a session step by step](../use/sessions.md#a-session-step-by-step).

## Clients and the relay

- **One process (`role: all`).** The API handler subscribes the WebSocket to the session held in the same process.
- **API and worker processes.** The worker serves its sessions on an internal listener (`sessions.listen`, `:8091`, under `/internal/v1/sessions/`). The API node checks the caller, finds the worker's address in the `workers` table, and relays the WebSocket to it; interrupt, restart, save and end go the same way. Every internal request carries `sessions.secret`, the same on every process; the worker trusts the API node's check of the caller.
- **Several clients** on one session get the same messages (`broadcast` in `internal/sessions/live.go`). A client that falls more than 1,024 messages or 32 MiB behind is disconnected, and reconnects.
- **On connect** a client first gets the session's state on the `bridge` channel; when the session ends, `"status": "ended"` with the reason, then the WebSocket closes.

## Read-write, read-only and the write lock

A space has one **write lock**, shared by runs and sessions: a queued or running writing run, or an open read-write session, holds it.

| Mode | `/space` | Lock |
|---|---|---|
| `read-write` (default) | the working copy, writable; changes written back | holds it: no writing run starts (`409`) |
| `read-only` | the working copy, mounted read-only | none; runs beside anything |

`OpenSession` decides under the space's row lock: a read-write session is given only while nothing else holds the lock (`spaceHasWriter` in `internal/store/sessions.go`); otherwise the session opens read-only, and `mode` says so. Run submission checks for an open read-write session the same way. The lock is released when the session's record ends, which is after its last write-back.

## Timers

The worker checks its sessions every 10 seconds (`housekeep`):

| Rule | Default | Setting |
|---|---|---|
| **Idle:** no cell running **and** no client connected, for this long | 30 min | `sessions.idle` |
| **Maximum:** this long after it started, whatever it is doing | 8 h | `sessions.max` |
| **Write-back** of a read-write session | 5 min | `sessions.write_back` |

The idle clock (`updateQuiet`) starts only when both are true, so a long cell is never cut off by it. Housekeeping also ends a session whose container stopped (out of memory, killed), one whose space went over its quota, and one whose record was ended elsewhere (its owner on another API node, an administrator, the space's deletion).

## Writing files back

A read-write session's changes reach the space by `Sync` (`internal/spaces/workspace.go`), the same comparison a writing run's `Checkin` uses: a file changed in the space meanwhile keeps that change, and the session's version is saved beside it as a conflict file ([runs](runs.md#a-runs-files)). Unlike a run's, a session's write-back moves its starting point forward, so the next one writes only what changed since.

- **When:** on **Save files** (`POST …/sync`), every `sessions.write_back`, and when it ends.
- **Kubernetes:** the files are in the Pod, so before each write-back the worker copies `/space` out (`SessionFilePuller`). On Docker the working copy is the mounted folder itself.
- **Ending** (`live.end`): clients are told and disconnected, the files are copied out (Kubernetes), the container is stopped, the changes are written back (tried three times), the working copy is removed, and only then is the record ended, so the write lock is held until the changes are in.

## Restarts, drains and takeover

Sessions outlive nbsandboxd.

- **A worker shutting down** writes back its read-write sessions and **detaches**: the containers keep running.
- **A worker starting** (`reconcile`) re-attaches to the sessions it held, adopts sessions whose containers it can reach but whose worker is gone, ends its sessions whose container is gone (their changes kept), and removes containers of sessions that ended.
- **Takeover** (`adoptOrphans`, on every housekeeping pass): another worker that can reach the containers takes over a missing worker's sessions, within its `sessions.per_worker`. On Kubernetes any worker can; on Docker, one on the same host. `store.AdoptSession` checks the previous holder, so two workers can't both take one. A worker that finds another holds a session it thought was its own lets go without ending it.
- **Lost sessions** (`reapLoop`, on every node): a session whose worker has been missing from the `workers` table for two minutes, or that no worker took in time, ends `interrupted`.
- **Drain:** no session starts (`503`); open ones go on, and an upgrade re-attaches to them.

## Completion and variables

- **Completion and docs** are `complete_request` and `inspect_request` answered by the real kernel, so `df.` lists a DataFrame's columns. The kernel's startup file turns Jedi off (`runner-image/kernel_startup.py`): IPython's own completer answers in milliseconds. The editor drops answers later than 300 ms and merges them with a static index of the image's packages (`runner-image/export_completions.py`), so completion still works while a cell runs.
- **Variables** in the web UI are a silent `execute_request` the editor sends after each cell (`internal/ui/web/session.js`), which lists the user's variables as JSON. There is no separate API for them.

## Limits and accounting

- **Per user:** `sessions.per_user` open sessions (2), checked when one opens. **Per worker:** `sessions.per_worker` (4), beside `runs.concurrency`, checked when a worker claims.
- **Resources:** the default size's limits. Out of memory kills the kernel or the whole container depending on the runtime ([limits](../use/sessions.md#limits)).
- **Connections:** the session's fetcher lives as long as the session. Replacing a per-run credential while it is open works on Kubernetes only (`FetcherCredentialsUpdater`).
- **Usage** is sampled like a run's and recorded when it ends; ended sessions are kept for `sessions.retention` (7 days).

## Where to go next

- [Runs and workers](runs.md): the queue and the write slot sessions share.
- [How a run is isolated](isolation.md): the containers and Pods sessions run in.
- [Operating sessions](../operate/sessions.md): settings, the socket proxy and Helm.
- [Design: interactive mode](../design/sessions.md): why stdio, and the decisions behind sessions.
