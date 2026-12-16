[Docs](../README.md) › [Call it from code](README.md) › Publishing a function

# Calling a notebook from your service

Build a model in a notebook, publish it, and let another app call it with JSON and get JSON back. Each call runs in its own fresh, isolated container, with the same limits, logs and statuses as any run. This guide covers the notebook side, publishing, calling, following status, and handling errors.

**Expect seconds, not milliseconds.** Every call starts a fresh container and Python kernel: today about 3–5 s before the first cell runs. That suits batch-style calls. Faster starts are on the [roadmap](../../ROADMAP.md).

## 1. The notebook

```python
# cell tagged "parameters": defaults, replaced by the caller's values
region = "jakarta"
cfg = {"months": 6, "include": ["sales"]}

# ... load the model and compute ...
import pickle
import nbsandbox, pandas as pd
with open("models/model.pkl", "rb") as f:     # files are read relative to the space
    model = pickle.load(f)
forecast = model.predict(cfg["months"])
df = pd.DataFrame({"month": range(1, cfg["months"] + 1), "forecast": forecast})

nbsandbox.output({"region": region, "forecast": forecast, "table": df})
```

- **Language:** Python 3 only. Publishing a notebook written for another kernel (R, Julia, …) is refused with `400`.
- **Input:** the caller's `parameters` (a JSON object). Each top-level key becomes a Python variable (so keys must be valid Python names), placed after the cell tagged `parameters`. Values can be any JSON: nested objects and arrays, `null` (→ `None`), at most 32 levels deep and 1 MiB in total by default. `nbsandbox.parameters()` returns the exact JSON when you need it, for example big integers or keys you didn't declare.
- **Output:** `nbsandbox.output(value)` takes any JSON-serialisable value and converts the usual types:

  | You pass | The caller gets |
  |---|---|
  | numpy numbers, booleans, arrays | numbers, booleans, (nested) lists |
  | pandas DataFrame | a list of records: `[{"column": value, ...}, ...]` |
  | pandas Series, Index | a list |
  | datetime, date, time, Timestamp | ISO 8601 strings |
  | Decimal | a number |
  | tuple, set | a list |
  | NaN, Infinity | `null` |

  Anything else raises `TypeError` in that cell, so the call fails with a clear traceback. Calling `nbsandbox.output` again replaces the earlier value. The limit is 1 MiB by default (`runs.max_output`); write larger results to a file in `NBSANDBOX_OUTPUT_DIR` (an artifact) instead.
- **Or a stream of items:** instead of one value, a notebook can send its output as items, as each is ready, with `nbsandbox.emit(item)` (same conversions; optionally `total=` how many to expect). The caller gets each item at once, for example to draw a chart as data arrives, and the result's `output` is the list of items. A notebook does one or the other, never both; see the contract below and [5. Streamed output](functions-call.md#5-streamed-output).
- **Progress:** `nbsandbox.progress(fraction, message)` tells callers watching how far along it is. It never changes the result.
- **A Python script instead:** publish a `.py` file the same way (`"notebook": "score.py"`). The caller's parameters are its global variables, set before its first line, or read them with `nbsandbox.parameters()`; it returns its result with `nbsandbox.output` or `nbsandbox.emit`, as above. A script has no metadata, so its contract is given in the publish request (next section). See [use/runs.md](../use/runs.md#python-scripts).
- **Files:** a call sees the published bundle (step 3) read-only, as its working directory. It can write only to `NBSANDBOX_OUTPUT_DIR` (artifacts), `/tmp`, and through `nbsandbox.output`.

## 2. The contract

Every function has a contract: what it accepts, and how it returns its result. Declare it as JSON Schemas (2020-12) in the notebook's metadata (`metadata.nbsandbox.contract`), or in the publish request (`"contract": {...}`, which replaces the notebook's without changing the file):

```json
"metadata": {"nbsandbox": {"contract": {
  "input":  {"type": "object", "required": ["region"], "properties": {
               "region": {"type": "string"},
               "cfg": {"type": "object", "properties": {"months": {"type": "integer", "minimum": 1}}}}},
  "output": {"type": "object", "required": ["forecast"]}
}}}
```

`output` is how the result comes back: a JSON Schema means **one value** (`nbsandbox.output`). For a **stream of items** (`nbsandbox.emit`), declare the mode and each item's schema:

```json
"output": {"mode": "stream", "item": {"type": "object", "required": ["region", "total"]}}
```

- **A Python script** has no metadata: give its contract in the publish request, `{"notebook": "score.py", "contract": {"input": {...}, "output": {...}}}`. Without one it has no schemas (and `functions.require_schemas: true` refuses it, saying so).
- **Without a contract:** any JSON object in, and the mode comes from the notebook's calls: one value if it calls `nbsandbox.output` (or nothing), a stream if it calls `nbsandbox.emit`.
- **Checked when publishing:** nbsandbox scans the notebook's cells for the two calls. A notebook that calls both, or contradicts its declared mode, is refused with `400`, naming the cells (for a script, the script). `functions.require_schemas: true` also refuses a function without input and output schemas.
- **Checked while running** (what a scan can't see, such as calls through another variable): calling the other mode's function fails the call as `output_invalid`.
- **Bad parameters** are rejected before anything runs: `400 invalid_parameters`, with a `problems` list of JSON pointers and messages.
- **An output that doesn't match** (or no output when one is declared), or an item that doesn't match `item`, ends the call as `failed` with `error.kind: output_invalid`.
- **Callers can read the contract:** `GET .../functions/{name}/contract` gives `input`, `mode` (`single` or `stream`), `output` or `item`, and `mode_inferred` (true when the mode came from the notebook's calls), for example to generate types.
- **References:** schemas can only refer to themselves (`"$ref": "#/$defs/..."`), never to files or URLs.

## 3. Publish

```bash
curl -u alice:… -H 'Content-Type: application/json' \
  -d '{"notebook": "forecast.ipynb", "files": ["models/model.pkl", "data/lookup.csv"]}' \
  https://nbsandbox.example.com/v1/spaces/$SPACE/functions/forecast/versions
```

- **What a version is:** publishing copies the notebook, its contract and the listed files and folders (at their paths in the space) into an **immutable version**: 1, then 2, and so on.
- **What callers see:** saving the notebook, retraining the model or editing data in the space changes nothing for callers until you publish again.
- **Packages:** with custom packages on, a version also keeps the exact packages of the space's `requirements.txt` when published (versions and hashes), whatever `requirements.txt` says later ([use/packages.md](../use/packages.md)). Publishing waits for them to be built.
- **Quota:** versions count toward the space's quota. `DELETE .../functions/{name}` removes a function and all its versions; its past calls and their results stay.
- **Names:** function names are lowercase letters, digits, `-` and `_`.

**Credentials:** a calling service sends a bearer token from your identity provider. Calling on behalf of a signed-in user, it exchanges the user's token for one issued to nbsandbox (On-Behalf-Of or token exchange) and needs the scopes `nbsandbox.functions.invoke nbsandbox.read`; the user needs a role in the function's space (`read` is enough). See [auth/overview.md](../auth/overview.md). In development, basic auth with a `users.yaml` user works the same way.

---

Functions: **Publishing a function** · [Calling a function](functions-call.md)
