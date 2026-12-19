[Docs](../README.md) › [Architecture](README.md) › Runs and workers

# Runs and workers

How a run moves from the API to a worker and back: the queue, claims and leases, capacity, the working copy, the time limit, cleanup, function calls and schedules. The parts and a run's path through them are on the [overview](overview.md); this page is the run manager's side. The code is in `internal/runs/` (the manager and the executor), `internal/store/leases.go` and `internal/store/runs.go` (the queue in PostgreSQL), and `internal/schedules/`.

## Roles

One binary, `nbsandboxd`, with a `role` (`settings.yaml` or `NBSANDBOX_ROLE`):

| Role | Takes requests | Fires schedules | Claims runs and holds sessions |
|---|---|---|---|
| `api` | yes | yes | no |
| `worker` | no (health and metrics only) | no | yes |
| `all` (default) | yes | yes | yes |

The run manager has two sides (`internal/runs/seams.go`): the **submit side** checks and queues runs on any process; the **executor** (`internal/runs/executor.go`) claims and runs them on workers. They meet only in the database and through notifications. An `api` process starts no executor (`NoExecute`). With any role other than `all`, the executor treats other workers as present (`SharedWorkers`), which changes how it cleans up after restarts (below). How to deploy the roles is in [scaling out](../deploy/scaling.md).

## States

```
POST …/runs ──► queued ──► running ──► succeeded | failed | oom | kernel_died
                  │                     | timeout | cancelled | interrupted | platform_error
                  └──► cancelled (cancel while queued)
```

The statuses are in `internal/runs/classify.go`. A backend reports only container-level evidence (exit code, out of memory, stopped); `internal/runs` classifies every backend's result by the same rules, with a **fault** (`notebook`, `caller`, `platform`) and an error kind. `interrupted` means nbsandbox lost the run (a worker went away, a restart, a lost lease): retryable, never the notebook's fault. What each status means to a caller is in [runs](../use/runs.md).

## The queue

**The queue is the `runs` table.** Submitting a run writes a row with status `queued` and a `queue_seq`, and notifies (`LISTEN/NOTIFY`). The run limits (`quotas.max_runs`, `quotas.max_calls`) are counted in the insert's transaction, under an advisory lock per key (`checkRunLimit` in `internal/store/runquery.go`), so concurrent submissions can't overshoot.

**One writer per space.** A run that may write the space holds its write slot while queued or running: a unique index on active writing runs (`one_active_writer_per_space`) refuses a second one (`409`), and the insert also checks for an open read-write session. Read-only runs and function calls don't take the slot. An interactive read-write session holds the same slot ([sessions](sessions.md#read-write-read-only-and-the-write-lock)).

**Claiming.** `ClaimRunWithin` takes the oldest claimable run in one statement:

```sql
UPDATE runs SET worker = ?, lease_until = now + lease, token = nextval('run_tokens')
WHERE id = (SELECT id FROM runs WHERE status = 'queued' AND worker = ''
              AND not drained AND package set ready (if any)
            ORDER BY queue_seq FOR UPDATE SKIP LOCKED LIMIT 1)
  AND the run's size fits the worker's free memory (Docker, with a bound)
```

- `FOR UPDATE SKIP LOCKED`: two workers never take the same run, and never wait for each other.
- A run that needs a [package set](../use/packages.md) isn't claimable until the set is ready, so waiting for a build holds no worker slot.
- While the workers are drained (the `drain` row), nothing is claimed ([upgrading](../operate/upgrade.md)).

**Waking.** A worker waits until something may be claimable: a notification on the queue channel, a released run, a finished run freeing memory, or a timer (every 2 s), so a lost notification costs a delay, never a missed run.

## Leases and fencing tokens

A claim is a **lease** (`runs.lease`, 30 s) measured on the database's clock, so nodes' clocks needn't agree. Each claim also gets a new **fencing token** from a sequence.

- **Renewal.** The worker renews its leases every third of the lease. `RenewLeases` returns the runs whose token changed or which ended: the worker stops them (`ErrLeaseLost`), since nothing it writes would count.
- **Fencing.** Every write a worker makes for a run (marking it running, log batches, writing back the space, storing outputs, the final status) checks `token` inside its transaction (`fence` in `internal/store/leases.go`, `SELECT … FOR SHARE`). A worker that was cut off and comes back gets `ErrFenced` and changes nothing.
- **Expiry.** Every node, every third of the lease, looks for expired leases (`expireLeases` in `internal/runs/cluster.go`): a claimed run that never started goes back to the queue; a running one ends `interrupted`. The fenced writes make it safe for several nodes to race.

