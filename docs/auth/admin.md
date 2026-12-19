[Docs](../README.md) › [Sign-in and access](README.md) › Administration

# Administration

An operator holding `nbsandbox.admin` (an app role on a service account, or a basic user with `admin: true`) can:

| | |
|---|---|
| `GET /v1/admin/spaces?owner=` | every owner's spaces, with the owner, newest first |
| `PATCH /v1/admin/spaces/{id}` `{"owner": "..."}` | give a space to another caller ID: someone whose ID changed (an issuer or tenant move), or whose work a colleague takes over |
| `DELETE /v1/admin/spaces/{id}` | delete a space of someone removed from the provider |
| `GET /v1/admin/runs?status=&owner=&space=` | every owner's runs, with the owner (metadata only: no results or outputs) |
| `POST /v1/admin/runs/{run_id}/cancel` `{"reason": "..."}` | stop any run; its owner sees who and why |
| `GET /v1/admin/sessions?worker=` | every open interactive session, with its owner and worker; `worker` narrows to the sessions one worker holds ([operate/sessions.md](../operate/sessions.md)) |
| `POST /v1/admin/sessions/{session_id}/end` `{"reason": "..."}` | end any owner's session |
| `POST /v1/admin/schedules/{schedule_id}/pause` `{"reason": "..."}` | pause any schedule (its ID is in the schedule's view and the audit log): someone offboarded at the identity provider, whose schedules nbsandbox can't see stopping ([use/schedules.md](../use/schedules.md)) |
| `GET` / `PUT /v1/admin/drain` `{"draining": true, "reason": "..."}` | drain the workers before maintenance: no queued run starts, running ones finish, new ones queue ([operate/upgrade.md](../operate/upgrade.md)) |
| `GET /v1/admin/audit?actor=&space=&action=&since=&until=` | the audit log ([operate/audit-log.md](../operate/audit-log.md)) |

The same operations are in gRPC's `AdminService`. Every one of them, reads included, is in the audit log with the administrator's ID.

---

Authentication: [Authentication](overview.md) · [Scopes](../reference/scopes.md) · [Identity providers](identity-providers.md) · [Groups](groups.md) · [Revocation, sign-in limits and quotas](limits.md) · **Administration** · [Web UI sign-in](web-ui-sign-in.md)
