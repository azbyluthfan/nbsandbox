[Docs](../README.md) › [Use](README.md) › Schedules

# Schedules

A schedule runs a notebook, or calls a published function, at set times: a report every weekday at 08:00, a table refreshed every hour, a check every 15 minutes. It belongs to a space, its runs act as **you**, the person who made it, and it keeps a record of every time it fired and what happened. No cron job outside nbsandbox, and no long-lived token kept for one. The design is in [../design/scheduled-runs.md](../design/scheduled-runs.md).

## What a schedule has

- **A name**, unique in the space, like a function's (lowercase letters, digits, `-` and `_`). It can't change.
- **A target:** a **notebook** of the space, by path, run as it is at each fire, like starting a run (a Python script, `.py`, too: give its path as `notebook`; see [runs.md](runs.md#python-scripts)); or a **function**, by name, called like an invocation: a pinned `version`, or without one the latest version at each fire.
- **Parameters**, checked against the notebook's or function's input contract when you save the schedule, and again at each fire (the notebook may have changed since).
- **An environment and a size**, as for a run ([runs.md](runs.md), [connect/use.md](../connect/use.md)). Without them, the space's default environment and the default size.
- **When:** a **cron expression** and a **time zone**.
- **On or paused**, and, when paused, who paused it, when and why.

## When it fires: cron and time zones

Five fields, separated by spaces: minute, hour, day of the month, month, day of the week.

| Expression | Fires |
|---|---|
| `0 8 * * *` | every day at 08:00 |
| `0 8 * * 1-5` | weekdays at 08:00 |
| `30 6 1 * *` | on the 1st of each month at 06:30 |
| `0 */2 * * *` | every two hours, on the hour |
| `*/15 9-17 * * MON-FRI` | every 15 minutes from 09:00 to 17:45 on weekdays |
| `0 0 1 JAN,JUL *` | at midnight on 1 January and 1 July |

Each field takes a number, `*` (any), a range (`1-5`), a list (`1,15`), a step (`*/15`, `0-30/10`), and month and day names (`JAN`, `MON`). Sunday is `0` (or `SUN`). When both the day of the month and the day of the week are given, either one matching is enough, as in classic cron. Shortcuts such as `@daily` aren't accepted: write the five fields.

The **time zone** is an IANA name (`Asia/Jakarta`, `Europe/Berlin`, `America/New_York`; default `UTC`). The expression is read on that zone's clock, so `0 8 * * *` in `Europe/Berlin` stays 08:00 in Berlin all year, through daylight saving changes:

- **When the clocks go forward,** a time that doesn't exist that night (02:30 when 02:00 becomes 03:00) fires once, when the jump ends (03:00).
- **When the clocks go back,** a time that happens twice (01:30 when 02:00 becomes 01:00) fires once, the first time.

A schedule that would fire **closer together than the server allows** (`schedules.min_interval`, 5 minutes unless your operator changed it) is refused when you save it, saying how close it fires. So is an expression that never fires (`0 0 30 2 *`).

A schedule shows its **next five fire times**, so you can check what you wrote.

## Who the runs act as

A scheduled run is **your** run, as if you had started it at that moment: your role in the space, your connections bound in the space (in a shared space, [sharing.md](sharing.md)), your run limits. There is no token at fire time, so nbsandbox **checks again at every fire**, from its own records:

- you still have `write` in the space (to run a notebook) or `read` (to call a function);
- the space, the notebook or the function version, and the environment still exist;
- the connection names the target reads are still bound for you in that environment.

If one of these fails, nbsandbox **pauses the schedule** with the reason ("bob is no longer a member of the space", "the notebook reports/daily.ipynb no longer exists") and records the fire as refused. Nothing fires again until it is resumed, after fixing the cause.

A schedule can't use a connection whose credential is supplied per run (`credential: per_run`): nobody is there to supply one. Saving such a schedule is refused, naming the connection.

## When a fire can't start at once

Every fire is recorded with its **outcome**:

| Outcome | What happened |
|---|---|
| `started` | a run was started; `run_id` is it, and `run_status` its status now |
| `skipped` | no run, and the schedule goes on: the reason says why (below) |
| `refused` | no run: a check failed (the schedule was paused, if you lost access) or the run was refused |
| `pending` | being started, or waiting for the space (the reason says "waiting: …") |

- **The previous run is still queued or running:** the fire is **skipped** ("the run of 2027-03-01 08:00 CET was still running"). A schedule never piles up runs behind each other: make its runs shorter than its interval.
- **The space is busy:** a notebook run needs the space's single write slot. If another run or a read-write [session](sessions.md) holds it, the fire **waits**, trying again every 30 seconds, for up to a quarter of the interval to the next fire (at most an hour), then is skipped ("the space stayed busy"). A function call reads a published version and never waits.
- **nbsandbox was down at the fire time:** when it is back, a schedule that missed fires starts **one** run, for the latest missed time, if that time is less than a quarter of the interval ago (at most an hour); the others are recorded as skipped ("nbsandboxd was down at this time"). A schedule never runs a backlog.
- **A run limit is reached, the space's packages are still building or failed, or the parameters no longer match the contract:** the fire is **refused** with the message the API would give. The schedule stays on: the next fire may succeed. Only the access checks above pause it.

The fires are kept as long as runs are (`runs.retention`, 30 days by default). The runs are ordinary runs, listed with the others; each carries its `schedule` (ID and name) and its `fire_time`.

## Who can do what

| | creator | owner of the space | anyone with a role |
|---|---|---|---|
| See the space's schedules and their fires | ✓ | ✓ | ✓ |
| Change what it runs or when | ✓ | | |
| Fire it now, resume it | ✓ | | |
| Pause it, delete it | ✓ | ✓ | |

To create a schedule you need the role its target needs (`write` for a notebook, `read` for a function), and, with a token from an identity provider, the scope `nbsandbox.schedules` ([../reference/scopes.md](../reference/scopes.md)). A schedule keeps acting after the token that made it has expired, so your identity provider grants that scope on purpose. Basic-auth users have it.

An owner who isn't the creator can stop a schedule but not make it run something else, because its runs act as someone else. To take a schedule over, delete it and create your own. When a member leaves the space, their schedules pause at their next fire. An administrator can pause any schedule, for example when someone leaves the organisation (`POST /v1/admin/schedules/{id}/pause`).

## In the web UI

A space's page has a **Schedules** section: each schedule with its target, whether it is on, its next fire in your local time, and how its last fire went. **New schedule** creates one: a name, a notebook (or a Python script) or a function (a pinned version, or the latest), a cron expression (or one of the common ones), a time zone (yours by default), parameters as JSON, and an environment. The size isn't offered there yet: set it through the API.

A schedule's page shows its next five fire times, in its time zone and in yours, and its recent fires with their outcome, reason and run (a fire's row opens its run). The buttons are the ones you may use: **Fire now**, **Change** and **Resume** for its creator; **Pause** and **Delete** for its creator or an owner of the space. A run a schedule started says so on its page, with the fire time.

Signed in through an identity provider, creating and managing schedules needs `nbsandbox.schedules` in the UI's scopes ([web UI sign-in](../auth/web-ui-sign-in.md)).

## With the API

Runs started at set times, as the schedule's creator: what a schedule is, cron, time zones and what happens when a fire can't start are in [use/schedules.md](schedules.md). Every field and status code is in [api/openapi.yaml](../../api/openapi.yaml) (tag `schedules`); gRPC's `ScheduleService` has the same operations ([../reference/grpc.md](../reference/grpc.md)). The examples use the `nb` helper from [Basics](../reference/http-api.md#basics).

| | Scope | Who |
|---|---|---|
| `GET …/schedules`, `GET …/schedules/{name}`, `GET …/schedules/{name}/fires` | `nbsandbox.read` | anyone with a role in the space |
| `POST …/schedules` | `nbsandbox.schedules` | `write` for a notebook, `read` for a function; the caller becomes its creator |
| `PATCH …/schedules/{name}`, `POST …/resume`, `POST …/fire` | `nbsandbox.schedules` | its creator |
| `POST …/pause`, `DELETE …/schedules/{name}` | `nbsandbox.schedules` | its creator, or an owner of the space |
| `POST /v1/admin/schedules/{schedule_id}/pause` | `nbsandbox.admin` | administrators |

### Examples

```bash
# A report every weekday at 08:00 Jakarta time, as alice:
curl -u alice:… -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules" -H 'Content-Type: application/json' -d '{
  "name": "daily-report", "notebook": "reports/daily.ipynb", "parameters": {"region": "jakarta"},
  "cron": "0 8 * * 1-5", "time_zone": "Asia/Jakarta"}'

# Refresh a table every hour by calling version 3 of a function, in prod:
curl -u alice:… -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules" -H 'Content-Type: application/json' -d '{
  "name": "refresh-sales", "function": "refresh", "version": 3, "environment": "prod", "cron": "0 * * * *"}'

# Try it now (the next fire time doesn't move), then see what it did:
curl -u alice:… -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fire"
curl -u alice:… "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fires"
curl -u alice:… "$NBSANDBOX_URL/v1/spaces/$SPACE/runs?schedule=daily-report"

# Move it to 07:30, pause it for the holidays, turn it back on:
curl -u alice:… -X PATCH "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report" -H 'Content-Type: application/json' -d '{"cron": "30 7 * * 1-5"}'
curl -u alice:… -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/pause" -H 'Content-Type: application/json' -d '{"reason": "holidays"}'
curl -u alice:… -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/resume"
```

A resumed schedule fires next at its next time from now: the times it missed while paused don't fire. The API in full: [schedules.md](schedules.md).

### Create one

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

### Change, pause, resume, delete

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

### Fire it now

```bash
nb -X POST "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fire"
```
```json
{"fire_time": "2027-02-26T09:12:31.418Z", "manual": true, "fired_by": "alice", "outcome": "started",
 "run_id": "a93e…", "run_status": "queued", "decided_at": "…"}
```

A test of the schedule: the same checks and rules as a fire at its time, except that it never waits for the space (busy: `skipped` at once) and it fires a paused schedule too. Its next fire time doesn't move. The answer is `201` with the fire, whatever its outcome; `Location` is the run when one started. A failed access check pauses the schedule, as it would at its time.

### Its fires and its runs

```bash
nb "$NBSANDBOX_URL/v1/spaces/$SPACE/schedules/daily-report/fires?limit=50"
nb "$NBSANDBOX_URL/v1/spaces/$SPACE/runs?schedule=daily-report"
```

- **Fires,** newest first, paged with `next_cursor`: `fire_time`, `outcome` (`pending`, `started`, `skipped`, `refused`), `reason`, `run_id` and `run_status` (the run's status now). Kept as long as runs (`runs.retention`).
- A schedule's view carries its **`last_fire`**, with its run's status: enough for a list of schedules with how each last went.
- **Runs** a schedule started are ordinary runs with `"schedule": {"id": "5b0e…", "name": "daily-report"}` and `"fire_time"`. Follow them as any run ([runs.md](runs.md)); `?schedule=<name>` lists only them.

### Retries and duplicates

Each fire time is recorded once, whatever the number of API processes, and its run is submitted with the idempotency key `schedule:<id>:<fire time>`, so a fire resubmitted after a node died starts no second run. Creating a schedule has no `Idempotency-Key`: retrying a create that went through answers `409` (the name is taken), which is safe.
