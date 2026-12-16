[Docs](../README.md) › [Connect data](README.md) › Use a connection

# Use a connection: names, queries and runs

Once you have [created a connection](create.md), a space gives it a name, and notebooks query the name in runs, sessions and function calls.

## Bind names in a space

A space binds names to connections, in one or more **environments**: the same names in each, so the same notebook reads development or production data without edits. In a shared space, owners declare the names and each member binds their own connections to them ([use/sharing.md](../use/sharing.md#data-each-members-own-connections)).

```sh
curl -u alice:… -X PUT https://nbsandbox.example/v1/spaces/$SPACE/connections -H 'Content-Type: application/json' -d '{
  "default_environment": "dev",
  "environments": {
    "dev":  {"crm": "crm-dev",  "lake": "lake-sample"},
    "prod": {"crm": "crm-prod", "lake": "company-lake"}
  }
}'
```

Names are lowercase SQL identifiers (`crm`, `sales_lake`). Sending `default_environment` declares the space's names from your bindings (owners); without it, you bind your own connections to names already declared, and `missing` says which you haven't. A connection a space binds can't be deleted until it's unbound.

## Query in a notebook

```python
import nbsandbox

df = nbsandbox.sql("SELECT * FROM crm.orders WHERE created_at >= '2026-01-01'")       # a DataFrame
for batch in nbsandbox.stream("SELECT * FROM crm.events"):                           # pyarrow RecordBatches
    ...                                                                              # process, then let go
nbsandbox.connections()                                                              # [{"name": "crm", "type": "postgresql"}, ...]
```

- **Databases** are ordinary tables: `crm.orders`, or `crm.public.orders` with the schema.
- **Object storage:** each name has two table functions, with paths inside the bucket or container (globs allowed):
  ```python
  nbsandbox.sql("SELECT region, sum(amount) FROM lake.parquet('sales/2026/*.parquet') GROUP BY 1")
  nbsandbox.sql("SELECT * FROM lake.csv('exports/latest.csv')")
  ```
- **One query can join several names:** `crm.customers JOIN lake.parquet('invoices/*.parquet') USING (customer_id)`. Filters and the columns you select are pushed to PostgreSQL; Parquet files are read only for the columns and row groups needed.
- **Big results:** `stream()` hands over a few MB at a time, so a run can process far more than its memory. Write what you keep to the run's output folder (`NBSANDBOX_OUTPUT_DIR`), as Parquet for example.
- The SQL is DuckDB's dialect.

**What a query may not do** (it fails with `nbsandbox.QueryError`, saying why): anything but one `SELECT`; send SQL to a source as is (`postgres_query`, …); read files or URLs other than its names' buckets and containers; put a path in `FROM` (`FROM 's3://…'`: use `lake.parquet('…')`); compute a table function's arguments (write paths out: `lake.csv('a.csv')`, not `lake.csv(x || '.csv')`); change settings or load extensions.

## Run, in an environment

```sh
curl -u alice:… -X POST https://nbsandbox.example/v1/spaces/$SPACE/runs -H 'Content-Type: application/json' \
  -d '{"notebook": "report.ipynb", "environment": "prod"}'
```

Without `environment`, the space's default. The run records which environment it used (`"environment"` on the run), and which connection each name meant when it was submitted.

**If the fetcher can't start** (a wrong password, a database down), the run fails at start, `platform_error`, with the fetcher's message; its log shows the fetcher's output, prefixed `[fetcher]`. A connection deleted while a run waited fails it the same way.

**Live data:** a run reads the source as it is at that moment. For results you can reproduce, read a snapshot (a dated table, a versioned Parquet folder).

## In an interactive session

A session reads the same names, from its cells ([use/sessions.md](../use/sessions.md)): open it with `"environment"` (the space's default otherwise). Its fetcher starts with it and goes when it ends; an open session keeps the environment it was opened in.

```sh
curl -u alice:… -X POST https://nbsandbox.example/v1/spaces/$SPACE/sessions -H 'Content-Type: application/json' \
  -d '{"notebook": "explore.ipynb", "environment": "dev"}'
```

## In a published function

A version records the names its space declared when it was published, and their types: `"connections": {"crm": "postgresql"}` on the version. A call names the environment (`"environment"` on `…/invoke`, the space's default otherwise), where the **caller's own bindings** must give every one of those names a connection of the same type; otherwise the call is refused (`400`) before anything runs, saying which names are missing. The run reads only the names its version declared.

Anyone with a role in the space can call its functions ([use/sharing.md](../use/sharing.md)), each with their own connections behind the same names.

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · **Use a connection** · [Call an HTTP API](http-apis.md) · [Write to a source](writes.md) · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
