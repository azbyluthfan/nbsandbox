[Docs](../README.md) › [Operate](README.md) › Capacity and run sizes

# Capacity and run sizes

| Resource | Rule of thumb | Basis |
|---|---|---|
| Memory | `runs.worker_memory` (by default `runs.concurrency × limits.memory`) + 1 GB for the host and nbsandboxd; add sessions and fetchers if they are on | default 2 × 2 GB → 5 GB, so 8 GB hosts |
| CPU | `runs.concurrency × limits.cpus` + 1 | each run is capped; a neighbour spinning every core slowed a run by at most 1.22× on Docker, 1.11× on Linux ([perf/runs-and-sessions.md](../perf/runs-and-sessions.md)) |
| Disk: object store | `number of spaces × uploads.max_space` (500 MB default; includes run outputs and published function versions) at most; identical files are stored once | quota checked at upload, publish and submit, and every few seconds while a run writes (a run over quota is stopped) |
| Disk: host | `runs.concurrency × uploads.max_space` for the working copies of active runs, + images (~1.5 GB, and what each [catalog image](images.md#disk) adds) | a run's copy is removed when it ends |
| Log volume | ≤ `limits.log_cap` (10 MB) per run in `log.txt`, plus at most 5 MB of output stored in `output.ipynb` | `endless-output` test |
| Live viewers | thousands of lines per second per viewer; 100 viewers on one run were measured at about 60 k lines/s | [perf/runs-and-sessions.md](../perf/runs-and-sessions.md) |

Retention (`runs.retention`, 30 days) deletes old runs automatically. Raise `runs.concurrency` only together with memory. With [sizes](#run-sizes), a worker on Docker starts runs by their memory (`runs.worker_memory`).

## The cleanup and expiring spaces

Every `runs.cleanup_every` (an hour by default) one node (an advisory lock) runs the cleanup: runs past `runs.retention`, old fires, events and idempotency keys, **expired spaces**, then file contents nothing refers to any more (an hour after their last write).

A space expires when its creator or an owner gave it an expiry (`expires_after`) and it has gone unused that long ([use/spaces-and-files.md](../use/spaces-and-files.md#expiry)). The cleanup deletes it as `DELETE /v1/spaces/{id}` does: its files, runs, functions, schedules, members and bindings. It never deletes a space with a run queued or running or a session open (it tries again next time), nor one with a schedule that is on or a published function. The checks and the delete are one statement, so a run or session starting meanwhile keeps the space. At most 100 spaces go per pass.

```yaml
spaces:
  default_expiry: 0s   # NBSANDBOX_SPACES_DEFAULT_EXPIRY: what a space created without expires_after gets; 0s: none
  max_expiry: 8760h    # NBSANDBOX_SPACES_MAX_EXPIRY: the longest a caller may choose (a year)
```

With `default_expiry` set, every new space expires: callers may choose another expiry up to `max_expiry`, but not none. Spaces made before keep what they had; after an upgrade, no space expires until someone sets an expiry. The shortest expiry is 1 hour; `NBSANDBOX_SPACES_MIN_EXPIRY` lowers it for tests only (it is not a settings-file key).

Each deletion is a log line (`retention: deleted an expired space`, with the space and its owner) and an audit row: action `space.expired`, actor `nbsandbox`, via `cleanup` ([audit-log.md](audit-log.md)).

## Run sizes

An operator can offer sizes a run chooses from, each setting what differs from `limits`:

```yaml
limits:
  memory: 2GiB
  cpus: 1
  timeout: 10m
  sizes:
    small: {}                                       # the limits above
    large: {memory: 8GiB, cpus: 4, timeout: 30m}
  default_size: small
```

- **A run or function call names one:** `"size": "large"` in its request (REST and gRPC). Without one, it gets `default_size`, which needs no scope. Another size needs the scope `nbsandbox.size.<name>` (`403` without it; basic-auth users hold every size's). An unknown size is refused (`400`). `GET /v1/runtime` lists the sizes and their limits.
- **The run records its size:** in its view and result (`size`), with that size's limits in its result and its usage chart, and in the compute view's reserved totals.
- **Sessions** always use the default size.
- **A worker on Docker starts runs by their memory:** `runs.worker_memory` (`NBSANDBOX_RUN_WORKER_MEMORY`) is the memory a worker's runs have together, each counted at its size's memory limit. A run starts only when its size fits in what is left; `runs.concurrency` still bounds the number of runs. The default is `runs.concurrency` runs of the default size, and at least the largest size: without sizes, nothing changes. In the example above with `concurrency: 2`, a worker has 8 GiB for runs: two small runs, or one large one. Set it to what the host can give runs; it can't be below the largest size.
- **Runs start in queue order:** when the next run doesn't fit, the worker waits for room instead of starting smaller runs queued behind it. A large run waits only for the runs ahead of it to end, never for ever; small runs queued behind it wait with it.
- **Not counted:** sessions (`sessions.per_worker` of them, each the default size) and fetchers (`connections.fetcher_memory` per reading run) have their own memory beside the runs': add it to the host's. A SQL fetcher may also spill up to `connections.fetcher_spill` (4 GiB) to disk: Docker, the host's disk (an anonymous volume per fetcher); Kubernetes, the node's ephemeral storage, which the fetcher Pod reserves. CPUs aren't counted: a run's CPUs are a cap, and runs that share cores run slower but aren't killed.
- **Kubernetes** doesn't use `runs.worker_memory` (setting it is refused): the scheduler places each run's Pod by its size's requests, and `runs.concurrency` counts runs. Helm: `runs.sizes` and `runs.defaultSize`.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · **Capacity and run sizes** · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
