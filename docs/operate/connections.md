[Docs](../README.md) › [Operate](README.md) › Operating connections

# Operating connections

With connections on ([connect/setup.md](../connect/setup.md)):
- **Back up the master key** (`connections.secrets.master_key`, built-in store) with the [backups](backup.md), but apart from them: the stored secrets are encrypted with it, so a backup without the key can't restore them, and anyone with both can read them. With the `kubernetes` or `vault` provider, the secrets live in Secrets or Vault: back those up as you do the rest of the cluster's.
- **The keys can't be rotated in place yet.** A new gateway key must go to nbsandboxd and the gateway together; runs and sessions reading at the time lose their fetcher's access (drain first). A new master key makes the stored secrets unreadable: users enter their connections' secrets again (or move to the `kubernetes` or `vault` provider, which keeps no key here).
- **The fetcher image** (`connections.fetcher_image`) is updated like the runner image: pin the release's, and new reading runs use it.
- **The gateway** keeps no state: restarting it is safe (fetchers' queries work again once it's back). Its log records each tunnel and request it allows or refuses (run, endpoint, bytes, duration); a refusal says why. It has no metrics of its own yet.
- **HTTP APIs:** each fetcher logs the requests it forwards (name, method, path without the query string, status, bytes, time) to its run's log, never bodies or credentials. An `oauth2` connection's token URL must be allowed (`connections.allowed`) as well as its API.
- **Writes** ([connect/writes.md](../connect/writes.md)): nothing is writable until a connection's owner makes it `read_write` with its targets. `connections.writes.enabled: false` (`NBSANDBOX_CONNECTIONS_WRITES_ENABLED`; Helm `connections.writes.enabled`) refuses every write at once, from the next fetcher on. `connections.writes.max_bytes` (default 1GiB, at least 1MiB) caps what one run, session or call may write. Each write is in the audit log as `connection.write` (200 written, 403 refused, 502 failed at the source), and in nbsandboxd's log (`msg="connection write"`).
- **nbsandboxd warns** at startup when given the repository's development keys, which are public.
- **On Kubernetes,** the usage charts need metrics-server ([deploy/kubernetes.md](../deploy/kubernetes.md#usage-while-runs-run)).

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · **Operating connections** · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
