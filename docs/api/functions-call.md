[Docs](../README.md) › [Call it from code](README.md) › Calling a function

# Calling a published function

Once a notebook is [published](functions.md#3-publish), another service calls it with JSON and gets JSON back, or follows it as it runs.

## 4. Call

```bash
# Wait up to 30 s for the result (max 60 s):
curl -u svc:… -H 'Content-Type: application/json' -d '{"parameters": {"region": "bandung", "cfg": {"months": 4}}}' \
  "https://nbsandbox.example.com/v1/spaces/$SPACE/functions/forecast/invoke?wait=30s"
```

- `.../functions/forecast/invoke` calls the **latest** version; `.../functions/forecast/versions/2/invoke` pins one.
- **Without `wait`:** `201` with the run. Then follow it (step 6) or fetch `GET .../runs/{id}/result`.
- **With `wait`:** `200` with the result if it finished in time, otherwise `202` with the run as it is. Call `GET .../runs/{id}/result?wait=30s` to keep waiting.
- **Retries:** send an `Idempotency-Key` header to retry safely. The same key and body within 24 hours return the original call.
- **Concurrency:** calls of one space run side by side, within the server's overall limit (`runs.concurrency`).
- **Connections:** a function that reads databases, object storage or HTTP APIs ([connect/use.md](../connect/use.md#6-in-a-published-function)) reads the names its version declared (`connections` on the version), in the environment the call names (`"environment"`, the space's default otherwise), with **the caller's own bindings**. If the caller hasn't bound them all there, to connections of the same types, the call is refused (`400`) before anything runs.
- **Who can call:** anyone with a role in the space, apps included ([use/sharing.md](../use/sharing.md)): grant a calling service's caller ID `read`.

### The result

Every finished call has the same shape: the `output` if it succeeded, an `error` with the reasons otherwise. Never both, except a streamed call that failed after sending items (`partial: true`).

```json
{"run_id": "…", "status": "succeeded", "function": "forecast", "version": 2,
 "output": {"region": "bandung", "forecast": [1.5, 3.0, 4.5, 6.0]}}
```
```json
{"run_id": "…", "status": "failed", "function": "forecast", "version": 2,
 "error": {"kind": "execution_error", "fault": "notebook", "retryable": false,
           "message": "ValueError in cell 1: months must be positive",
           "cell_index": 1, "exception_type": "ValueError", "exception_message": "months must be positive"}}
```

| `status` | What it means | `retryable` |
|---|---|---|
| `succeeded` | `output` holds the value | — |
| `failed` | the notebook raised (`execution_error`), hit a limit (`resource_pids`, `resource_tmp`, `resource_disk`), returned a bad value (`output_invalid`, `output_too_large`), or imports a missing package (`missing_package`) | no |
| `oom` | out of memory; `error` has the peak and the limit | no |
| `kernel_died` | the kernel crashed | no |
| `timeout` | over the time limit | no |
| `cancelled` | cancelled; `error.cancelled_by` and `cancel_reason` say who and why | no |
| `interrupted` | nbsandboxd or Docker stopped mid-call | **yes** |
| `platform_error` | couldn't start or finish for platform reasons | **yes** |

`cell_index` is 0-based and counts the notebook's own cells; a function published from a Python script has none, and its message names the script's line. Retry only when `retryable` is true; the others will fail the same way with the same input.

**Cancel:** `POST .../runs/{id}/cancel`, optionally with `{"reason": "superseded"}`. The reason is returned in the result.

## 5. Streamed output

A function whose contract mode is `stream` returns items as they are made. Ask for the result as a stream: `Accept: text/event-stream` (or `?stream=1`) on `POST …/invoke` or `GET …/runs/{id}/result`.

```
id: 1
event: item
data: {"run_id":"…","kind":"item","index":1,"total":3,"item":{"region":"jakarta","total":1200}}

id: 2
event: item
data: {"run_id":"…","kind":"item","index":2,"total":3,"item":{"region":"bandung","total":800}}

event: result
data: {"run_id":"…","status":"succeeded","items":3,"output":[{"region":"jakarta",…},{"region":"bandung",…},{…}]}
```

- **One result, two forms:** the result's `output` is exactly the list of items the stream sent; item `index` *i* is `output[i-1]`. Read the stream while the call works, or the JSON result afterwards: same data.
- **Identity:** an item is identified by the run ID and its index. Resume a dropped stream with `Last-Event-ID` (the last index you have); a finished call's stream replays its items and ends.
- **If the call fails after sending items,** the result says why (`error`, with `retryable`) and `output` holds the items so far, with `"partial": true`. Whatever you received can always be fetched again; call again if you need the rest (a new run, with a new ID).
- **Limits:** an item is at most 64 KiB, at most 1,000 items, all of them together within `runs.max_output` (1 MiB by default). `nbsandbox.emit` paces itself to 10 a second. An item over a limit fails the call (`output_too_large`); items are never silently dropped. Large results belong in artifacts.
- **Progress:** add `?include=progress` to get `progress` events on the same stream.
- **gRPC:** `RunService.FollowRunResult` and `FunctionService.InvokeFunctionStream`.

## 6. Follow status (Server-Sent Events)

**One call:** `GET .../runs/{id}/events`. It sends one `status` event per change, then ends after the final one, which carries the result:

```
id: 41
event: status
data: {"run_id":"…","status":"queued","function":"forecast","version":2,"queue_position":1}

id: 42
event: status
data: {"run_id":"…","status":"running","function":"forecast","version":2}

id: 45
event: status
data: {"run_id":"…","status":"succeeded","function":"forecast","version":2,"result":{…}}
```

**Every call in a space:** `GET /v1/spaces/{id}/events?function=forecast` streams status changes for all calls (or one function's) on a single connection, until you disconnect. A service making many calls keeps one stream open instead of polling.

**Reconnecting:**
- Send `Last-Event-ID` with the last `id` you got (browsers' `EventSource` does this by itself). The stream continues with nothing lost.
- Events are kept 24 hours (`runs.event_retention`). If you resume from before that, you get a `pruned` event: re-read the calls you were waiting for.
- A `shutdown` event means the server is restarting: reconnect.
- Heartbeat comments every 15 s keep proxies from closing idle streams.

## 7. Examples

**Python:**

```python
import requests

S = requests.Session()
S.auth = ("svc", "…")
BASE = "https://nbsandbox.example.com/v1/spaces/" + SPACE

r = S.post(f"{BASE}/functions/forecast/invoke", params={"wait": "50s"},
           json={"parameters": {"region": "bandung", "cfg": {"months": 4}}},
           headers={"Idempotency-Key": request_id}, timeout=60)
if r.status_code == 400:
    raise ValueError(r.json()["error"])          # problems: where the input broke the contract
r.raise_for_status()
res = r.json()
while r.status_code == 202:                      # not finished yet: keep waiting
    r = S.get(f"{BASE}/runs/{res['id']}/result", params={"wait": "50s"}, timeout=60)
    res = r.json()
if res["status"] == "succeeded":
    print(res["output"])
elif res["error"]["retryable"]:
    ...                                           # try again later
else:
    raise RuntimeError(res["error"]["message"])
```

**Go:**

```go
body := strings.NewReader(`{"parameters": {"region": "bandung"}}`)
req, _ := http.NewRequest("POST", base+"/functions/forecast/invoke?wait=50s", body)
req.SetBasicAuth("svc", password)
req.Header.Set("Content-Type", "application/json")
resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
// 200: decode {"status", "output" | "error"}; 202: poll GET .../runs/{id}/result?wait=50s
```

**Shell** (`scripts/nbsandbox.sh`):

```bash
scripts/nbsandbox.sh functions publish "$SPACE" forecast forecast.ipynb models/model.pkl
scripts/nbsandbox.sh functions invoke "$SPACE" forecast '{"region": "bandung"}' 30
```

Complete, runnable clients are in [examples/](../../examples/). The full API is in [overview.md](overview.md) and [api/openapi.yaml](../../api/openapi.yaml).

---

Functions: [Publishing a function](functions.md) · **Calling a function**
