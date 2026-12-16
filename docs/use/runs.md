[Docs](../README.md) › [Use](README.md) › Runs

# Runs

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

```bash
RUN=$(scripts/nbsandbox.sh runs start "$ID" forecast.ipynb '{"region":"EU","months":6}' | sed 's/.*"id":"\([^"]*\)".*/\1/')
scripts/nbsandbox.sh runs follow "$ID" "$RUN"
```

**Parameters** are injected by [papermill](https://papermill.readthedocs.io/): tag a cell `parameters` in your notebook with the defaults. The values you send are added in a new cell after it. Names must be Python identifiers, not keywords, at most 100 characters; values can be any JSON (strings, numbers, booleans, `null`, nested objects and arrays), at most 32 levels deep and 1 MiB in total by default (`runs.max_parameters`). `nbsandbox.parameters()` returns the same values as sent (object keys sorted).

**Snapshot:** a run executes the notebook **as it was when you started it**. Editing the file afterwards doesn't change a queued or running run.

**Returning a value:** call `nbsandbox.output(value)` in the notebook. When the run succeeds, `GET .../runs/{id}/result` returns it. For publishing a notebook as a function other services call, see [api/functions.md](../api/functions.md).

**Returning items as they're ready:** instead of one value, a notebook can stream its output with `nbsandbox.emit(item)`, one call per item. Callers following the result get each item at once (see [api.md §6](../api/runs.md#6-follow-progress-which-stream-to-use)), and the result's `output` is the list of items. A notebook either returns one value or streams items, never both: a notebook that calls both is refused when the run is started (`400`), and a call the check can't see (made indirectly) raises in its cell. If it fails part-way, the items it sent are kept in the result, marked partial. Items convert like `nbsandbox.output`, at most 64 KiB each, 1,000 per run and 1 MiB in total (`runs.max_output`, also the limit for a value `nbsandbox.output` returns); `emit()` sends at most 10 a second, waiting briefly rather than going faster.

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

**Waiting for the end:** `GET .../runs/{id}/result?wait=30s` holds the request until the run finishes (at most 60 s; a longer wait is refused with `400`). `GET .../runs/{id}/events` streams its status changes (Server-Sent Events), and `GET .../spaces/{id}/events` streams those of every run in the space. See [api/functions-call.md](../api/functions-call.md#6-follow-status-server-sent-events).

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
- **What differs from a notebook:** interactive [sessions](sessions.md) open notebooks only. A script has no metadata, so a function's contract is given when publishing it ([api/functions.md](../api/functions.md#2-the-contract)). IPython syntax (`%magic`, `!command`) works, as in a cell, though a plain script shouldn't need it.

## What a run gets

Each run starts in a **fresh container** from the server's runner image:
- **No network.** Packages can't be installed at run time; a space's `requirements.txt` can add them before it, when the operator has turned that on ([packages.md](packages.md)). Databases, object storage and HTTP APIs are reached through the space's connections, by name, when the operator has turned them on ([connect/overview.md](../connect/overview.md)).
- **Only its own space's files**, at `/space`, its working directory: a copy taken when the run starts (read-only for function calls, or when the run asks for it). A run that can write the space has its changes written back when it ends; a file you edited meanwhile keeps your edit, and the run's version is kept beside it (`name.conflict-<run>.ext`). See [api/spaces-and-files.md](../api/spaces-and-files.md#3-edit-a-file-without-overwriting-someone-elses-changes). Its outputs go to `/run`, its own folder: other runs and published functions don't exist inside. The rest of the file system is read-only, except `/tmp`.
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

The runner image has a fixed set of packages: pandas, numpy, matplotlib and seaborn for data and charts, pyarrow, and libraries for building decks, Word documents, workbooks and PDFs (python-pptx, python-docx, openpyxl, xlsxwriter, reportlab, pypdf: [results.md](results.md#building-documents)). `GET /v1/runtime` lists them all with their versions, and the Python version:

```bash
curl -s -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" "$NBSANDBOX_URL/v1/runtime"
```

When you start a run, nbsandbox reads the notebook's imports and the space's `requirements.txt`, if there is one, and reports packages the image doesn't have in `dependency_warnings`. The run still starts, and probably fails with `ModuleNotFoundError` (`error_kind: missing_package`). An operator can set `runs.dependency_check: reject` to refuse such runs with `422` instead.

If the operator has turned on custom packages, `requirements.txt` does more: its packages are installed once into a package set, and the space's runs import them ([packages.md](packages.md)). The first run after it changes waits while they are built. Otherwise, ask the operator to add the package to the runner image ([operate/upgrade.md](../operate/upgrade.md#runner-image)).

---

Using nbsandbox: [Spaces and files](spaces-and-files.md) · **Runs** · [Results and live logs](results.md) · [The web UI](web-ui.md)
