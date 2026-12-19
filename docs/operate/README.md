[Docs](../README.md) › Operate

# Operating nbsandbox

Monitoring, backups, upgrades, capacity, schedules and runbooks. The commands assume the production Compose stack from [deploy/docker.md](../deploy/docker.md), run from the repository folder, with this shell function defined (it works in bash and zsh):

```bash
compose() { sudo docker compose -f deploy/docker-compose.yml --env-file deploy/.env "$@"; }
```

- [Monitoring](monitoring.md): health and readiness, metrics, and the example alerts.
- [The audit log](audit-log.md): what is recorded, where, for how long, and how to read it.
- [Backup and restore](backup.md): what to back up, how, and a restore drilled end to end.
- [Upgrading](upgrade.md): an upgrade step by step, draining first, and a new runner image.
- [Capacity and run sizes](capacity.md): how big a host or worker must be, the run sizes users can choose, and the cleanup that deletes old runs and expired spaces.
- [Images](images.md): offering more runner images: the catalog, building an image FROM the runner, runtimes and trust, pulling, disk.
- [Operating connections](connections.md): the keys, the egress gateway, the fetcher image and HTTP APIs, in operation.
- [Operating sessions](sessions.md): what interactive sessions need from a deployment, and how they behave across restarts and drains.
- [Operating schedules](schedules.md): which processes fire them, exactly once across API nodes, restarts, settings, and acting without a token.
- [Runbooks](runbooks.md): what to do when an alert fires or something breaks: nbsandboxd or Docker down, a full disk, a runaway run, a backlog.
