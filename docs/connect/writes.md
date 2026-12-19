[Docs](../README.md) › [Connect data](README.md) › Write to a source

# Write to a source

A notebook can write its results back where they belong: rows appended to a database table (or, on a key, written once or upserted), or a Parquet or CSV file written to a bucket or container. It writes through the same connections it reads, and the same rules hold. The notebook never holds the credential and never reaches the source itself. Its fetcher does the writing, to the targets the connection's owner listed and nowhere else.

Nothing is writable until a connection's owner makes it so. A connection is read-only by default.

## 1. Make a connection writable

A connection's owner gives it `access: read_write` and names what runs may write:

| Type | Targets | Example |
|---|---|---|
| PostgreSQL, MySQL, SQL Server | `write_tables`: a list of `schema.table`, exact names, no patterns (at most 100) | `["public.scores", "reports.daily"]` |
| | `upsert_tables` (optional): some of `write_tables`, which runs may also upsert into (update rows on a key) | `["public.scores"]` |
| S3-compatible, Azure Blob Storage | `write_prefix`: one folder in the bucket or container; writes must sit under it | `"exports/"` |

```bash
curl -u alice -X POST https://nbsandbox.example.com/v1/connections -H 'Content-Type: application/json' -d '{
  "name": "crm-scores", "type": "postgresql",
  "settings": {"host": "pg.internal", "database": "crm", "user": "nbsandbox_writer"},
  "secret": {"value": "..."},
  "access": "read_write", "write_tables": ["public.scores"]}'

# Later: change the targets, let runs upsert into one, or make it read-only again (which drops them).
curl -u alice -X PATCH https://nbsandbox.example.com/v1/connections/$ID -d '{"write_tables": ["public.scores", "public.flags"]}'
curl -u alice -X PATCH https://nbsandbox.example.com/v1/connections/$ID -d '{"upsert_tables": ["public.scores"]}'
curl -u alice -X PATCH https://nbsandbox.example.com/v1/connections/$ID -d '{"access": "read"}'
```

Appending only adds rows; an upsert changes rows already there, so it is a separate list. A table in `upsert_tables` must be in `write_tables` too (an upsert inserts rows as well), and a change to `write_tables` that drops a table still in `upsert_tables` is refused: change both. A keyed append needs only `write_tables`.

The web UI has the same fields in the connection's form (**Access**, then the tables, the tables runs may also upsert into, or the folder). In a space's **Connections** section, a writable connection shows as "(writable)" when you choose what a name means.

A space binds a writable connection like any other. Nothing in a space can make a read-only connection writable or widen its targets: only the connection's owner can.

HTTP connections take no access: a notebook's requests through its fetcher may already use any method, and what the API's credential allows is what limits them ([Call an HTTP API](http-apis.md)).

## 2. Give the source its own limits

nbsandbox's lists catch mistakes, and they stop a notebook from writing anywhere else through nbsandbox. The source's own permissions stay the real boundary. Give a writable connection a credential that may write its targets and nothing more.

PostgreSQL:

```sql
CREATE ROLE nbsandbox_writer LOGIN PASSWORD '...';
GRANT USAGE ON SCHEMA public TO nbsandbox_writer;
GRANT SELECT ON public.orders TO nbsandbox_writer;           -- what runs read
GRANT SELECT, INSERT ON public.scores TO nbsandbox_writer;   -- what they append to
```

MySQL: `GRANT SELECT, INSERT ON crm.scores TO 'nbsandbox_writer'@'%';`. SQL Server: `GRANT SELECT, INSERT ON dbo.scores TO nbsandbox_writer;`.

`append` only inserts, so no `UPDATE`, `DELETE` or `CREATE` grant is needed, with one exception: a keyed append on MySQL sets a row's key to itself when the key is already there (see [section 5](#5-keys-write-once-or-upsert)), which MySQL counts as an update of the key's columns, so grant `UPDATE` on those columns only.

Give `UPDATE` only on the tables in `upsert_tables`:

| | Keyed append | Upsert |
|---|---|---|
| PostgreSQL | `SELECT, INSERT` | `SELECT, INSERT, UPDATE` |
| MySQL | `SELECT, INSERT, UPDATE (id)`: the key's columns | `SELECT, INSERT, UPDATE` |
| SQL Server | `SELECT, INSERT` | `SELECT, INSERT, UPDATE` |

```sql
GRANT SELECT, INSERT, UPDATE ON public.scores TO nbsandbox_writer;              -- PostgreSQL: upserts
GRANT SELECT, INSERT, UPDATE (id) ON crm.events TO 'nbsandbox_writer'@'%';      -- MySQL: keyed appends on id
```

