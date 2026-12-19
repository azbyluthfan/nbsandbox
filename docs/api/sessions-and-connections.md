[Docs](../README.md) › [Call it from code](README.md) › Sessions and connections

# Sessions and connections through the API

A notebook's live kernel, and the data sources runs read. The examples use the `nb` helper from [Basics](overview.md#basics).

## 7. Work interactively: a session

A **session** is one notebook's live kernel, with a run's isolation (no network, the run limits, the space's files and package set). Run a cell, see its output, keep the variables, run the next; completion and docs come from the real objects (`df.` lists a DataFrame's columns). The web editor uses it; any client can ([use/sessions.md](../use/sessions.md)).

```bash
# Open the notebook's session (or get its open one): 201, "starting", then "ready".
curl -su alice:… -X POST "$URL/v1/spaces/$SPACE/sessions" -H 'Content-Type: application/json' \
  -d '{"notebook": "analysis.ipynb"}'
# {"id": "c0de…", "notebook": "analysis.ipynb", "mode": "read-write", "status": "starting", …}
```

Then open the WebSocket `GET …/sessions/{session_id}/channel` and exchange **Jupyter messages**, one JSON object per text message, as Jupyter's own kernel WebSocket does:

```json
{"channel": "shell", "header": {"msg_id": "1", "msg_type": "execute_request"}, "content": {"code": "df = load()\ndf.head()"}}
```

- **Allowed:** `execute_request`, `complete_request`, `inspect_request`, `is_complete_request`, `kernel_info_request` (channel `shell`) and `interrupt_request` (channel `control`). The kernel's answers come back with their `parent_header`, and its outputs on `iopub` (`stream`, `display_data`, `execute_result`, `error`, `status`, …).
- **Refused:** anything else (`input()`, widgets, history): `{"channel": "bridge", "content": {"refused": true, "error": "…"}}`.
- **nbsandbox's own messages** are on the `bridge` channel. The first is the session's state (`"status": "attached"`, `"kernel": "idle"`); notices (file write-backs) carry `notice`; when the session ends, `"status": "ended"` with the reason, then the WebSocket closes.
- **Several connections** to one session see the same messages: tell your answers apart by `parent_header.msg_id`.
- **From a browser,** only this site's pages can open it (another site's `Origin` is refused).

| | |
|---|---|
| `POST …/sessions/{session_id}/interrupt` | stop the running cell (`KeyboardInterrupt`) |
| `POST …/sessions/{session_id}/restart` | a new kernel: the variables are gone, the files stay |
| `POST …/sessions/{session_id}/sync` | write a read-write session's file changes to the space now (also every 5 minutes, and at the end) |
| `DELETE …/sessions/{session_id}` | end it |

**Read-write and read-only.** A read-write session (the default) holds the space's write lock, like a writing run: no writing run starts while it's open (`409`), and what the kernel writes in `/space` is written back. While something else writes the space, a new session is read-only instead (`mode` says which). A session **ends by itself** after 30 minutes with no cell running and nobody connected, or 8 hours after it started. Open it with `"environment"` to read the space's connections in that environment ([connect/use.md](../connect/use.md#in-an-interactive-session)), and `"connection_credentials"` for names whose connection takes a credential per run; replace one while it is open with `PUT …/sessions/{session_id}/credentials/{name}` (Kubernetes; [connect/per-run-credentials.md](../connect/per-run-credentials.md)).

## 8. Connections: your data sources

Notebooks, sessions and functions read them with `nbsandbox.sql(...)`, or call an API through `nbsandbox.http(...)` ([connect/overview.md](../connect/overview.md)). Off unless the operator turns them on (`connections.enabled`); while off, these routes answer `404`.

A **connection** is one of your data sources: PostgreSQL, MySQL, SQL Server, object storage (S3-compatible, Azure Blob) or an HTTP API. Its secret goes to the deployment's secret provider and **never comes back** in any response.

```bash
curl -su alice:… -X POST "$URL/v1/connections" -H 'Content-Type: application/json' -d '{
  "name": "crm-prod", "type": "postgresql",
  "settings": {"host": "pg.internal", "database": "crm", "user": "reporting_ro"},
  "secret": {"value": "…"}}'
# {"id": "…", "name": "crm-prod", "settings": {…, "port": 5432}, "secret": {"mode": "managed", "provider": "kubernetes"}, …}
```

- **The secret:** `{"value": "…"}` (nbsandbox stores it), `{"ref": "name#key"}` (an existing Kubernetes Secret in the runs namespace, from GitOps, Sealed Secrets or External Secrets Operator), or none (an open API). Replace it with `PATCH …/connections/{connection_id}`; every space using the connection gets the new one.
- **Where it may point:** only hosts the operator allows (`connections.allowed`); never loopback or link-local (cloud metadata) addresses. Give the database a **read-only, least-privilege** user: the database's own permissions are the real boundary.
- **Deleting** is refused (`409`) while a space binds it; `GET …/connections/{connection_id}` lists where (`used_by`).
- **Writable:** a database or object storage connection can be made writable with `"access": "read_write"` and its targets, `write_tables` (`schema.table`) or one `write_prefix` folder; notebooks then append rows or write files there. A database's `create_schemas` are the schemas notebooks may create tables in (and write those tables, as if listed in `write_tables`); its `upsert_tables`, each in `write_tables` or in one of `create_schemas`, are the tables notebooks may also upsert into ([connect/writes.md](../connect/writes.md)). A writable database names `write_tables`, `create_schemas` or both. It is `read` by default.

**In a space, names per environment.** Notebooks name `crm`, never a host or a secret; each environment says which connection a name means:

```bash
curl -su alice:… -X PUT "$URL/v1/spaces/$SPACE/connections" -H 'Content-Type: application/json' -d '{
  "default_environment": "dev",
  "environments": {"dev": {"crm": "crm-dev"}, "prod": {"crm": "crm-prod"}}}'
```

With `default_environment`, an owner declares the space's names from these bindings: every environment binds the same names. Without it, you bind your own connections to the names already declared, partly if you like; the answer's `missing` lists, per environment, the names you haven't bound. `GET/PUT …/names` reads and sets the declarations alone (owners set them; [use/sharing.md](../use/sharing.md)). Notebooks then read them with `nbsandbox.sql("SELECT … FROM crm.orders")`, in the environment the run names: [connect/overview.md](../connect/overview.md).

---

The API guide: [The HTTP API](overview.md) · [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · [Schedules](schedules.md) · **Sessions and connections** · [Errors and retries](errors.md) · [gRPC](grpc.md)
