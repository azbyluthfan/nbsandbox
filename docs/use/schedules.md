[Docs](../README.md) › [Use](README.md) › Schedules

# Schedules

A schedule runs a notebook, or calls a published function, at set times: a report every weekday at 08:00, a table refreshed every hour, a check every 15 minutes. It belongs to a space, its runs act as **you**, the person who made it, and it keeps a record of every time it fired and what happened. No cron job outside nbsandbox, and no long-lived token kept for one. The design is in [project/plan-scheduled-runs.md](../project/plan-scheduled-runs.md).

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

To create a schedule you need the role its target needs (`write` for a notebook, `read` for a function), and, with a token from an identity provider, the scope `nbsandbox.schedules` ([auth/scopes.md](../auth/scopes.md)). A schedule keeps acting after the token that made it has expired, so your identity provider grants that scope on purpose. Basic-auth users have it.

An owner who isn't the creator can stop a schedule but not make it run something else, because its runs act as someone else. To take a schedule over, delete it and create your own. When a member leaves the space, their schedules pause at their next fire. An administrator can pause any schedule, for example when someone leaves the organisation (`POST /v1/admin/schedules/{id}/pause`).

## In the web UI

A space's page has a **Schedules** section: each schedule with its target, whether it is on, its next fire in your local time, and how its last fire went. **New schedule** creates one: a name, a notebook (or a Python script) or a function (a pinned version, or the latest), a cron expression (or one of the common ones), a time zone (yours by default), parameters as JSON, and an environment. The size isn't offered there yet: set it through the API.

A schedule's page shows its next five fire times, in its time zone and in yours, and its recent fires with their outcome, reason and run (a fire's row opens its run). The buttons are the ones you may use: **Fire now**, **Change** and **Resume** for its creator; **Pause** and **Delete** for its creator or an owner of the space. A run a schedule started says so on its page, with the fire time.

Signed in through an identity provider, creating and managing schedules needs `nbsandbox.schedules` in the UI's scopes ([web UI sign-in](../auth/web-ui-sign-in.md)).

## Examples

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

A resumed schedule fires next at its next time from now: the times it missed while paused don't fire. The API in full: [api/schedules.md](../api/schedules.md).
