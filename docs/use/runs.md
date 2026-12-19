[Docs](../README.md) › [Use](README.md) › Runs

# Runs

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

```bash
RUN=$(scripts/nbsandbox.sh runs start "$ID" forecast.ipynb '{"region":"EU","months":6}' | sed 's/.*"id":"\([^"]*\)".*/\1/')
scripts/nbsandbox.sh runs follow "$ID" "$RUN"
```

**Parameters** are injected by [papermill](https://papermill.readthedocs.io/): tag a cell `parameters` in your notebook with the defaults. The values you send are added in a new cell after it. Names must be Python identifiers, not keywords, at most 100 characters; values can be any JSON (strings, numbers, booleans, `null`, nested objects and arrays), at most 32 levels deep and 1 MiB in total by default (`runs.max_parameters`). `nbsandbox.parameters()` returns the same values as sent (object keys sorted).

**Snapshot:** a run executes the notebook **as it was when you started it**. Editing the file afterwards doesn't change a queued or running run.

**Returning a value:** call `nbsandbox.output(value)` in the notebook. When the run succeeds, `GET .../runs/{id}/result` returns it. For publishing a notebook as a function other services call, see [functions.md](functions.md).

**Returning items as they're ready:** instead of one value, a notebook can stream its output with `nbsandbox.emit(item)`, one call per item. Callers following the result get each item at once (see [following progress](#follow-progress-which-stream-to-use)), and the result's `output` is the list of items. A notebook either returns one value or streams items, never both: a notebook that calls both is refused when the run is started (`400`), and a call the check can't see (made indirectly) raises in its cell. If it fails part-way, the items it sent are kept in the result, marked partial. Items convert like `nbsandbox.output`, at most 64 KiB each, 1,000 per run and 1 MiB in total (`runs.max_output`, also the limit for a value `nbsandbox.output` returns); `emit()` sends at most 10 a second, waiting briefly rather than going faster.

**Progress:** `nbsandbox.progress(0.4, "3 of 8 regions")` tells callers watching (`?include=progress`) how far along it is. It never changes the result.

```python
import nbsandbox

for i, region in enumerate(regions):
    nbsandbox.emit({"region": region, "total": summarise(region)}, total=len(regions))
    nbsandbox.progress((i + 1) / len(regions), f"{i + 1} of {len(regions)} regions")
```

**Queue:** runs wait in a first-in, first-out queue. The server runs a fixed number at a time (`runs.concurrency`, 2 by default). A space has **one active run that can change its files at a time**: starting another while one is queued or running gives `409`. Runs started with `"space": "read-only"`, and function calls, see the files read-only and can run alongside. `queue_position` says where a queued run is (1 = next).

**Retrying safely:** send an `Idempotency-Key` header. Repeating the same request with the same key within 24 hours returns the original run instead of starting a second one.

**Cancel:** `scripts/nbsandbox.sh runs cancel "$ID" "$RUN"`. The kernel gets 5 seconds to stop, then it's killed. An optional body `{"reason": "..."}` is recorded with the result, along with who cancelled.

**Python scripts:** a `.py` file of the space runs where a notebook does: start a run of it, publish it as a function, or schedule it, giving its path as `notebook` ([Python scripts](#python-scripts)).

**Waiting for the end:** `GET .../runs/{id}/result?wait=30s` holds the request until the run finishes (at most 60 s; a longer wait is refused with `400`). `GET .../runs/{id}/events` streams its status changes (Server-Sent Events), and `GET .../spaces/{id}/events` streams those of every run in the space. See [functions.md](functions.md#follow-status-server-sent-events).

## Python scripts

A Python script (`.py`, UTF-8) runs as a notebook would, in the same runner image and with the same limits, log, result and artifacts:

```bash
scripts/nbsandbox.sh runs start "$ID" jobs/report.py '{"region":"EU","months":6}'
```

```python
# jobs/report.py
import sys
import nbsandbox

months = nbsandbox.parameters().get("months", 3)   # a default for a parameter that may be absent
print("report for", region, "from", __file__)       # region: a parameter, set before the script starts
nbsandbox.output({"region": region, "months": months})
```

- **Parameters** are global variables set **before** the script's first line, as papermill sets a notebook's after its `parameters` cell. A script has no such cell, so an assignment in the script (`months = 3`) replaces the value sent; for a default, read `nbsandbox.parameters()`, which returns the same values as sent (object keys sorted), or `globals().get("months", 3)`.
- **As `python jobs/report.py` would:** `__file__` is `/space/jobs/report.py`, `sys.argv` is `[__file__]`, `__name__` is `"__main__"`, the script's folder is first on `sys.path` (modules beside it import), and the working directory is `/space`. `sys.exit(0)` ends it successfully; any other exit status fails the run.
- **The log** is its stdout and stderr, as a notebook's. **The result**: `nbsandbox.output()` or `nbsandbox.emit()`, and files in `NBSANDBOX_OUTPUT_DIR`, as for a notebook.
- **A failure names its line:** the run's message is `line 5 of jobs/report.py raised ValueError: …` (just `jobs/report.py raised SystemExit: 1` when there is no line), and `result.error.cell_index` is null: a script has no cells. Run events report no `cell` steps for a script.
- **Under the hood** nbsandbox wraps the script as a notebook of three cells (an empty `parameters` cell, a few lines setting `__file__`, `sys.argv` and `sys.path`, then the script unchanged), so `output.ipynb` and `output.html` show that notebook, with the script's own output under it.
- **What differs from a notebook:** interactive [sessions](sessions.md) open notebooks only. A script has no metadata, so a function's contract is given when publishing it ([functions.md](functions.md#the-contract)). IPython syntax (`%magic`, `!command`) works, as in a cell, though a plain script shouldn't need it.

## What a run gets

Each run starts in a **fresh container** from the server's runner image:
- **No network.** Packages can't be installed at run time; a space's `requirements.txt` can add them before it, when the operator has turned that on ([packages.md](packages.md)). Databases, object storage and HTTP APIs are reached through the space's connections, by name, when the operator has turned them on ([connect/overview.md](../connect/overview.md)).
- **Only its own space's files**, at `/space`, its working directory: a copy taken when the run starts (read-only for function calls, or when the run asks for it). A run that can write the space has its changes written back when it ends; a file you edited meanwhile keeps your edit, and the run's version is kept beside it (`name.conflict-<run>.ext`). See [spaces-and-files.md](spaces-and-files.md#edit-a-file-without-overwriting-someone-elses-changes). Its outputs go to `/run`, its own folder: other runs and published functions don't exist inside. The rest of the file system is read-only, except `/tmp`.
- **Limits** (defaults; see `GET /v1/runtime` for this server's). An operator can offer **sizes** (say small and large): a run names one with `"size"`, and gets its limits ([operate/capacity.md](../operate/capacity.md#run-sizes)). Without one it gets the default size.

| Resource | Limit | When exceeded |
|---|---|---|
| Memory | 2 GiB, no swap | status `oom` |
| `/tmp` | 256 MiB, **counts toward memory** | `failed` with `error_kind: resource_tmp` (a write error in your code first); possibly `oom` |
| CPU | 1 core | slower, never stopped |
| Processes | 256 | `failed` with `error_kind: resource_pids` |
| Time | 10 minutes | status `timeout` |
| Runs queued or running | none, unless the operator sets `quotas.max_runs` (per space creator) or `max_calls` (per caller of functions) | refused when submitted: `429`, `quota_exceeded`; retry later |
| Disk | the space's quota (500 MB), checked every few seconds | `failed` with `error_kind: resource_disk`; its changes to the space are not stored |

## Packages

The runner image has a fixed set of packages: pandas, numpy, matplotlib and seaborn for data and charts, Altair for interactive charts (with vl-convert, to save them as images), pyarrow, and libraries for building decks, Word documents, workbooks and PDFs (python-pptx, python-docx, openpyxl, xlsxwriter, reportlab, pypdf: [results.md](results.md#building-documents)). `GET /v1/runtime` lists them all with their versions, and the Python version:

```bash
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$NBSANDBOX_URL/v1/runtime"
```

When you start a run, nbsandbox reads the notebook's imports and the space's `requirements.txt`, if there is one, and reports packages the image doesn't have in `dependency_warnings`. The run still starts, and probably fails with `ModuleNotFoundError` (`error_kind: missing_package`). An operator can set `runs.dependency_check: reject` to refuse such runs with `422` instead.

If the operator has turned on custom packages, `requirements.txt` does more: its packages are installed once into a package set, and the space's runs import them ([packages.md](packages.md)). The first run after it changes waits while they are built. Otherwise, ask the operator to add the package to the runner image ([operate/upgrade.md](../operate/upgrade.md#runner-image)).

## In the web UI

In a notebook (or a Python script), the **Run** bar takes the parameters as JSON and starts a run; **Read-only** runs it beside another run, on a copy it can't write back ([tour, step 6](../start/tour.md#6-a-run-followed-live)). A notebook card's **Run** starts it with its defaults. The run's page follows the log as it is written, then shows the status, the returned value, its usage charted over time, the executed and rendered notebook and the artifacts, each with **Preview** where the UI can show it ([steps 7](../start/tour.md#7-the-result), [18](../start/tour.md#18-what-a-run-uses) and [23](../start/tour.md#23-a-deck-previewed)). **Cancel** stops a queued or running run. **Runs** in the top bar lists the space's runs and function calls ([step 12](../start/tour.md#12-runs-and-calls)).

## With the API

Starting a run, collecting its outputs, publishing a notebook as a function, and following progress. The examples use the `nb` helper from [Basics](../reference/http-api.md#basics).

### Run a notebook and collect its outputs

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

- **A notebook or a Python script:** `notebook` is the path of a `.ipynb` file, or of a `.py` script (UTF-8), which runs as a notebook would; its parameters are global variables set before its first line, and a failure names its line ([use/runs.md](runs.md#python-scripts)).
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
| `GET …/runs/{run_id}/result` with `Accept: text/event-stream` (or `?stream=1`) | The result as a stream: a streamed output's items as they are made, then the result. See [6](runs.md#follow-progress-which-stream-to-use). |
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

### Follow progress: which stream to use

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

The items are exactly the list in the result's `output` (item *i* is `output[i-1]`), so a client can follow the stream, reconnect with `Last-Event-ID`, or read the JSON result afterwards, and deduplicate by run ID and index. A run that fails after sending items still has them: the result carries the `error` and `output` = the items so far, `"partial": true`. A notebook that returns one value sends just the `result` event. See [functions.md](functions.md#streamed-output).

**What a run reports while it works,** with `?include=` (data: `RunEvent` in the spec):
- **`progress`:** `nbsandbox.progress(fraction, message)`: `{"kind":"progress","fraction":0.4,"message":"3 of 8 regions"}`.
- **`cell`:** a code cell started or finished: `{"kind":"cell","cell_index":3,"state":"finished","outcome":"ok","duration_seconds":1.2}`, numbered as in the uploaded notebook (none for a Python script).

They come from the notebook, so treat them as information, not as facts about the run.

**Other events:**
- **`shutdown`:** nbsandboxd is restarting. Reconnect in a few seconds with `Last-Event-ID`.
- **`pruned`** (status streams): you resumed from before the oldest kept event (kept 24 h, `runs.event_retention`). Re-read the runs you were waiting for with `GET …/runs/{run_id}`.
- **`dropped`** (log stream): you fell too far behind. nbsandboxd no longer sends it (a slow reader just reads at its own pace), but a client should still handle it: reconnect with `Last-Event-ID`.

Without SSE, poll with `GET …/runs/{run_id}/result?wait=30s`: one request per 30 s, answered as soon as the run finishes.
