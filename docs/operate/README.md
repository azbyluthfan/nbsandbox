# Operating nbsandbox

Monitoring, backups, upgrades, capacity and runbooks. The commands assume the production Compose stack from [deploy/docker.md](../deploy/docker.md), run from the repository folder, with this shell function defined (it works in bash and zsh):

```bash
compose() { sudo docker compose -f deploy/docker-compose.yml --env-file deploy/.env "$@"; }
```

- [Monitoring](monitoring.md): health checks, metrics and alerts.
- [The audit log](audit-log.md): who did what, and how to read it.
- [Backup and restore](backup.md): what to back up, and a restore drilled end to end.
- [Upgrading](upgrade.md): an upgrade step by step, draining first, and a new runner image.
- [Capacity and run sizes](capacity.md): how big a host or worker must be, and the sizes runs can choose.
- [Operating connections](connections.md): keys, the egress gateway and the fetcher image.
- [Operating sessions](sessions.md): what interactive sessions need, and how they behave across restarts and drains.
- [Runbooks](runbooks.md): what to do when an alert fires or something breaks.