Size `runs.lease` above the database's worst failover: a worker that can't renew stops its runs. The failures tested against a cluster are in [scaling out](../deploy/scaling.md#tested-failures).

## Concurrency and capacity

Each worker runs `runs.concurrency` executor loops (2 by default); each loop runs one run at a time.

- **Docker: memory.** With `runs.worker_memory`, a worker counts each active run at its size's memory limit, and claims only a run whose size fits what is left (`Room` in `internal/store/leases.go`). Claims are serialised within the worker so each sees the ones before it. When the head of the queue doesn't fit, the worker takes nothing rather than a smaller run behind it, so a large run is never passed over.
- **Kubernetes: the scheduler.** `runs.worker_memory` isn't used (setting it is refused). Run Pods request what they may use (requests equal limits), and the Kubernetes scheduler places them; `runs.concurrency` still bounds the runs per worker.
- **Not counted:** sessions (`sessions.per_worker`, at the default size) and fetchers have their own memory beside the runs'.

**Run sizes** (`limits.sizes`) set memory, CPUs, PIDs, `/tmp`, `/dev/shm` and the time limit per size; a run names one with `size`, or gets `default_size`. Details: [capacity and run sizes](../operate/capacity.md#run-sizes).

## A run's files

| Folder on the worker | Mounted at | What |
|---|---|---|
| `work/<run>/` | `/space` | the **working copy**: the space's files, checked out from the file index and object storage when the run starts; read-only for read-only runs and function calls |
| `runs/<run>/` | `/run` | the run's own folder: the notebook snapshot (`input.ipynb`) and its parameters, then its log, result, output notebook and `artifacts/` |
| the space's package set | `/opt/nbsandbox/packages` | read-only, if the space has one |

The notebook is snapshotted at submission (`CreateRun` in `internal/spaces/runfiles.go` stores it in object storage), so any worker can start it and later edits don't change it. On Kubernetes the same folders are the Pod's own volumes, copied in and out through `pods/exec` ([isolation](isolation.md#kubernetes)).

**Write-back.** When a writing run ends, whatever its outcome, `Checkin` (`internal/spaces/workspace.go`) compares the working copy with what was checked out and applies the differences, each against the version the run started from, under the run's fencing token:

- a file nobody else changed takes the run's version;
- a file changed in the space meanwhile keeps that change, and the run's version is saved beside it as `name.conflict-<tag>.ext` (`ConflictPath` in `internal/store/files.go`); a file the run deleted but someone changed is kept;
- links and special files are skipped; changes that would exceed the space's quota are not stored at all.

Each of these is said in the run's log. Then the working copy is removed, and the files in the run's folder are stored in object storage (`StoreRunOutputs`, fenced like the rest).

**Disk.** Quotas are checked by nbsandboxd, not the file system: while a run works, the worker checks the space's usage every few seconds and stops a run over quota (`resource_disk`).

## Time limit and cancellation

- **Time limit:** the size's `timeout` (10 minutes by default) is a context deadline around the backend's `Run`; it ends as `timeout`.
- **Cancel:** the API records the request (`cancelled_by`) and notifies. A queued run is finished by the API at once. A running one is stopped by its worker, on the notification or at its next check (every 2 s).
- **Stopping:** the backend sends `SIGTERM`, then kills after `runs.stop_grace` (5 s), and the outputs written so far are still stored.
- **Shutdown:** a worker stops claiming, waits up to the shutdown grace for active runs, then stops the rest (`interrupted`). Queued runs stay queued.

## After a restart

`reconcile` runs at start and, with other workers, every lease: run containers no worker is running are removed, and runs this worker left active end `interrupted` (claimed but not started: back to the queue). With other workers, a run is taken as abandoned only if it was this worker's (worker IDs must be unique) or its lease expired. A worker restarted with the same ID takes back its own runs at once.

## Cleanup

Every `runs.cleanup_every` (an hour), one node at a time (a PostgreSQL advisory lock, `TryExclusive`) runs `RunRetention` in `internal/runs/manager.go`:

1. finished runs older than `runs.retention` (30 days), with their outputs;
2. schedules' fires as old, credentials of ended runs and sessions, idempotency keys, status events;
3. **expired spaces**, at most 100 a pass, never one with an active run or session, a schedule that is on or a published function ([expiring spaces](../operate/capacity.md#the-cleanup-and-expiring-spaces));
4. file contents nothing refers to any more ([storage](storage.md#cleanup-of-unreferenced-contents)).

## Function calls

A function call is an ordinary run with `function` and `version` set (`Invoke` in `internal/runs/functions.go`). Its `/space` is the published version's **bundle**, checked out read-only (`CheckoutBundle`), so calls never take the space's write slot and run side by side. Its image is the one the version was published with, by digest. Calls count toward the caller's `quotas.max_calls`, not the space creator's `max_runs`. See [functions](../use/functions.md).

## Schedules

**API processes fire schedules, workers never do** (`internal/schedules/fire.go`). Every 15 seconds each API process looks for due schedules:

```
tx:  SELECT due schedules … FOR UPDATE SKIP LOCKED
     INSERT schedule_fires (schedule, fire time, pending); move next_fire forward
commit
submit the run with Idempotency-Key  schedule:<id>:<fire time>   ──► record the run on the fire
```

- **Exactly once across API nodes:** the transaction hands each due schedule to one node; the fire row is unique on (schedule, fire time).
- **A node that dies between the steps:** after a minute another node takes the pending fire and submits it again; the idempotency key returns the run if it was already made.
- **No backlog:** after downtime, a schedule starts at most one run, for the latest missed time, if it is recent enough; the rest are recorded as skipped. A fire whose previous run is still active is skipped; a notebook fire waits for a busy write slot, then skips.

The run acts as the schedule's creator, checked against nbsandbox's own records at each fire. Rules and settings: [operating schedules](../operate/schedules.md) and the [design](../design/scheduled-runs.md#s3-firing).

## Where to go next

- [Interactive sessions](sessions.md): the other thing workers hold.
- [How a run is isolated](isolation.md): what the backend does with a `RunSpec`.
- [Where data lives](storage.md): the tables and objects behind runs.
- [Scaling out](../deploy/scaling.md): deploying `api` and `worker` processes.
- [Capacity and run sizes](../operate/capacity.md): sizing workers.
