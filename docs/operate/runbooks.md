[Docs](../README.md) › [Operate](README.md) › Runbooks

# Runbooks

What to do when an alert fires or something breaks. The commands use the `compose` function from [Operating nbsandbox](README.md).

## nbsandboxd down

- **Symptom:** alert `NbsandboxDown`, or `compose ps` not healthy.
- **Check:** `compose logs --tail 100 nbsandboxd`. The usual causes are a bad setting (startup prints every problem at once), an unreadable users file, or the data directory's permissions.
- **Fix** the cause, then `compose up -d --wait`. Active runs at the time of a crash end as `interrupted` when nbsandboxd comes back, and their containers are removed.

## Docker down

- **Symptom:** alert `NbsandboxDockerDown`; `/readyz` says `docker unreachable`; new runs get `503 docker_unavailable`.
- **Check:** `systemctl status docker` and `compose ps socket-proxy`.
- **Fix:** restart Docker or the proxy. nbsandboxd reconnects on its own (with backoff up to 30 s), cleans up leftover containers, and resumes the queue. Runs that were active end as `interrupted` (a platform fault, not the notebook's).

## Disk full

- **Symptom:** `/readyz` says `data_dir: only N MiB free`; uploads or runs fail.
- **Check:** `df -h /srv/nbsandbox` (working copies of active runs, and the package sets in `packages/`, bounded by `packages.cache_size`) and `sudo docker system df -v | grep -E 'nbsandbox_(objects|pgdata)'` (the object store and the database). `GET /v1/admin/spaces` lists every owner's spaces; `GET /v1/spaces/{id}` shows a space's usage to its owner.
- **Fix:** lower `runs.retention` (old runs and their outputs go, and contents nothing refers to any more are removed an hour later), ask users to delete old runs or spaces, or grow the disk. Docker images can be pruned with `docker image prune` (not the runner image in use).

## A runaway run

- **Find it:** `GET /v1/admin/runs?status=running` lists every owner's running runs, with the owner and start time (metadata only: administrators don't see results or outputs).
- **Stop it:** `POST /v1/admin/runs/{run_id}/cancel` with `{"reason": "..."}`. The owner sees `cancelled_by` (the administrator) and the reason on the run. The cancel is in the audit log.

## A session holding resources

An interactive session ([use/sessions.md](../use/sessions.md)) holds a container (or Pod) and its run limits for as long as it is open: until its user ends it, after `sessions.idle` with no cell running and nobody connected (30 minutes), or `sessions.max` after it started (8 hours).
- **Find it:** `GET /v1/admin/sessions` lists every open session: owner, worker, notebook, mode, since when.
- **End it:** `POST /v1/admin/sessions/{session_id}/end`, optionally with `{"reason": "..."}`. A read-write session's changes are written to the space first; its user sees who ended it. In the audit log.

## Queue backlog

- **Symptom:** alert `NbsandboxQueueBacklog`.
- **Check** `nbsandbox_active_runs` and whether runs are stuck: a run is bounded by `limits.timeout`, so nothing can run forever.
- **Fix:** raise `runs.concurrency` (with memory, see Capacity) or shorten `limits.timeout`.

## Platform errors

- **Symptom:** alert `NbsandboxPlatformErrors`; runs end as `platform_error` or `interrupted`.
- **Check:** the `message` of those runs, `compose logs nbsandboxd | grep run_id`, and that the runner image exists and is supported (`/readyz`).
- **Usual causes:** a missing or replaced runner image, Docker restarts, or a full disk.

## Leftover run containers

They shouldn't exist, because nbsandboxd removes them after every run and at reconnect. To look:
```bash
sudo docker ps -a --filter label=nbsandbox.run
```
Restarting nbsandboxd reconciles them. Never remove containers of runs that are still active.

## Users

With basic auth, edit `/etc/nbsandbox/users.yaml` to add a user or change a password (hashes from `nbsandboxd hash-password`) and restart nbsandboxd: `compose restart nbsandboxd`. With an identity provider there is nothing to do here: access follows the provider ([auth/overview.md](../auth/overview.md)). Either way, removing someone doesn't delete their spaces: an administrator can give them to someone else or delete them (`/v1/admin/spaces`). Their roles in spaces others share stay until an owner revokes them; their bindings there go with the role. Owners of a shared space can hand it over themselves before they leave ([use/sharing.md](../use/sharing.md)).

## TLS

With Let's Encrypt, Caddy renews certificates automatically; its state lives in the `caddy-data` volume. To change the host name, edit `NBSANDBOX_DOMAIN` and `compose up -d caddy`.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · **Runbooks**
