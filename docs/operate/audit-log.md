[Docs](../README.md) › [Operate](README.md) › The audit log

# The audit log

nbsandboxd records who did what, when, and how it ended:
- **every change:** spaces, files, folders, functions, invocations, runs, promoted artifacts, connections and a space's names, schedules (and every pause nbsandbox makes itself, by the actor `nbsandbox`: [schedules.md](schedules.md)), a shared space's members (grants, changes, revocations, hand-overs), and every space the cleanup deletes because it expired (action `space.expired`, actor `nbsandbox`, via `cleanup`: [capacity.md](capacity.md#the-cleanup-and-expiring-spaces));
- **every download:** files, and a run's notebook, HTML, artifacts and log (`audit.downloads`);
- **every administrative operation,** reading the audit log included;
- **web UI sign-ins and sign-outs.**

Refused attempts are recorded too (a `403`, including a role too low in a shared space, or a `404` on a space the caller has no role in), so probing shows up. Listings and live streams are not recorded. Neither are requests without valid credentials: the service log has those, with the reason.

Each row has the time, the caller ID, how they signed in (`basic` or `oidc`), the token's application, the transport (`rest`, `grpc` or `ui`), the operation, the space, what it acted on (a path, a run, `function@version`), a detail (a created run's notebook, a move's destination, a new owner), the HTTP status (gRPC codes mapped), and the client's address.

```bash
curl -su root "https://$HOST/v1/admin/audit?actor=alice&since=2026-11-01T00:00:00Z" | jq '.items[] | [.at, .action, .space_id, .target, .status] | @tsv'
curl -su root "https://$HOST/v1/admin/audit?space=<space id>&action=DeleteFile"
```

Filters: `actor`, `space`, `action`, `since`, `until` (RFC 3339); newest first, with `limit` and `cursor`. gRPC: `AdminService.AdminListAudit`. Each row also goes to the service log as a JSON line with `"msg":"audit"`, for a log shipper (Loki, Elasticsearch, a SIEM) that keeps it longer.

Rows are kept for `audit.retention` (90 days by default) and removed by the hourly cleanup. Turn recording off with `audit.enabled: false`; the rows already kept stay readable until they expire. A row that can't be written never fails the request: it is logged as an error and counted (`nbsandbox_audit_failures_total`).

---

Operating nbsandbox: [Monitoring](monitoring.md) · **The audit log** · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · [Operating sessions](sessions.md) · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
