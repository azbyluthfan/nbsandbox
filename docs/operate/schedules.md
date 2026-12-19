[Docs](../README.md) › [Operate](README.md) › Operating schedules

# Operating schedules

What [schedules](../use/schedules.md) need from a deployment, and how they behave in it.

- **On by default** (`schedules.enabled`). The processes that serve the API (`role: all` or `api`) fire them: every 15 seconds each looks for schedules that are due. Workers never fire; they run the runs as any other.
- **Several API processes** ([deploy/scaling.md](../deploy/scaling.md)): all of them fire, and each fire time is still recorded once. A process takes the due schedules in one database transaction that the others skip past, records a pending fire and moves the schedule's next fire time, then submits the run with the idempotency key `schedule:<id>:<fire time>`. If it dies in between, another process takes the pending fire after a minute and submits it again; the key makes that harmless. Nothing to configure: no leader, no lock service.
- **Restarts and upgrades:** a fire time that passes while no API process runs is recorded as skipped ("nbsandboxd was down at this time"). When one is back, each schedule starts at most one run for the times it missed, for the latest one, if it is less than a quarter of the interval ago (at most an hour). A rolling upgrade with two API processes misses nothing.
- **Drain** ([operate/upgrade.md](upgrade.md)): scheduled runs queue like any other while the workers are drained. A run still queued at the next fire time makes that fire skip.
- **Turning them off:** `schedules.enabled: false` stops every fire. Schedules stay in the database; they can still be listed, paused and deleted, but not created, changed, resumed or fired now (`409`). Fire times that pass while off are recorded as skipped when they are turned on again, as after downtime.
- **Clocks:** a fire happens on the API process's clock; keep it synchronised (NTP), as for tokens. Cron expressions are read in each schedule's time zone from the Go runtime's time zone database (embedded in nbsandboxd), so the host's doesn't matter.

## Settings

```yaml
schedules:
  enabled: true          # NBSANDBOX_SCHEDULES_ENABLED
  min_interval: 5m       # NBSANDBOX_SCHEDULES_MIN_INTERVAL: a cron firing closer is refused; 1m to 24h
  max_per_space: 20      # NBSANDBOX_SCHEDULES_MAX_PER_SPACE (0: no limit)
  max_per_creator: 100   # NBSANDBOX_SCHEDULES_MAX_PER_CREATOR, across their spaces (0: no limit)
```

The Helm chart has them under `schedules:` (`minInterval`, `maxPerSpace`, `maxPerCreator`). Scheduled runs count toward the run limits like any other (`quotas.max_runs` for the spaces their creator owns' runs, `quotas.max_calls` for function calls); a fire refused by a limit is recorded as refused and the schedule stays on. Lowering `min_interval` below 5 minutes means more runs per schedule; size `runs.concurrency` and the workers for it ([capacity.md](capacity.md)).

`NBSANDBOX_SCHEDULES_POLL` (default `15s`) changes how often a process looks for due schedules. It exists for the integration tests (`make test-schedules` uses `2s`), and has no settings-file key; leave it alone in production.

## Security

- **A schedule acts without a token.** Its runs act as its creator, checked at each fire against nbsandbox's own records: their role in the space, the space, the target and the environment, and their connection bindings. It doesn't see what the identity provider knows: a user disabled there keeps their schedules running until they lose their role in the space, or an administrator pauses them: `POST /v1/admin/schedules/{schedule_id}/pause` ([auth/admin.md](../auth/admin.md)). When you offboard someone, remove them from the spaces they're a member of (their schedules pause at their next fire), or pause their schedules.
- **The scope `nbsandbox.schedules`** is what lets a token create one: grant it on purpose, to people and services that should leave something running after their token expires ([../reference/scopes.md](../reference/scopes.md)).
- **Connections with a credential per run** (`credential: per_run`) can't be used by a schedule: there is nobody to give one at fire time.

## Audit log and monitoring

- **Audit log** ([audit-log.md](audit-log.md)): creating, changing, pausing, resuming, deleting and firing a schedule now (`CreateSchedule`, `UpdateSchedule`, `PauseSchedule`, `ResumeSchedule`, `DeleteSchedule`, `FireSchedule`), and an administrator's pause (`AdminPauseSchedule`). Every pause nbsandbox makes itself is recorded as `PauseSchedule` by the actor `nbsandbox`, method `system`, via `scheduler`, with the reason in the detail.
- **Log:** each fire is logged (`schedule fired` with the run, `schedule paused` with the reason); fires that keep failing to submit log at warn, then error.
- **The fires** are each schedule's history, kept as long as runs (`runs.retention`): `GET /v1/spaces/{id}/schedules/{name}/fires`.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · **Operating schedules** · [Runbooks](runbooks.md)
