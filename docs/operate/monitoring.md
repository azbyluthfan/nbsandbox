[Docs](../README.md) › [Operate](README.md) › Monitoring

# Monitoring

The commands use the `compose` function from [Operating nbsandbox](README.md).

- **Health:** nbsandboxd's container healthcheck runs `nbsandboxd health`, which asks `/readyz`. `compose ps` shows `healthy` or `unhealthy`.
- **Readiness details:** each failing check names its reason.
  ```bash
  compose exec nbsandboxd /nbsandboxd health   # exit 0 = ready; otherwise prints the failing checks
  ```
- **Metrics:** nbsandboxd's `/metrics` is internal (Caddy doesn't forward it). The optional Prometheus profile scrapes it and loads the example alerts:
  ```bash
  compose --profile monitoring up -d prometheus      # then http://127.0.0.1:9090 on the host
  ```
  `deploy/observability/alerts.yml` alerts on nbsandboxd being down, Docker unreachable, a queue backlog, platform errors, and waves of out-of-memory runs. `deploy/observability/grafana-dashboard.json` is an example dashboard: import it into Grafana with a Prometheus data source. `nbsandbox_run_phase_seconds` breaks each run's time down by phase (`phase` label: `queued`, `prepare`, `container_start`, `runner_start`, `kernel_start`, `execute`, `render`, `exit`, `teardown`, `record`); a run's own breakdown is in its result's `usage.phases_seconds`.
- **Logs:** `compose logs -f nbsandboxd` gives JSON lines. Every run line carries `run_id` and `space_id`; credentials and parameter values are never logged.
- **Audit log failures:** `nbsandbox_audit_failures_total` counts audit rows that couldn't be written (each is also logged as an error). It should stay at 0.

---

Operating nbsandbox: **Monitoring** · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
