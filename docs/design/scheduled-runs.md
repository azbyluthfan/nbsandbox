[Docs](../README.md) › [Project](../project/README.md) › Design: scheduled runs

# Plan: scheduled runs

**Status (2026-12-17):** built (2026-12-16) and released in v0.7.0, the web UI of S5 included. Where the build settles what this plan left open, or differs from it:

- **Fire-time rules:** the "quarter of the interval (at most an hour)" window (missed fires, waiting for the write slot) has a floor of two polls (30 s), so a schedule at the minimum interval can still wait and catch up a little. A waiting fire retries every 30 s (two polls).
- **Daylight saving:** a time skipped by the clocks going forward fires once when the jump ends; a time repeated when they go back fires once, the first time.
- **Who may do what:** changing a schedule, resuming it and firing it now are its creator's; pausing and deleting, the creator's or an owner's. Resuming makes the fire-time checks again and fires next from now (missed times don't fire). The name can't change, and follows the rules of function names.
- **Fire now** never waits for a busy space (it is skipped at once), fires a paused schedule too, and is recorded with `manual` and who fired it; a failed access check pauses the schedule as a fire at its time would.
- **An unreadable schedule** (its time zone gone from the database) is paused with the reason, as an access failure is.
- **Turned off** (`schedules.enabled: false`): schedules can still be listed, paused and deleted; creating, changing, resuming and firing answer `409`. Limits answer `413`, as a space's file limits do.
- **The run limit** a scheduled run counts toward is the one runs already use: `quotas.max_runs` per space creator, `quotas.max_calls` per caller of a function (the schedule's creator).
- **The web UI** differs from S5: the cron field offers common presets (every hour, every day at 08:00…), not a plain-language preview of the expression; schedules are made from the space's Schedules section, and a notebook's run menu has no "Schedule…" entry; the form has no size field (a schedule made there runs at the default size). Users signed in to the web UI with OIDC need `nbsandbox.schedules` added to `ui.oidc.scopes`, which doesn't ask for it by default.
- **Tests:** `NBSANDBOX_SCHEDULES_POLL` (no settings-file key) lets the integration tests poll every 2 s; `min_interval` can be as low as 1 minute (the tests and the soak use it).

## Why

Today a notebook runs when something calls the API. A report every morning, a table refreshed every hour or a check every 15 minutes needs a cron job outside nbsandbox, with a stored token that can start runs, and something to notice when it stops firing. Every caller builds the same thing, and a long-lived token kept for it is a credential that can do anything its scopes allow.

A schedule inside nbsandbox starts a run at set times, as the user who made it, with the parameters, environment and size they chose, and keeps a record of every time it fired and what happened.

## S1. What a schedule is

A schedule belongs to a space and has:

- **A name**, unique in the space (like a function's).
- **A target**, one of:
  - **a notebook**, by path: each fire runs the file as it is at that moment, like `POST /v1/spaces/{id}/runs`;
  - **a function**, by name and optionally a version: each fire calls it, like `…/functions/{name}/invoke`. Without a version, the latest at the time of the fire.
- **Parameters**, checked against the notebook's or function's input contract when the schedule is created or changed, and again at each fire (the notebook may have changed).
- **An environment and a size**, as for a run.
- **When**: a cron expression (five fields: minute, hour, day of month, month, day of week) and an IANA time zone (default `UTC`), so "08:00 in Asia/Jakarta" stays 08:00 through daylight saving changes elsewhere. Fires closer together than `schedules.min_interval` (default 5 minutes) are refused when the schedule is saved.
- **On or paused**, and, when nbsandbox paused it, why.
- **Its creator**, who the runs act as (S2).

A schedule can't use a connection whose credential is supplied per run (`credential: per_run`): there's no user present to supply one. Saving such a schedule is refused, naming the connection.

## S2. Who a scheduled run acts as

- **The run's owner is the schedule's creator**, as if they had started it: their role in the space, their bound connections in a shared space, their run limits (`quotas.max_runs`, `quotas.max_calls`).
- **A new scope, `nbsandbox.schedules`,** is needed to create, change, pause, resume and delete schedules. A schedule keeps acting after the token that made it has expired, which is more than `nbsandbox.runs` allows, so an identity provider grants it on purpose. Reading schedules needs `nbsandbox.read`. Basic-auth users hold it, as they hold every scope except admin. Not a breaking change: nothing that works today needs it.
- **Checked again at every fire,** from nbsandbox's own records (there is no token then):
  - the creator still has `write` in the space (for a notebook) or `read` (for a function);
  - the space, the notebook or function, and the environment still exist;
  - the connections the target uses are still bound for the creator.
  
  If one fails, the schedule is **paused** with the reason, and the fire is recorded as refused. Nothing fires again until someone resumes it after fixing the cause.
- **Who can manage it:** its creator, and the space's owners. A space owner who isn't the creator can pause and delete it but not change what it runs, since the runs act as someone else. Taking a schedule over (to make the runs act as yourself) is deleting it and creating your own.
- **When the creator leaves:** removing a member or transferring the space pauses that member's schedules at the next fire, by the checks above. An administrator can pause any schedule (`POST /v1/admin/schedules/{id}/pause`), for example when a user is offboarded at the identity provider, which nbsandbox can't see without a token.

## S3. Firing

- **API nodes fire schedules,** not workers: the fire is a submission, like a call to the API. Any number of API nodes can run; each looks every 15 seconds for schedules that are due.
- **Exactly once per fire time:**
  1. In one transaction, a node takes due schedules with `FOR UPDATE SKIP LOCKED`, records a **fire** (schedule, fire time, `pending`) and moves the schedule's next fire time forward.
  2. After the commit it submits the run with the idempotency key `schedule:<id>:<fire time>`, and records the run on the fire.
  3. A fire still `pending` after a minute (its node died between the steps) is submitted again by any node; the idempotency key makes that harmless.
- **The fires are the history:** `GET …/schedules/{name}/fires` lists each fire's time, its outcome (`started` with the run's ID, `skipped` or `refused`) and why. Fires are kept as long as runs are (`runs.retention`). The runs themselves are ordinary runs, listed with the others, carrying `schedule` and `fire_time`.

## S4. When a fire can't start at once

- **The previous run is still queued or running:** the fire is **skipped** ("the run of 08:00 was still running"). Schedules never pile up runs behind each other.
- **The space is busy:** a notebook run needs the space's single write slot. If a run or a read-write session holds it, the fire **waits**, retrying every 30 seconds, until the slot is free or a quarter of the interval to the next fire has passed (at most an hour), and is then skipped. A function call reads a published version and never waits.
- **nbsandbox was down at the fire time:** when it comes back, a schedule that missed fires starts **one** run, for the latest missed time, if that time is less than a quarter of the interval ago (at most an hour); the others are recorded as skipped ("nbsandboxd was down"). A schedule never runs a backlog.
- **A run limit is reached, packages fail, or the notebook's contract no longer accepts the parameters:** the fire is recorded as refused, with the API's message. The schedule stays on: the next fire may succeed. Only the access checks of S2 pause it.

## S5. API, gRPC, MCP and the web UI

- **HTTP:**
  - `GET, POST /v1/spaces/{id}/schedules`
  - `GET, PATCH, DELETE /v1/spaces/{id}/schedules/{name}`
  - `POST …/schedules/{name}/pause`, `…/resume`, `…/fire` (fire now, as a test; it doesn't move the next fire)
  - `GET …/schedules/{name}/fires`
  - a schedule's view shows its next fire times (the next five), its last fire and its run.
- **gRPC:** a `ScheduleService` with the same operations.
- **MCP:** list schedules and their fires (read-only); creating schedules is left to people and services.
- **Web UI:** a Schedules section in the space: the list with next and last fire, a form (cron with a plain-language preview, "every day at 08:00 Asia/Jakarta"), pause and resume, fire now, and the fires with links to their runs. A notebook's run menu gets "Schedule…".
- **Audit:** creating, changing, pausing, resuming, deleting and firing now are audited, as is every pause nbsandbox makes itself.

## S6. Limits and settings

```yaml
schedules:
  enabled: true
  min_interval: 5m       # the shortest time between two fires of a schedule
  max_per_space: 20
  max_per_creator: 100
```

- Scheduled runs count against the creator's `quotas.max_runs`, like their other runs.
- Every setting has an environment variable, as the others do.

## S7. Data

- **Migration 26:**
  - `schedules`: space, name, creator, target (notebook path, or function and version), parameters, environment, size, cron, time zone, on or paused and why, next fire time, created and changed times; unique on space and name; an index on the next fire time of schedules that are on.
  - `schedule_fires`: schedule, fire time, outcome, reason, run; unique on schedule and fire time.
  - `runs`: `schedule_id` and `fire_time`, null for other runs.
- Deleting a space deletes its schedules and their fires. Deleting a schedule keeps its runs.
- **Cron parsing:** a small, maintained library (`github.com/robfig/cron/v3`'s standard parser), checked by a fuzz test and against time zone changes.

## S8. Tests

- **Unit:**
  - parsing, the minimum interval and next fire times across daylight saving changes;
  - the access checks and each pause reason;
  - skip, wait and missed-fire rules, with a fake clock.
- **Store:** two nodes taking due schedules at once fire each one once; a fire left pending is submitted again, once.
- **Integration (dev stack):**
  - a schedule every minute fires, its runs carry `schedule` and `fire_time`, and its fires list matches;
  - a slow run makes the next fire skip;
  - a read-write session makes a notebook fire wait, then start when the session ends;
  - removing the creator from the space pauses the schedule;
  - restarting nbsandboxd across a fire time starts one run, not a backlog;
  - two API nodes (the cluster stack) fire each time once.
- **Soak:** the 12 h soak gets a few schedules every minute next to its other load, and checks that every fire time has exactly one fire.

## Not in this plan

- **Notifications** when a fire fails (email, webhooks): a run's events can already be followed; notifications are a feature of their own.
- **Dependencies between schedules** (run B after A succeeds): a workflow engine, not a schedule.
- **Schedules on intervals** ("every 90 minutes") that cron can't say: cron covers the requests we know of.
