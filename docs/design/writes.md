[Docs](../README.md) › [Design](README.md) › writes to external sources

# Plan: writes to external sources

**Status:** released in v0.7.0 (2026-12-17) ([connect/writes.md](../connect/writes.md)); keyed appends and upserts, the second phase, are [below](#upserts-the-second-phase), and creating tables, the third, [below that](#creating-tables-the-third-phase) (both released in v0.8.0, 2026-12-21). Where the first phase's build differs from the plan below:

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
- `key="…"` on a write makes a retry safe where it can be: `write_file` puts the key into the object's name, so a retry overwrites the same object. For `append`, a key needs a unique column in the table to skip rows already written: that is upsert work, for a later phase, and `append` refuses a `key` until then. (Built in the second phase: [below](#upserts-the-second-phase).)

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

Creating tables, updates, deletes and upserts (upserts and keyed appends: the second phase, below; creating tables: the third); Iceberg; writes through injected credentials; cross-write transactions (several appends committed together).

## Upserts: the second phase

A keyed append and an upsert, as built ([connect/writes.md](../connect/writes.md#5-keys-write-once-or-upsert)).

### U1. The calls

```python
nbsandbox.append(df, "crm", "public.scores", key=["id"])   # rows whose key the table doesn't have; the others skipped
nbsandbox.upsert(df, "crm", "public.scores", key=["id"])   # those inserted, the others updated
```

- `key` is a column or a list of them (at most 32). `upsert` needs one; `append` without one is the first phase's append, unchanged.
- An upsert sets every column of the data outside the key. With no such column it updates nothing (rows already there are left as they are).
- Both return `{"rows", "inserted", "updated", "skipped", "bytes", "target"}`; a plain append returns them too (`inserted` = `rows`). `write_file` is unchanged.

### U2. The key the table enforces

- The key's columns must be exactly those of the table's primary key, a unique constraint or a unique index (in any order). The fetcher reads them from the database's catalog before it receives the data: PostgreSQL `pg_index` (unique, immediate, valid, not partial, no expressions; INCLUDE columns left out), MySQL `information_schema.STATISTICS` (a prefix or a functional part matches no key), SQL Server `sys.indexes` (unique, not filtered, not disabled). Anything else is refused, naming the table's unique keys.
- After the data is received: a null in any key column, or a key twice in the data, refuses the write (the database would otherwise refuse the second row, or update a row twice).
- **MySQL:** `ON DUPLICATE KEY` fires on any unique key a row collides with. A keyed write is refused when the table has another unique key a new row could collide on; one with a column the data leaves out that is `AUTO_INCREMENT`, or nullable with a `NULL` default (a `NULL` collides with nothing), can't, and is allowed. This keeps the common table of an `AUTO_INCREMENT` id and a unique natural key usable.

### U3. Per database

One transaction per write (the DuckDB transaction the extension maps to one on the source), all or nothing. The statement is the database's own, sent through the extension's execute function (`postgres_execute`, `mysql_execute`, `mssql_scan`), not DuckDB's `INSERT … ON CONFLICT` on the attached table: DuckDB runs that by reading the whole table's keys into the fetcher and deciding there, which reads every row and races a concurrent writer.

| Database | Keyed append | Upsert | Counts |
|---|---|---|---|
| PostgreSQL | `INSERT … SELECT … FROM json_populate_recordset(NULL::table, $tag$…$tag$) ON CONFLICT (key) DO NOTHING` | `… DO UPDATE SET c = EXCLUDED.c` | `RETURNING (xmax = 0)`, counted into transaction-local settings (`set_config`) and read back in the same transaction |
| MySQL | `INSERT … SELECT … FROM JSON_TABLE(?, '$[*]' COLUMNS (…)) ON DUPLICATE KEY UPDATE key = key` (the table's own key: a no-op, so 0 affected rows) | `… ON DUPLICATE KEY UPDATE c = s.c` | `ROW_COUNT()`: a keyed append's inserted rows; an upsert's `inserted` and `updated` are `null` (2 per changed row, 0 per unchanged one) |
| SQL Server | `MERGE table WITH (HOLDLOCK) USING (SELECT … FROM OPENJSON(N'…') WITH (…)) ON key WHEN NOT MATCHED BY TARGET THEN INSERT` | and `WHEN MATCHED THEN UPDATE SET` | `OUTPUT $action` into a table variable |

- **The rows travel as JSON,** one document per statement of up to about 2 MiB of Arrow data (at most 20,000 rows), built by DuckDB from the received data; the database turns each value into its column's type (PostgreSQL by the table's row type; MySQL and SQL Server by the columns' types read from `information_schema`, with `ERROR ON ERROR` on MySQL so a value that doesn't convert fails rather than becoming `NULL`). PostgreSQL gets objects by column name; MySQL and SQL Server arrays by position, so no column name goes into a JSON path. Times with an offset go to MySQL and SQL Server as UTC. Binary columns are refused for keyed writes (JSON carries no bytes); a plain append still takes them.
- **Quoting:** names are checked against the table's columns and quoted for each database; the data is a dollar-quoted literal with a random tag it doesn't contain (PostgreSQL), a prepared statement's parameter (MySQL), or an `N'…'` literal with quotes doubled (SQL Server, which has no backslash escapes).
- **Failures** name the database's own reason, without the statement (which holds the data) the extension's message quotes.
- **Grants:** PostgreSQL and SQL Server keyed appends need `INSERT` only; MySQL's needs `UPDATE` on the key's columns (the no-op update). Upserts need `UPDATE`.

### U4. Permission

- A connection has `upsert_tables`, exact `schema.table` names, each one of its `write_tables` (an upsert inserts rows too). Upserting changes rows already there, more than appending, so it is a list of its own; a keyed append needs only `write_tables`. Checked like `write_tables` (HTTP, gRPC, the web UI's form); `access: read` drops it; a `write_tables` change that drops a table still in `upsert_tables` is refused.
- The fetcher gets the list in its configuration (`write.upsert`) and refuses an upsert into any other table, naming the list. HTTP connections and operator connections take no access, as before.
- Migration 29: `connections.upsert_tables`.

### U5. Records

- A write record carries the op (`append`, `upsert`, `write_file`), the key (a keyed append is `append` with a key), and `inserted`, `updated`, `skipped`, `null` where the database doesn't tell. They are signed as before.
- The run's `writes` (HTTP, gRPC `RunWrite`, MCP) and the audit row carry them (`append (key id) crm public.scores: 3 rows (1 inserted, 0 updated, 2 skipped), 120 bytes`). Migration 29: `run_writes` gains `upsert`, `key_columns`, `inserted`, `updated`, `skipped`.

### U6. Tests

- Fetcher unit tests: each refusal (key not enforced, not in `upsert_tables`, null key, duplicate key, missing key column, binary columns, MySQL's other unique keys), the statements per database (quoting, the dollar-quote tag), the JSON documents and their split, a failure's message.
- Go unit tests: `upsert_tables` validation and patches, the fetcher's configuration, records with keys and counts, the audit detail, the store.
- Integration (`make test-connections`): on PostgreSQL, MySQL and SQL Server, a keyed append twice (the second writes nothing), an upsert inserting and updating, read back from the source; the refusals, as isolation findings `connections-write_keyed_postgresql`, `…_mysql`, `…_sqlserver`; MySQL's keyed append with `UPDATE` on the key column only.

### Not in this phase

Creating or altering tables (creating them: the third phase, below), deletes, Iceberg, cross-write transactions; binary columns in keyed writes.

## Creating tables: the third phase

A run creates a table for its results, then fills it, as built ([connect/writes.md](../connect/writes.md#6-create-a-table)).

### C1. The call

```python
nbsandbox.create_table(df, "crm", "reports.daily", key=["id"])   # {"created": true, "target", "columns": [{"name", "type"}], "key"}
nbsandbox.append(df, "crm", "reports.daily")
```

- Databases only (PostgreSQL, MySQL, SQL Server). The table gets the data's columns: their names as they are (1 to 63 bytes, no control characters, no spaces at either end; at most 1,000 columns) and a type mapped from each one's Arrow type ([C3](#c3-types)). `key` (a column or a list of them, at most 32) makes those columns `NOT NULL` and the table's primary key.
- It writes no rows. The runner sends the data's schema only (a `DoPut` with no batches); the fetcher refuses a stream with rows. A key column with nulls in the data is refused by the runner before it sends anything (those rows could never be appended); it is the only refusal not in the audit log.
- No `DROP`, `ALTER`, `TRUNCATE` or replace mode.

### C2. A table already there

- The fetcher reads the table from the database's catalog first (PostgreSQL `pg_class`, `pg_attribute` and `pg_index`; MySQL `information_schema.TABLES` and `COLUMNS`; SQL Server `sys.objects`, `sys.columns` and the primary key's `sys.index_columns`).
- Not there: one `CREATE TABLE` (names quoted for each database), in one transaction, through the extension's execute function (`postgres_execute`, `mysql_execute`, `mssql_exec`), as the upserts' statements are. Then the attachment's cached catalog is cleared (`pg_clear_cache`, `mysql_clear_cache`, `mssql_refresh_cache`), so an append in the same run finds the table.
- There, as asked: nothing happens; `{"created": false}` with the table's own column types. "As asked" means the same column names (in any order), each column's type of the family the data's would map to (`int`, `float`, `bool`, `text`, `decimal`, `date`, `timestamp`, `timestamptz`, `binary`: any integer type for an integer, `varchar` for text), and the same primary key (none if no key was given). Nullability of other columns isn't compared.
- There, differently (or not a table): refused, naming each difference.
- A `CREATE TABLE` that fails is checked again: if the table is there now (another run made it meanwhile), it is compared as above; if not, the database's reason is the failure.

### C3. Types

| Family | Arrow | PostgreSQL | MySQL | SQL Server |
|---|---|---|---|---|
| int | int8–int64, uint8–uint32 | `smallint`, `integer`, `bigint` by width | `smallint`, `int`, `bigint` | `smallint`, `int`, `bigint` |
| decimal | decimal(p, s); uint64 as (20, 0) | `numeric(p, s)`, p ≤ 1000 | `decimal(p, s)`, p ≤ 65 | `decimal(p, s)`, p ≤ 38 |
| float | float16/32, float64 | `real`, `double precision` | `float`, `double` | `real`, `float` |
| bool | bool | `boolean` | `boolean` (`tinyint(1)`) | `bit` |
| text | string, large string (dictionaries: their values) | `text` | `longtext`; `varchar(255)` in a key | `nvarchar(max)`; `nvarchar(450)` in a key |
| date | date32, date64 | `date` | `date` | `date` |
| timestamp | timestamp | `timestamp` | `datetime(6)` | `datetime2` |
| timestamptz | timestamp with a zone | `timestamptz` | `datetime(6)` (family timestamp: MySQL has none with a zone) | `datetimeoffset` |
| binary | binary, large and fixed-size | `bytea` | `longblob`; `varbinary(255)` in a key | `varbinary(max)`; `varbinary(900)` in a key |

Anything else (a null-typed column, lists, structs, durations, times of day) is refused, naming the column and its type. MySQL and SQL Server can't index a whole `longtext` or `nvarchar(max)`, hence the sized types for key columns.

### C4. Permission

- A writable database connection has `create_schemas`: exact schema names (letters, digits, `_` and `$`; at most 100), checked like `write_tables` (HTTP, gRPC `CreateSchemas`, the web UI's form, OpenAPI). `access: read` drops it; object storage refuses it.
- A writable database needs `write_tables` or `create_schemas`, or both. A connection with `create_schemas` alone is attached writable for runs that may write.
- A run may create tables only in those schemas. A table in one of them (created by a run or not) may be appended to, plainly or on a key, as if it were in `write_tables`, so a run can create a table and fill it. `upsert_tables` may name tables in `create_schemas` too: each must be in `write_tables` or in one of `create_schemas`, and a change that drops what an upsert table needs is refused.
- The fetcher gets the schemas in its configuration (`write.create`). The caller's role, writes on, and read-only sessions decide as for every write.
- The docs tell owners to grant `CREATE` on those schemas only (PostgreSQL `USAGE, CREATE ON SCHEMA`; MySQL `CREATE, SELECT, INSERT ON schema.*`; SQL Server `CREATE TABLE` and `ALTER` on the schema).

### C5. Records

- A write record with op `create_table`, the target, the key, `rows` 0, `bytes` 0, and `created` (true or false), signed as before; refusals and failures are recorded as for every write.
- The run's `writes` (HTTP, gRPC `RunWrite.created`, MCP) carry `created` for this op only; nbsandboxd records a `create_table` with no rows, bytes or counts whatever the record says. The audit detail reads `create_table (key id) crm reports.daily: created`, or `…: there already, as asked (nothing changed)`.
- Migration 31: `connections.create_schemas`, and on `run_writes` the `create_table` op and `created`.

### C6. Tests

- Fetcher unit tests: the types per database, the statements (quoting), the families read from each catalog, a table there as asked and each way it can differ, the race (created meanwhile, or a real failure), each refusal, the record.
- Go unit tests: `create_schemas` validation and patches, upsert tables in a create schema, the fetcher's configuration, records and audit details of `create_table`, the store.
- Runner unit tests: the schema sent without rows, a key column with nulls refused.
- Integration (`make test-connections`): on PostgreSQL, MySQL and SQL Server, with `CREATE` on one schema only, a run creates a table, appends to it, creates it again (`created` false), appends on its key and upserts, and reads it back; the refusals (a schema not in `create_schemas`, a read-only connection, a table there that differs, a list column, a missing key column, a key with nulls), as isolation findings `connections-write_create_postgresql`, `…_mysql`, `…_sqlserver`.

### Not in this phase

Altering or dropping tables, indexes other than the primary key, column defaults and constraints, Iceberg, cross-write transactions.