For S3, give the access key `s3:PutObject` on `arn:aws:s3:::bucket/exports/*` only, plus `s3:GetObject` and `s3:ListBucket` for what runs read. For Azure, use a SAS for the container with write (`w`) and create (`c`) permissions; a SAS can't be limited to a folder, so keep the container's other contents somewhere else if that matters.

## 3. Write from a notebook

```python
import nbsandbox

scores = nbsandbox.sql("SELECT customer_id, ... FROM crm.orders ...")   # read as before
scores["score"] = model.predict(scores)

nbsandbox.append(scores, "crm", "public.scores")
# {"rows": 1200, "inserted": 1200, "updated": 0, "skipped": 0, "bytes": 48213, "target": "public.scores"}

nbsandbox.append(scores, "crm", "public.scores", key=["customer_id", "day"])   # only rows not there yet
# {"rows": 1200, "inserted": 15, "updated": 0, "skipped": 1185, "bytes": 48213, "target": "public.scores"}

nbsandbox.upsert(scores, "crm", "public.scores", key=["customer_id", "day"])   # and the others updated
# {"rows": 1200, "inserted": 15, "updated": 1185, "skipped": 0, "bytes": 48213, "target": "public.scores"}

nbsandbox.write_file(scores, "lake", "exports/scores-2026-12-16.parquet")   # or .csv
# {"rows": 1200, "bytes": 48213, "target": "exports/scores-2026-12-16.parquet"}
```

Each takes a pandas DataFrame or an Arrow table (or record batch), and returns what was written. `bytes` counts the Arrow data the fetcher received. Into a table, `inserted`, `updated` and `skipped` count the rows; `null` where the database doesn't tell them apart ([section 5](#5-keys-write-once-or-upsert)).

- **`append(data, name, table)`** adds the rows in one transaction: all of them or none. Columns match the table's by name. A column the table doesn't have is refused. A column the data leaves out gets the table's default. The database checks the types.
- **`append(data, name, table, key=[...])`** adds only the rows whose key the table doesn't have yet, and skips the others, in one transaction. A retried run writes nothing twice.
- **`upsert(data, name, table, key=[...])`** adds the rows whose key is new and updates the others: every column of the data that isn't in the key is set. One transaction. The table must be in the connection's `upsert_tables`.
- **`write_file(data, name, path)`** writes one object. The format comes from the name: `.parquet` or `.csv` (with a header row). An existing object at that path is replaced, as an object put does. Paths are relative to the bucket or container, under the connection's `write_prefix`. Path segments are letters, digits and `_ . = + -`, with no `..`.
- `nbsandbox.connections()` marks each name it may write with `"write": true`.
- SQL stays read-only: `nbsandbox.sql()` takes one `SELECT`. `INSERT`, `COPY … TO`, `postgres_execute` and the rest are refused, on a writable connection too. The only way to write is through these calls.

A write that can't happen raises `nbsandbox.WriteError` (a `QueryError`) with the reason, for example:

| Reason | Message names |
|---|---|
| The connection is read-only | "crm is read-only: its owner can make it writable" |
| A table it doesn't list, or a path outside its folder | the table or path, and what the connection lists |
| An upsert into a table not in `upsert_tables` | the table, and the connection's `upsert_tables` |
| A key the table doesn't enforce | the table's unique keys |
| A key column missing from the data, a null in a key, a key twice in the data | the column, or the key |
| The caller has `read` in the space | "you have read access to this space: writing needs write" |
| A read-only session | "a read-only session can't write" |
| Writes are turned off | "writes are turned off on this nbsandbox (connections.writes.enabled)" |
| The run's cap is reached | "this run's writes reached their cap" |

## 4. Who can write

Runs, schedules, function calls and read-write sessions can write, each with the connections of whoever it acts as, exactly as reads are resolved. In a shared space, each member's own bindings apply.

The caller needs `write` in the space. A run, function call or session of someone with only `read` reads as usual through a writable connection, but its writes are refused with that reason. A read-only session never writes. The role is checked when the run's fetcher starts.

## 5. Keys: write once, or upsert

Without a key, writes are **not idempotent**. A run that is run again, by its caller or by a schedule's catch-up, writes its rows again. A key makes a retry safe.

**Files:** with `key="…"`, `write_file` puts the key into the object's name (`exports/daily.csv` with `key="2026-12-16"` writes `exports/daily-2026-12-16.csv`), so a retry with the same key replaces the same object:

```python
nbsandbox.write_file(df, "lake", "exports/daily.csv", key=nbsandbox.parameters().get("day"))
```

**Tables:** `key` names the columns that say which rows are already there: one column (`key="id"`) or several (`key=["customer_id", "day"]`). The rules:

