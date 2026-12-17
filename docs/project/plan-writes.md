[Docs](../README.md) › [Project](README.md) › Design: writes to external sources

# Plan: writes to external sources

**Status:** released in v0.7.0 (2026-12-17) ([connect/writes.md](../connect/writes.md)). Where the build differs from the plan below:

- **HTTP connections take no access,** so the operator's connections (`connections.defined`) and per-run credentials, which are HTTP only today, are not made writable either: a notebook's requests through its fetcher may already use any method, and the API's credential decides.
- **The caller's role is checked when the run's fetcher starts,** not when the run is submitted; a refused write says why.
- **A run's `writes` lists the writes that were made;** refused and failed ones are in the audit log only. A session's writes are in the audit log only (sessions have no view to list them on).
- **The fetcher receives a write whole before writing it** (to a file in its spill folder or `/tmp`, counted against the cap), so a write broken off or over the cap leaves nothing. A write that fails at the source can still leave an empty or partial blob on Azure Blob Storage (S3 leaves none; databases roll back).
- **Nothing is added to `allowed_directories`:** the bucket or container root is there already for reads, and DuckDB's own file access stays off; the fetcher reads the received data from Python.
- **A key goes into the object's name as `stem-key.ext`** (`exports/daily.csv`, key `2026-12-16`: `exports/daily-2026-12-16.csv`).
- **Write records are signed:** the fetcher prints each write (and each refusal, at most 100 per run) with an HMAC of a key of the run's own, and nbsandboxd records only those whose signature matches.

## Why

A notebook reads databases and object storage in place through its fetcher, but its results can only leave as artifacts in nbsandbox's own storage: a caller downloads them and uploads them where they belong. Writing back through the same connections closes that loop (a scheduled report written to a bucket, a model's scores appended to a table) without giving notebooks a credential or a network. HTTP APIs need nothing new: a notebook's requests through its fetcher may already use any method.

## W1. What can be written

- **Files to object storage** (`s3`, `azureblob`): a DataFrame or Arrow table written as **Parquet or CSV**, as one object, under the connection's container or bucket. One write is one object put: all of it or none.
- **Rows appended to an existing database table** (`postgresql`, `mysql`, `sqlserver`): one write is one transaction, committed only if every row went in.
- **Not in this plan:** creating or altering tables, updates, deletes, upserts, Iceberg (it isn't readable yet), writing raw bytes (only tabular data, so the fetcher controls the format).

## W2. A writable connection

- Connections stay **read-only by default**. Its owner makes one writable with `access: read_write` and names what may be written:
  - databases: `write_tables`, a list of `schema.table` (exact names, no patterns);
  - object storage: `write_prefix`, one path prefix inside the container or bucket (for example `exports/`); a write's path must sit under it, with no `..`.
- A space binds a writable connection like any other; nothing in a space can make a read-only connection writable or widen its targets.
- **The source's own permissions stay the real boundary:** the docs say to give the connection's database user `INSERT` on those tables only, and the storage credential write access to that prefix only. nbsandbox's lists help users, and catch mistakes; they don't replace the source's grants.
- An operator's connection (`connections.defined`) can be writable in its settings, the same way.
- Per-run credentials (`credential: per_run`) can be writable: the user's own token decides what it may write.

## W3. Who can write

- **Runs, schedules, function calls and read-write sessions,** each with the connections of whoever it acts as, exactly as reads are resolved (in a shared space, each member's own bindings).
- **The caller needs `write` in the space**, as for any run that may change things: a run, a function call or a session of someone with only `read` gets read-only attachments even through a writable connection, and its writes are refused with that reason. Read-only sessions never write.
- Writes can be turned off for a whole nbsandbox: `connections.writes.enabled` (default `true`; nothing is writable until a connection opts in).

## W4. How a notebook writes

The data goes from the notebook to its fetcher over the run's private network (Arrow Flight `DoPut`, with the run's fetcher token); the fetcher writes it. The notebook never holds the credential, and the fetcher's network stays the gateway, which allows the connection's endpoints only.

```python
import nbsandbox

nbsandbox.write_file(df, "lake", "exports/daily-2026-12-16.parquet")   # or .csv
nbsandbox.append(df, "crm", "public.scores")
```

- Both take a pandas DataFrame or an Arrow table, and return what was written: `{"rows": …, "bytes": …, "target": …}`.
- The format comes from the file name (`.parquet`, `.csv`). An existing object is replaced, as an object put does.
- `append` needs the DataFrame's columns to match the table's (by name; extra columns refused, missing ones left to the table's defaults); the database checks types.
- Refusals name the reason: the connection is read-only, the target isn't listed, the path is outside the prefix, the caller can't write in this space, writes are off, the per-run cap is reached.

## W5. Retries and duplicates

- A run that is retried (by its caller, or a schedule's catch-up) can write the same rows again: these writes are **not idempotent**, and the docs say so plainly.
- `key="…"` on a write makes a retry safe where it can be: `write_file` puts the key into the object's name, so a retry overwrites the same object. For `append`, a key needs a unique column in the table to skip rows already written: that is upsert work, for a later phase, and `append` refuses a `key` until then.

## W6. Audit and limits

- **Every write is recorded:** on the run (its writes, with connection, target, rows, bytes, time), and in the audit log (`connection.write`, with the run and the caller).
- **A cap per run:** `connections.writes.max_bytes` (default 1 GiB, counted as Arrow bytes received by the fetcher); past it, writes are refused for the rest of the run.
- Writes count toward nothing else: a run's limits (time, memory) apply as for reads.

## W7. The fetcher

- **Attachments:** a database connection with writes allowed for this run is attached without `READ_ONLY`; every other stays read-only. Object storage needs no attachment change.
- **The query gate is unchanged:** `nbsandbox.sql()` still accepts one `SELECT` only, so a writable attachment can't be written through SQL; the only way in is `DoPut`, which builds the `INSERT` or the `COPY … TO` itself, with names checked against the connection's list and quoted.
- **The lockdown stays:** no extensions loaded at run time, configuration locked, external access limited to the connection's own paths (for files: the write prefix added to `allowed_directories`).
- **Gateway:** unchanged (the same endpoints serve reads and writes).

## W8. Interfaces and docs

- **Connections API and web UI:** `access`, `write_tables`, `write_prefix` on a connection (shown in the connection's form; the space's Connections section marks writable names).
- **A run's view:** `writes`, the list of its writes. MCP: `run_notebook`'s result includes them.
- **Docs:** connect/writes.md (making a connection writable, the source grants to give, the notebook calls, retries), connect/overview.md's table of what a run can reach, the threat model (a new asset boundary: write credentials; the gate's DoPut path), operate settings, CHANGELOG.

## W9. Tests

- **Fetcher unit tests:** each refusal (read-only, unlisted table, path outside the prefix and with `..`, over the cap); `append` committing all or nothing (a bad row rolls back); `write_file` writing Parquet and CSV; SQL through `sql()` still refused on a writable attachment (`INSERT`, `COPY`, `postgres_execute`).
- **Go unit tests:** settings validation, resolving writability per caller role, the run's writes recorded, audit entries.
- **Integration** (`make test-connections` sources): a run appending to a PostgreSQL table and writing Parquet to the S3 source and reading both back; a `read` member's function call refused; a schedule writing a keyed file twice (one object); a read-only session refused; a write past the cap refused.
- **Isolation report:** rows for "a notebook writes through SQL on a writable connection" and "a write outside the connection's targets", expected refused.

## Not in this plan

Creating tables, updates, deletes and upserts; Iceberg; writes through injected credentials; cross-write transactions (several appends committed together).
