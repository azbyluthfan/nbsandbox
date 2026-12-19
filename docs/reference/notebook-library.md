[Docs](../README.md) › [Reference](README.md) › The notebook library

# The notebook library (`nbsandbox`)

Every runner image has a small Python module, `nbsandbox`, that a notebook or a Python script imports to read its parameters, return its result, report progress, and read and write data through its space's connections. This page lists every public function, class and environment variable, for lookup. The guides linked from each section explain when and why to use them.

```python
import nbsandbox
```

The module's source is [runner-image/nbsandbox/__init__.py](../../runner-image/nbsandbox/__init__.py). Everything below works the same in a notebook and in a Python script ([runs.md](../use/runs.md#python-scripts)), in a run, a function call and a scheduled run. What differs in an interactive session is noted under each function.

- [Parameters](#parameters): `parameters`
- [Returning results](#returning-results): `output`, `emit`, `progress`
- [Reading data](#reading-data): `sql`, `stream`, `connections`
- [HTTP APIs](#http-apis): `http`, `connection`, `Connection`
- [Writing data](#writing-data): `write_file`, `append`, `upsert`, `create_table`
- [Errors](#errors): `QueryError`, `WriteError`, `APIError`
- [Environment variables](#environment-variables)

## Parameters

**`parameters() -> dict`**

Returns the run's parameters as parsed JSON: the values the caller sent, with object keys sorted. Returns `{}` when none were sent, and always `{}` in an interactive session. papermill also sets each top-level key as a variable in the cell after the one tagged `parameters` (in a script, before its first line); use `parameters()` for a default when a parameter may be absent, or for the JSON itself.

```python
months = nbsandbox.parameters().get("months", 3)
```

Limits on what a caller may send (names, depth, `runs.max_parameters`): [runs.md](../use/runs.md).

## Returning results

A notebook returns its result in one of two ways: one value with `output()`, or a stream of items with `emit()`. Its contract fixes which; without a contract, the calls in its cells do ([functions.md](../use/functions.md#the-contract)). Results, statuses and artifacts: [results.md](../use/results.md).

**`output(value) -> None`**

Records `value` as the run's result. Calling it again replaces the earlier value. The caller gets it only if the run succeeds (`GET …/runs/{id}/result`).

- **Accepts** any JSON value, and converts: numpy numbers and booleans to numbers and booleans; numpy arrays to (nested) lists; a pandas DataFrame to a list of records; a Series or Index to a list; `datetime`, `date`, `time`, `Timestamp` and `Timedelta` to ISO 8601 strings; `Decimal` to a number; tuples and sets to lists; NaN, Infinity, `NaT` and `NA` to `null`. Dict keys must be strings or numbers (not booleans); numbers become strings.
- **Limits:** at most `runs.max_output` bytes of JSON (1 MiB by default; `NBSANDBOX_MAX_OUTPUT`), nested at most 64 levels.
- **Raises** in the calling cell, so the run fails with a traceback: `TypeError` for a value it can't convert (bytes, other objects, other dict keys); `ValueError` past the size or depth limit; `RuntimeError` in a notebook whose output is a stream.
- **In a session** it also prints the value under the cell, and writes it to a scratch folder in `/tmp`.

```python
nbsandbox.output({"forecast": df, "model": {"mape": 0.07}})
```

**`emit(item, total=None) -> None`**

Sends one item of a streamed output. Callers following the run get it at once, and the run's result is the list of items. `total`, if given, says how many items to expect.

- **Items** convert like `output()` values.
- **Limits:** one item at most 64 KiB (as a line of JSON), at most 1,000 items per run and 1 MiB in total (`runs.max_output`). `emit()` waits briefly rather than send more than 10 items a second. An item that breaks a limit fails the run.
- **Raises** `RuntimeError` in a notebook that returns one value; `ValueError` when `total` isn't a positive whole number or the item is too large; `TypeError` for an item it can't convert.
- **If the run fails part-way,** the items already sent are kept in the result, marked partial ([runs.md](../use/runs.md)).
- **In a session** it works whatever the notebook's mode, and prints each item under the cell.

```python
nbsandbox.emit({"region": region, "total": total}, total=len(regions))
```

**`progress(fraction, message="") -> None`**

Tells callers watching the run (`?include=progress`) how far along it is. It never changes the result.

- **`fraction`** is a number from 0 to 1; **`message`** a string, cut to 1,000 characters.
- **Limits:** nbsandboxd keeps at most 10 progress updates a second; past that it drops them, with one note in the log.
- **Raises** `ValueError` for a fraction outside 0 to 1 (or a boolean), `TypeError` for a message that isn't a string.
- **In a session** it prints the percentage and message under the cell.

```python
nbsandbox.progress(0.4, "3 of 8 regions")
```

**Artifacts** are files, not a function: write them into the folder named by `NBSANDBOX_OUTPUT_DIR` ([results.md](../use/results.md)).

## Reading data

These read the space's connections by the names the space binds, never a host or a password. They work only when the operator has turned connections on and the space binds names ([connect/overview.md](../connect/overview.md)). The guide is [Use a connection](../connect/use.md#query-in-a-notebook).

**`sql(query) -> pandas.DataFrame`**

Runs one `SELECT` (DuckDB's dialect) on the space's names and returns the whole result as a DataFrame. Databases are tables (`crm.orders`, `crm.public.orders`); object storage has the table functions `lake.parquet('…')` and `lake.csv('…')`. One query can join several names.

- **Raises** `TypeError` when `query` isn't a non-empty string; `QueryError` when the fetcher refuses the query (anything but one `SELECT`, a path in `FROM`, a computed table function argument, and the rest listed in [connect/use.md](../connect/use.md#query-in-a-notebook)), when its source fails, when the run has no names to query, or when the fetcher can't be reached.

```python
df = nbsandbox.sql("SELECT region, sum(amount) FROM crm.orders GROUP BY 1")
```

**`stream(query) -> Iterator[pyarrow.RecordBatch]`**

Runs one `SELECT` like `sql()`, and yields the result as Arrow record batches, a few MB each, as they arrive. Use it for results larger than the run's memory: process each batch and let it go.

- **Raises** as `sql()` does, while iterating.

```python
for batch in nbsandbox.stream("SELECT * FROM lake.parquet('events/*.parquet')"): ...
```

**`connections() -> list[dict]`**

The names this run can use, and their type: `[{"name": "crm", "type": "postgresql"}, …]`. A name it may also write has `"write": true`.

- **Raises** `QueryError` when the run has no fetcher (no names bound, or connections off) or the fetcher fails; `APIError` when a fetcher for HTTP APIs only can't be reached.

```python
nbsandbox.connections()
```

## HTTP APIs

The notebook's own code calls an HTTP API through its fetcher, which adds the credential; the credential never enters the run. The guide is [Call an HTTP API](../connect/http-apis.md).

**`http(name) -> requests.Session`**

A `requests.Session` for the HTTP connection called `name`. Paths are relative to the connection's URL (`"orders"` or `"/orders"`); everything else is requests' own (`params`, `json`, `stream=True` for server-sent events). The session never uses a proxy from the environment.

- **Raises** what `connection()` raises; `ValueError` when given a full URL instead of a path; `APIError` when the fetcher itself refuses or can't forward a request (a path outside the connection's URL, an API it can't reach). The API's own answers, errors included, come back as they are.

```python
orders = nbsandbox.http("events").get("orders", params={"since": "2026-11-01"}).json()
```

**`connection(name) -> Connection`**

The HTTP connection called `name`, for clients and SDKs other than `requests`.

- **Raises** `TypeError` when `name` isn't a non-empty string; `APIError` when the run has no connection of that name, when it isn't an HTTP connection (read those with `sql()`), or when the run has no fetcher address for HTTP APIs.

```python
c = nbsandbox.connection("events"); client = SomeSDK(base_url=c.url, api_key=c.token)
```

**`class Connection`**

What `connection()` returns. Attributes: `name`; `type` (`"http"`); `url`, the fetcher's address for the name (call paths under it); `token`, the run's fetcher token, which stands in for the credential (send it as an SDK's API key); `headers`, `{"X-Nbsandbox-Token": token}`, to send with each request.

## Writing data

These write through a connection its owner made writable, to the targets the connection lists, when the caller has `write` in the space. SQL stays read-only: these calls are the only way to write. The guide is [Write to a source](../connect/writes.md).

All four take `data` as a pandas DataFrame (its index isn't written), a pyarrow Table or a pyarrow RecordBatch, and `name` as the connection's name in the space. They return what was written as a dict. A refused or failed write raises `WriteError`, saying why ([the reasons](../connect/writes.md#3-write-from-a-notebook)). Wrong argument types raise `TypeError`. Every write counts toward the run's cap, `connections.writes.max_bytes` (1 GiB by default; [limits](../connect/writes.md#8-limits)).

Without a key, writes aren't idempotent: a retried run writes its rows again. A key makes a retry safe ([keys](../connect/writes.md#5-keys-write-once-or-upsert)).

**`write_file(data, name, path, key=None) -> dict`**

Writes `data` as one object to the object storage connection `name`, at `path` (relative to the bucket or container, under the connection's `write_prefix`). The format comes from the name: `.parquet`, or `.csv` with a header row. An existing object is replaced. With `key`, the key goes into the object's name (`exports/daily.csv` with `key="2026-12-16"` writes `exports/daily-2026-12-16.csv`). Returns `{"rows", "bytes", "target"}`.

```python
nbsandbox.write_file(df, "lake", "exports/daily.parquet", key="2026-12-16")
```

**`append(data, name, table, key=None) -> dict`**

Appends the rows to `table` (`schema.table`, one the connection lists in `write_tables` or a table in one of its `create_schemas`), in one transaction: all or none. Columns match by name; the table's defaults fill the others. With `key` (a column, or a list of them: the table's primary key or a unique constraint), rows whose key is already there are skipped. Returns `{"rows", "inserted", "updated", "skipped", "bytes", "target"}`; the counts are `None` where the database doesn't tell them apart.

```python
nbsandbox.append(scores, "crm", "public.scores", key=["customer_id", "day"])
```

**`upsert(data, name, table, key) -> dict`**

Inserts the rows whose key is new and updates the others, setting every column of the data not in the key, in one transaction. `key` is required. The table must be in the connection's `upsert_tables`. Returns what `append()` returns.

```python
nbsandbox.upsert(scores, "crm", "public.scores", key=["customer_id", "day"])
```

**`create_table(data, name, table, key=None) -> dict`**

Creates `table` in a schema the connection lists in `create_schemas`, with the data's column names and types from theirs. With `key`, those columns are `NOT NULL` and the table's primary key. It writes no rows: append them after. A table already there with the same columns, types of the same kind and key is left as it is (`"created": False`); one that differs is refused. A key column with nulls in the data raises `WriteError` before anything is sent. Returns `{"created", "target", "columns": [{"name", "type"}], "key"}`. The type mapping per database: [create a table](../connect/writes.md#6-create-a-table).

```python
nbsandbox.create_table(df, "crm", "reports.daily", key=["id"])
```

## Errors

| Class | Raised by | Means |
|---|---|---|
| `QueryError` (an `Exception`) | `sql`, `stream`, `connections` | the fetcher refused the query, its source failed, the run has no names to query, or the fetcher can't be reached. The message says why |
| `WriteError` (a `QueryError`) | `write_file`, `append`, `upsert`, `create_table` | the write was refused (a read-only connection, a target not listed, the caller can't write in the space, a read-only session, writes off, the run's cap reached) or failed at the source |
| `APIError` (an `Exception`) | `http`, `connection`, `connections` | the fetcher itself refused or couldn't forward a request: a name the run doesn't have, a path outside the connection's URL, an API it can't reach |

When the fetcher stops (out of memory, say) or its connection breaks, `QueryError` says so: the run's later queries can't work, and a session needs a new session ([connect/overview.md](../connect/overview.md#when-something-fails)).

## Environment variables

A run's container gets only these variables, nothing from nbsandboxd's own environment. The module reads them; a notebook needs only `NBSANDBOX_OUTPUT_DIR`.

| Variable | Value | Set |
|---|---|---|
| `NBSANDBOX_OUTPUT_DIR` | the folder for artifacts: `/run/artifacts` | every run; in a session, a scratch folder in `/tmp` whose files aren't kept |
| `NBSANDBOX_RUN_ID` | the run's ID | every run |
| `NBSANDBOX_RUN_DIR` | the run's own folder, `/run`, where `output.json` and the event file go | every run; in a session, a scratch folder in `/tmp` |
| `NBSANDBOX_MAX_OUTPUT` | the largest value `output()` accepts, in bytes (`runs.max_output`) | every run; unset in a session (1 MiB) |
| `NBSANDBOX_OUTPUT_MODE` | `single` or `stream`: which of `output()` and `emit()` the run uses | every run; unset in a session |
| `NBSANDBOX_LOG_CAP` | bytes of log nbsandboxd keeps (`limits.log_cap`); the kernel stops sending output past twice this | every run |
| `NBSANDBOX_NPROC` | the process limit (`limits.pids`), set inside the sandbox | runs and sessions on Kubernetes with a sandbox RuntimeClass |
| `NBSANDBOX_FETCHER_HTTP` | the fetcher's base address for HTTP APIs (`http://…:8816/`) | a run or session that binds connections |
| `NBSANDBOX_FETCHER_TOKEN` | the run's token for its own fetcher; it opens no source and no other fetcher ([architecture](../architecture/overview.md#a-reading-run-runner-fetcher-gateway)) | a run or session that binds connections |
| `NBSANDBOX_FETCHER` | the fetcher's Arrow Flight address (`grpc://…:8815`), for SQL | a run or session that binds a database or object storage; not one that reads only HTTP APIs |
| `NBSANDBOX_SESSION` | `1` | interactive sessions |
| `NBSANDBOX_SESSION_ID` | the session's ID | interactive sessions |
| `NBSANDBOX_SESSION_MAX_MESSAGE` | the largest output shown under a cell, in bytes (`sessions.max_message`) | interactive sessions |

`HOME` is `/tmp` and `PYTHONUNBUFFERED` is `1`. The working directory is `/space`, the space's files ([what a run gets](../use/runs.md#what-a-run-gets)).