- **The table must enforce the key.** The key's columns must be exactly those of the table's primary key or of a unique constraint or unique index (in any order). The fetcher reads the table's keys from the database before it writes; any other key is refused, and the reason lists the table's unique keys. Partial (filtered) and expression indexes don't count. A table without one needs it added first: nbsandbox doesn't change tables.
- **Every row has its whole key, once.** The key's columns must be in the data. A row with a null in its key, or a key that comes twice in the data, refuses the whole write.
- **One transaction.** The write commits only if every row went in (or was skipped, or updated). A failure leaves the table as it was.
- **Binary columns** can't be written with a key: a keyed write sends its rows to the database as JSON, which doesn't carry bytes. `append` without a key takes them.

What runs on each database, and what it reports:

| Database | Keyed append | Upsert | `inserted`, `updated`, `skipped` |
|---|---|---|---|
| PostgreSQL | `INSERT … ON CONFLICT (key) DO NOTHING` | `INSERT … ON CONFLICT (key) DO UPDATE SET` the other columns | all three |
| MySQL | `INSERT … ON DUPLICATE KEY UPDATE` that sets the key to itself (not `INSERT IGNORE`, which would turn other errors into warnings) | `INSERT … ON DUPLICATE KEY UPDATE` the other columns | keyed append: all three. Upsert: `inserted` and `updated` are `null` (MySQL counts a changed row twice and an unchanged one not at all); `skipped` is 0 |
| SQL Server | `MERGE … WITH (HOLDLOCK)` on the key, `WHEN NOT MATCHED THEN INSERT` | the same, and `WHEN MATCHED THEN UPDATE SET` the other columns | all three |

- An upsert updates every row whose key is there, whether or not its values change (MySQL alone skips the unchanged ones, which is why it can't split its count). If every column of the data is in the key, an upsert has nothing to update: rows already there are left as they are.
- **MySQL:** `ON DUPLICATE KEY` acts on whichever unique key a row collides with, not only the one named. So a keyed write is refused if the table has another unique key a new row could collide on. A unique key that has a column the data leaves out, which is `AUTO_INCREMENT` or defaults to `NULL`, can't collide, and is fine (an `AUTO_INCREMENT` id beside a unique natural key, say).
- **SQL Server** needs 2016 or later (the rows go through `OPENJSON`), and a database compatibility level of 130 or more. A unique constraint on a nullable column allows only one `NULL` there: use a filtered unique index for the rest, which nbsandbox doesn't count as a key.
- **PostgreSQL** runs the write at `REPEATABLE READ`, as nbsandbox's PostgreSQL attachment does. Another transaction changing the same rows at the same time can make the write fail; nothing is written, and a retry is safe.
- Large writes go in statements of a few thousand rows each, all in the one transaction.

## 6. What is recorded

- **On the run:** a run's view (`GET /v1/spaces/{id}/runs/{run_id}`) lists its `writes`: the connection's name, its type, `append`, `upsert` or `write_file`, the target, the `key` (a keyed append's or an upsert's), rows, `inserted`, `updated` and `skipped` (`null` where the database doesn't tell, and for files), bytes and time. MCP's `run_notebook` result includes them. Only writes that were made are listed.
- **In the audit log:** every attempt the fetcher handled, as `connection.write` with the run, the caller, the target (with the key, and the rows inserted, updated and skipped) and the outcome: 200 written, 403 refused (with the reason; at most 100 refusals per run are recorded, so a notebook can't flood the log), 502 failed at the source (with its error). Read it with `GET /v1/admin/audit?action=connection.write`. A session's writes are recorded there only.

Each record is signed by the fetcher with a key of the run's own, which the notebook never sees, so a notebook can't add records or change them.

## 7. Limits

- **A cap per run:** `connections.writes.max_bytes` (default 1 GiB), counted as Arrow bytes the fetcher receives, across the run's writes. A write that would pass it is refused, and so is every later write in the run. A session or a function call has its own cap.
- The fetcher receives a write whole before it writes anything, into its spill folder (or `/tmp`), so a write the notebook breaks off leaves nothing behind. A write that fails at the source is another matter. PostgreSQL, MySQL and SQL Server roll back (keyed appends and upserts too). S3 leaves no object. Azure Blob Storage can leave an empty or partial blob at the path, which the next write to it replaces.
- A run's other limits (time, memory) apply as for reads; writes count toward nothing else.

## 8. For operators

```yaml
connections:
  writes:
    enabled: true      # NBSANDBOX_CONNECTIONS_WRITES_ENABLED: false refuses every write
    max_bytes: 1GiB    # NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES: at least 1MiB
```

On Helm: `connections.writes.enabled` and `connections.writes.maxBytes`. The gateway needs nothing new: writes use the same endpoints as reads.

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · **Write to a source** · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
