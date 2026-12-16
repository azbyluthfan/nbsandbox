[Docs](../README.md) › [Call it from code](README.md) › Schedules

# Schedules through the API

Runs started at set times, as the schedule's creator: what a schedule is, cron, time zones and what happens when a fire can't start are in [use/schedules.md](../use/schedules.md). Every field and status code is in [api/openapi.yaml](../../api/openapi.yaml) (tag `schedules`); gRPC's `ScheduleService` has the same operations ([grpc.md](grpc.md)). The examples use the `nb` helper from [Basics](overview.md#basics).

| | Scope | Who |
|---|---|---|
| `GET …/schedules`, `GET …/schedules/{name}`, `GET …/schedules/{name}/fires` | `nbsandbox.read` | anyone with a role in the space |
| `POST …/schedules` | `nbsandbox.schedules` | `write` for a notebook, `read` for a function; the caller becomes its creator |
| `PATCH …/schedules/{name}`, `POST …/resume`, `POST …/fire` | `nbsandbox.schedules` | its creator |
| `POST …/pause`, `DELETE …/schedules/{name}` | `nbsandbox.schedules` | its creator, or an owner of the space |
| `POST /v1/admin/schedules/{schedule_id}/pause` | `nbsandbox.admin` | administrators |

## Create one

```bash
nb -H 'Content-Type: application/json' -d '{
      "name": "daily-report", "notebook": "reports/daily.ipynb", "parameters": {"region": "jakarta"},
      "environment": "prod", "cron": "0 8 * * 1-5", "time_zone": "Asia/Jakarta"}' \
   "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules"
```
```json
{"id": "5b0e…", "space_id": "6f1c…", "name": "daily-report", "creator": "alice",
 "notebook": "reports/daily.ipynb", "parameters": {"region": "jakarta"}, "environment": "prod",
 "cron": "0 8 * * 1-5", "time_zone": "Asia/Jakarta", "state": "on",
 "next_fires": ["2027-03-01T01:00:00Z", "2027-03-02T01:00:00Z", "2027-03-03T01:00:00Z", "2027-03-04T01:00:00Z", "2027-03-05T01:00:00Z"],
 "created_at": "…", "updated_at": "…"}
```

- **The target:** `notebook` (a path in the space), or `function` with an optional `version` (none: the latest at each fire). Not both.
- **`cron`** (five fields) is required; **`time_zone`** is an IANA name, `UTC` by default. `next_fires` are the next five fire times, in UTC.
- **Checked as a fire checks it,** so a schedule that can't fire isn't saved: the caller's role, the notebook or function version, the environment, the caller's bindings for the names the target reads (`400` or `404`, saying what is missing), the parameters against the input contract (`400` `invalid_parameters`, with `problems`), the size (`403` without its scope). A name whose connection takes a credential per run is refused (`400`).
- **Refused:** a `cron` firing closer than `schedules.min_interval` (`400`, saying how close), a name in use (`409`), the space's or your schedules at their limit (`413`, `schedules.max_per_space`, `schedules.max_per_creator`), schedules turned off on this server (`409`).

## Change, pause, resume, delete

```bash
nb -X PATCH -H 'Content-Type: application/json' -d '{"cron": "30 7 * * 1-5"}' "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report"
nb -X POST -H 'Content-Type: application/json' -d '{"reason": "holidays"}' "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/pause"
nb -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/resume"
nb -X DELETE "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report"
```

- **`PATCH`** sends only the fields that change; naming a notebook or a function replaces the target. The checks of creating it are made again. A new `cron` or `time_zone` fires next at its next time from now. The name can't change.
- **Paused,** a schedule has `"state": "paused"` and `"paused": {"by": "alice", "reason": "holidays", "at": "…"}`, and no `next_fires`. When nbsandbox paused it because a check failed at a fire, `by` is `nbsandbox` and the reason says what failed. Pausing a paused schedule changes nothing.
- **Resuming** makes the checks again (`400`/`403`/`404` if the cause is still there) and fires next at its next time from now; the times missed while paused don't fire. Resuming a schedule that is on is `409`.
- **Deleting** a schedule deletes its fires; its runs stay, with the schedule's ID and without its name.

## Fire it now

```bash
nb -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fire"
```
```json
{"fire_time": "2027-02-26T09:12:31.418Z", "manual": true, "fired_by": "alice", "outcome": "started",
 "run_id": "a93e…", "run_status": "queued", "decided_at": "…"}
```

A test of the schedule: the same checks and rules as a fire at its time, except that it never waits for the space (busy: `skipped` at once) and it fires a paused schedule too. Its next fire time doesn't move. The answer is `201` with the fire, whatever its outcome; `Location` is the run when one started. A failed access check pauses the schedule, as it would at its time.

## Its fires and its runs

```bash
nb "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fires?limit=50"
nb "$NBSANDBOX_URL/v1/spaces/$SPACE/runs?schedule=daily-report"
```

- **Fires,** newest first, paged with `next_cursor`: `fire_time`, `outcome` (`pending`, `started`, `skipped`, `refused`), `reason`, `run_id` and `run_status` (the run's status now). Kept as long as runs (`runs.retention`).
- A schedule's view carries its **`last_fire`**, with its run's status: enough for a list of schedules with how each last went.
- **Runs** a schedule started are ordinary runs with `"schedule": {"id": "5b0e…", "name": "daily-report"}` and `"fire_time"`. Follow them as any run ([runs.md](runs.md)); `?schedule=<name>` lists only them.

## Retries and duplicates

Each fire time is recorded once, whatever the number of API processes, and its run is submitted with the idempotency key `schedule:<id>:<fire time>`, so a fire resubmitted after a node died starts no second run. Creating a schedule has no `Idempotency-Key`: retrying a create that went through answers `409` (the name is taken), which is safe.

---

The API guide: [The HTTP API](overview.md) · [Spaces and files](spaces-and-files.md) · [Runs](runs.md) · **Schedules** · [Sessions and connections](sessions-and-connections.md) · [Errors and retries](errors.md) · [gRPC](grpc.md)
