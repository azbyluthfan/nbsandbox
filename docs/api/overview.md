[Docs](../README.md) › [Call it from code](README.md) › The HTTP API

# nbsandbox API

This guide shows how to use the HTTP API, task by task: which endpoints to call, in what order, and what to do with each answer. The full reference, with every field and status code, is the OpenAPI 3.1 spec: [api/openapi.yaml](../../api/openapi.yaml). A test keeps that file in step with the routes nbsandboxd serves, and every response in the tests is checked against it.

- [Basics](#basics): authentication, IDs, errors, lists
- [1. Set up a space and its files](spaces-and-files.md#1-set-up-a-space-and-its-files)
- [2. Run a notebook and collect its outputs](runs.md#2-run-a-notebook-and-collect-its-outputs)
- [3. Edit a file without overwriting someone else's changes](spaces-and-files.md#3-edit-a-file-without-overwriting-someone-elses-changes)
- [4. Organise files](spaces-and-files.md#4-organise-files)
- [5. Publish a notebook and call it from another service](runs.md#5-publish-a-notebook-and-call-it-from-another-service)
- [6. Follow progress: which stream to use](runs.md#6-follow-progress-which-stream-to-use)
- [7. Work interactively: a session](sessions-and-connections.md#7-work-interactively-a-session)
- [8. Connections: your data sources](sessions-and-connections.md#8-connections-your-data-sources)
- [9. Errors and retries](errors.md)
- [10. Share a space](spaces-and-files.md#10-share-a-space)
- [Endpoint overview](#endpoint-overview), [viewing the spec](#viewing-the-spec), [compatibility policy](#compatibility-policy)
- [gRPC](grpc.md): the same operations over gRPC

## Basics

The examples use curl through a small shell helper:

```bash
export NBSANDBOX_URL=https://nbsandbox.example.com NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=…
nb() { curl -sS -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$@"; }
```

[scripts/nbsandbox.sh](../../scripts/nbsandbox.sh) wraps the same calls as commands (`nbsandbox.sh files upload …`); the [user guide](../use/README.md) uses it.

- **Authentication:** every `/v1` endpoint needs a bearer access token from the configured identity provider, or HTTP basic auth (users from `users.yaml`, for development). `/healthz` and `/readyz` need none. Missing, wrong or expired credentials get `401`; a token without the endpoint's scope gets `403`. Spaces belong to the caller's ID. See [auth/overview.md](../auth/overview.md).
- **Access:** you see your own spaces and those shared with you ([use/sharing.md](../use/sharing.md)). A space where you have no role answers `404`, exactly like one that doesn't exist, whatever the request contains; one where your role is too low answers `403`.
- **IDs:** spaces and runs are lowercase UUIDs; anything else in their place is `400`. File paths are relative to the space and may contain `/`; `..`, absolute paths and names starting with `.nbsandbox` are refused.
- **Request bodies:** JSON with `Content-Type: application/json`, except uploads (`multipart/form-data`) and file saves (the raw file). Unknown fields are refused with `400`, so typos don't pass silently.
- **Errors:** always `{"error": {"code": "…", "message": "…"}}`. Act on `code` and the status; `message` is for people. Some errors add fields: `problems` (where parameters broke the contract), `current_version` (on file saves), `status` (asking for the result of a run that hasn't finished), `build_log` (with `packages_failed`), `dependency_warnings` (a run refused by the dependency check). See [9. Errors and retries](errors.md).
- **Lists:** those that can grow (spaces, runs, a schedule's fires, the admin lists and the audit log) are paged with `limit` (default 50, at most 200) and `cursor`; the others come whole. Pass the response's `next_cursor` to get the next page; it is empty on the last one.
- **Times** are RFC 3339 in UTC.

## Endpoint overview

| Area | Endpoints |
|---|---|
| Operations (no auth) | `GET /healthz`, `GET /readyz`, `GET /metrics` (internal; not forwarded by Caddy) |
| Runtime | `GET /v1/runtime`: runner image, Python, packages, limits; `GET /v1/runtime/completions`: the editor's completion index for the runner's packages; both take `?image=<name>` for a catalog image. `GET /v1/images`: the images a space can use ([use/images.md](../use/images.md)) |
| Workers | `GET /v1/workers`: each worker's state, runtime, and runs and sessions held of its capacity (counts only; the run's `worker` names the one that holds it) |
| Spaces | `POST/GET /v1/spaces` (`?role=`), `GET/PATCH/DELETE /v1/spaces/{id}` |
| Members | `GET /v1/spaces/{id}/members`, `PUT/DELETE /v1/spaces/{id}/members/{principal}`, `POST /v1/spaces/{id}/transfer` ([use/sharing.md](../use/sharing.md)) |
| Files | `POST/GET /v1/spaces/{id}/files` (upload with `?folder=`, list), `GET/PUT/PATCH/DELETE /v1/spaces/{id}/files/{path}` (download, save with `If-Match`, move, delete), `POST …/folders` |
| Runs | `POST/GET …/runs`, `GET/DELETE …/runs/{run_id}`, `POST …/cancel`, `GET …/result` (`?wait=`) |
| Run usage | `GET …/runs/{run_id}/usage`: memory, CPU and disk written over the run's life, sampled by its worker every few seconds |
| Run outputs | `…/output.ipynb`, `…/output.html`, `…/artifacts`, `…/artifacts/{path}`, `POST …/promote`, `…/log`, `…/log/stream` (SSE) |
| Status streams (SSE) | `GET …/runs/{run_id}/events`, `GET /v1/spaces/{id}/events` |
| Functions | `GET …/functions`, `GET/DELETE …/functions/{name}`, `POST …/functions/{name}/versions` (publish), `GET …/versions/{version}`, `GET …/contract`, `POST …/invoke`, `POST …/versions/{version}/invoke` |
| Schedules | `GET/POST …/schedules`, `GET/PATCH/DELETE …/schedules/{name}`, `POST …/pause`, `…/resume`, `…/fire`, `GET …/fires`; runs started by one: `GET …/runs?schedule=` ([schedules.md](schedules.md)) |
| Packages | `GET/POST /v1/spaces/{id}/packages`: the space's package set, and building it now ([use/packages.md](../use/packages.md)) |
| Connections | `POST/GET /v1/connections`, `GET/PATCH/DELETE /v1/connections/{connection_id}`, `GET/PUT /v1/spaces/{id}/connections` (your bindings), `GET/PUT /v1/spaces/{id}/names` (the declarations), `GET /v1/connections/defined` (the operator's connections) |
| Sessions | `POST/GET …/sessions`, `GET/DELETE …/sessions/{session_id}`, `POST …/interrupt`, `…/restart`, `…/sync`, `GET …/channel` (WebSocket), `GET …/sessions/{session_id}/usage`, `PUT …/sessions/{session_id}/credentials/{name}` (replace a per-run credential) ([use/sessions.md](../use/sessions.md)) |
| Administration (`nbsandbox.admin`) | `GET /v1/admin/spaces`, `PATCH/DELETE /v1/admin/spaces/{id}`, `GET /v1/admin/runs` (`?worker=` among others), `POST /v1/admin/runs/{run_id}/cancel`, `GET/PUT /v1/admin/drain`, `GET /v1/admin/audit`, `GET /v1/admin/sessions` (`?worker=`), `POST /v1/admin/sessions/{session_id}/end`, `POST /v1/admin/schedules/{schedule_id}/pause` ([auth/admin.md](../auth/admin.md)) |

## Viewing the spec

Any OpenAPI viewer works. Without installing anything:

```bash
docker run --rm -p 127.0.0.1:8088:8080 -e SWAGGER_JSON=/spec/openapi.yaml -v "$PWD/api:/spec:ro" swaggerapi/swagger-ui
```

Then open http://127.0.0.1:8088.

## Compatibility policy

**Before v1.0:**
- `/v1` can still change in a minor release (0.x).
- Every change is listed in [CHANGELOG.md](../../CHANGELOG.md), with breaking ones marked.

**From v1.0:**
- **Changes to `/v1` are additive only.** New endpoints, new optional request fields, new response fields, new enum values in fields that the spec marks as open (`error_kind`).
- **Clients must ignore** response fields they don't know.
- **Never in `/v1`:** removing or renaming a field or endpoint, changing a field's type or meaning, making an optional field required, or adding a `status` value. Such changes need `/v2`.
- **Deprecation:** `/v1` would then keep working for at least 12 months after `/v2` ships. Deprecated endpoints answer with a `Deprecation` header and are marked in the spec.

**Not part of the API, and free to change:**
- `/metrics` names and labels follow the changelog but aren't covered by this policy.
- The web UI's `/ui/api/...` routes.
- The status file between the runner image and nbsandboxd, which has its own version ([project/releasing.md](../project/releasing.md)).

---

The API guide: **The HTTP API** · [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · [Schedules](schedules.md) · [Sessions and connections](sessions-and-connections.md) · [Errors and retries](errors.md) · [gRPC](grpc.md)
