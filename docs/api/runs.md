[Docs](../README.md) › [Call it from code](README.md) › Runs

# Runs through the API

Starting a run, collecting its outputs, publishing a notebook as a function, and following progress. The examples use the `nb` helper from [Basics](overview.md#basics).

## 2. Run a notebook and collect its outputs

```
POST …/runs ──► queued ──► running ──► succeeded | failed | oom | kernel_died | timeout | cancelled | interrupted | platform_error
                  │            │                  │
                  │            │                  └─► GET …/result, …/output.html, …/artifacts
                  │            └─► GET …/log/stream (live output)
                  └─► GET …/runs/{run_id}/events (status changes)
```

**Start it:**

```bash
nb -H 'Content-Type: application/json' \
   -d '{"notebook": "forecast.ipynb", "parameters": {"region": "bandung", "cfg": {"months": 4}}}' \
   "$NBSANDBOX_URL/v1/spaces/$SPACE/runs"
```
```json
{"id": "a93e…", "space_id": "6f1c…", "notebook": "forecast.ipynb", "notebook_sha256": "…", "owner": "alice",
 "parameters": {"cfg": {"months": 4}, "region": "bandung"}, "status": "queued", "queue_position": 1,
 "created_at": "…"}
```

- **A notebook or a Python script:** `notebook` is the path of a `.ipynb` file, or of a `.py` script (UTF-8), which runs as a notebook would; its parameters are global variables set before its first line, and a failure names its line ([use/runs.md](../use/runs.md#python-scripts)).
- **Python only:** a notebook whose kernel is another language (R, Julia, …) is refused with `400 bad_request`, before anything runs. Publishing one is refused the same way.
- **`parameters`** is a JSON object. Each top-level key becomes a Python variable after the cell tagged `parameters`, so keys must be valid Python names. Values can be any JSON (nested objects and arrays, `null`), up to 32 levels deep and 1 MiB in total by default.
- **The notebook is snapshotted** when you submit: editing it afterwards doesn't change this run. `notebook_sha256` says which version ran.
- **`"space": "read-only"`** mounts the space's files read-only. Such runs can't change the space, so they may run alongside others.
- **`"environment": "prod"`** reads the space's connection names in that environment (the space's default otherwise); the run shows it as `environment` ([connect/overview.md](../connect/overview.md)).
- **One writing run per space:** while a run that can write the space is queued or running, starting another one is `409`. Wait for it, or cancel it.
- **`Idempotency-Key` header:** send one when you may retry the request (for example after a timeout). The same key and body within 24 hours return the original run with `200` instead of starting another; the same key with a different body is `422`.
- **`dependency_warnings`** on the run lists imports the runner image doesn't have. With the server's `dependency_check: reject`, such a run is refused with `422` instead.
- **`503`** means Docker is unavailable; retry after the `Retry-After` seconds.

**Wait for it to finish.** Pick one:

| How | When |
|---|---|
| `GET …/runs/{run_id}/result?wait=30s` | Simplest. Holds the request until the run finishes (at most 60 s): `200` with the result, or `202` with the run if it's still going; then ask again. |
| `GET …/runs/{run_id}/result` with `Accept: text/event-stream` (or `?stream=1`) | The result as a stream: a streamed output's items as they are made, then the result. See [6](#6-follow-progress-which-stream-to-use). |
| `GET …/runs/{run_id}/events` | One `status` event per change, the last one carrying the result. |
| `GET …/runs/{run_id}` | Polling. `status` and `queue_position` now; `result` once finished. |

**Read the result:** `GET …/runs/{run_id}/result` gives a short answer meant for programs: the `output` the notebook returned with `nbsandbox.output(...)` if it succeeded, otherwise an `error` with the reasons. A notebook that streams its output (`nbsandbox.emit`) returns the list of its items as `output`, with `items` (how many); if it failed after sending some, the result has both the `error` and the items so far, with `"partial": true`.

```json
{"run_id": "a93e…", "status": "failed",
 "error": {"kind": "execution_error", "fault": "notebook", "retryable": false,
           "message": "ValueError in cell 3: months must be positive",
           "cell_index": 3, "exception_type": "ValueError", "exception_message": "months must be positive"}}
```

Without `?wait=`, asking before the run has finished is `409` with `"status": "queued"` or `"running"`.

`GET …/runs/{run_id}` has the full record instead: timings, resource use, limits and the runner image, in `result`.

**Collect the outputs:**

| Endpoint | What |
|---|---|
| `GET …/runs/{run_id}/output.html` | The executed notebook as HTML, for people (served sandboxed: no scripts). |
| `GET …/runs/{run_id}/output.ipynb` | The executed notebook. Partial if the run didn't succeed. |
| `GET …/runs/{run_id}/log` | The console output (stdout, stderr, errors). |
| `GET …/runs/{run_id}/artifacts` | Files the notebook wrote to `NBSANDBOX_OUTPUT_DIR`; download one with `…/artifacts/{path}`. |
| `POST …/runs/{run_id}/promote` | Copy an artifact into the space's files: `{"artifact": "chart.png", "to": "reports/chart.png"}`. `409` if `to` exists. |

A run's outputs live outside the space's files, so runs can't read each other's outputs. Promote an artifact when the next run should use it.

**Cancel:** `POST …/runs/{run_id}/cancel`, optionally with `{"reason": "superseded"}`. `202`: a queued run is cancelled at once; a running one stops shortly after and ends as `cancelled`, with `cancelled_by` and `cancel_reason` in the result. A run that has already finished is `409`.

**Clean up:** `DELETE …/runs/{run_id}` removes a finished run's outputs (`409` while it's active). `GET …/runs` lists runs, newest first, filtered with `status`, `created_after` and `created_before`.

## 5. Publish a notebook and call it from another service

A notebook can serve as a **function**: another service sends JSON parameters and gets JSON back. Publishing freezes the notebook and the files it needs into an immutable version, so editing the space doesn't affect callers.

```
POST …/functions/{name}/versions ──► version 1, 2, …
POST …/functions/{name}/invoke?wait=30s ──► 200 {output} | 200 {error} | 202 run (keep waiting) | 400 invalid_parameters
```

```bash
# Publish (the first publish creates the function):
nb -H 'Content-Type: application/json' -d '{"notebook": "forecast.ipynb", "files": ["models/model.pkl", "data"]}' \
   "$NBSANDBOX_URL/v1/spaces/$SPACE/functions/forecast/versions"

# Call the latest version and wait up to 30 s:
nb -H 'Content-Type: application/json' -d '{"parameters": {"region": "bandung"}}' \
   "$NBSANDBOX_URL/v1/spaces/$SPACE/functions/forecast/invoke?wait=30s"
```

- **Pin a version** with `…/functions/forecast/versions/2/invoke`.
- **`"environment"`** in the body picks the space environment a function that reads connections uses; it must bind the names the version declares (`connections` on the version), or the call is `400` ([connect/use.md](../connect/use.md#6-in-a-published-function)).
- **The answer is the same result** as `GET …/runs/{run_id}/result` in [2](#2-run-a-notebook-and-collect-its-outputs). A call is an ordinary run, so its log, outputs and events work the same way.
- **A contract** (JSON Schemas in the notebook's metadata) checks parameters before anything runs (`400 invalid_parameters` with `problems`) and checks the output afterwards (`failed`, `output_invalid`). `GET …/functions/{name}/contract` returns it.
- **Calls run side by side**, see the bundle read-only, and don't block the space's other runs.

The notebook side (`nbsandbox.output`, `nbsandbox.parameters`), contracts, error kinds and client examples are in [functions.md](functions.md).

## 6. Follow progress: which stream to use

All streams are Server-Sent Events (`text/event-stream`). They send a heartbeat comment every 15 s, and you resume them with the `Last-Event-ID` header (or `?after=N`) without losing or repeating anything. Browsers' `EventSource` does this by itself; with other clients, remember the last `id:`.

| Stream | Events | Ends | Use it for |
|---|---|---|---|
| `GET …/runs/{run_id}/result` as a stream (`Accept: text/event-stream` or `?stream=1`) | `item` per item of a streamed output as soon as it's made (its `id` is the item's number), `progress` with `?include=progress`, then `result` | after `result` | using a result as it's made, e.g. drawing a chart as data arrives |
| `GET …/runs/{run_id}/events` | `status` per change: `queued` (with `queue_position`), `running`, then the final status with `result`; `progress` and `cell` with `?include=progress,cell` | after the final status | waiting for one run or call |
| `GET /v1/spaces/{id}/events` | the same events for every run in the space; `?function=forecast` for one function's calls | when you disconnect | a service making many calls: one connection instead of polling each |
| `GET …/runs/{run_id}/log/stream` | `line` per log line (its `id` is the line number), then `done` with the final status | after `done` | showing the notebook's console output live |

```
id: 42
event: status
data: {"run_id":"a93e…","status":"running"}

id: 45
event: status
data: {"run_id":"a93e…","status":"succeeded","result":{"run_id":"a93e…","status":"succeeded","output":{…}}}
```

**A streamed output** (the notebook calls `nbsandbox.emit(item)`):

```
id: 1
event: item
data: {"run_id":"a93e…","kind":"item","index":1,"total":3,"item":{"region":"jakarta","total":1200}}

event: result
data: {"run_id":"a93e…","status":"succeeded","items":3,"output":[{"region":"jakarta",…},…]}
```

The items are exactly the list in the result's `output` (item *i* is `output[i-1]`), so a client can follow the stream, reconnect with `Last-Event-ID`, or read the JSON result afterwards, and deduplicate by run ID and index. A run that fails after sending items still has them: the result carries the `error` and `output` = the items so far, `"partial": true`. A notebook that returns one value sends just the `result` event. See [functions-call.md](functions-call.md#5-streamed-output).

**What a run reports while it works,** with `?include=` (data: `RunEvent` in the spec):
- **`progress`:** `nbsandbox.progress(fraction, message)`: `{"kind":"progress","fraction":0.4,"message":"3 of 8 regions"}`.
- **`cell`:** a code cell started or finished: `{"kind":"cell","cell_index":3,"state":"finished","outcome":"ok","duration_seconds":1.2}`, numbered as in the uploaded notebook (none for a Python script).

They come from the notebook, so treat them as information, not as facts about the run.

**Other events:**
- **`shutdown`:** nbsandboxd is restarting. Reconnect in a few seconds with `Last-Event-ID`.
- **`pruned`** (status streams): you resumed from before the oldest kept event (kept 24 h, `runs.event_retention`). Re-read the runs you were waiting for with `GET …/runs/{run_id}`.
- **`dropped`** (log stream): you fell too far behind. nbsandboxd no longer sends it (a slow reader just reads at its own pace), but a client should still handle it: reconnect with `Last-Event-ID`.

Without SSE, poll with `GET …/runs/{run_id}/result?wait=30s`: one request per 30 s, answered as soon as the run finishes.

---

The API guide: [The HTTP API](overview.md) · [Spaces and files](spaces-and-files.md) · **Runs** · [Schedules](schedules.md) · [Sessions and connections](sessions-and-connections.md) · [Errors and retries](errors.md) · [gRPC](grpc.md)
