[Docs](../README.md) › [Connect data](README.md) › Overview

# Reading data where it lives: connections

A notebook can read a database or an object store, and call an HTTP API, without the data being copied into nbsandbox, and without seeing a host name or a password. The user registers a **connection** once (where the data is, and its credential), and a space gives it a short **name**. The notebook then queries the name:

```python
import nbsandbox

orders = nbsandbox.sql("SELECT region, sum(amount) AS total FROM crm.orders GROUP BY 1")   # a pandas DataFrame
```

Runs still have no network. Each reading run gets a **fetcher**: a second container that holds the run's credentials, runs the query with DuckDB, and streams the result to the run as Arrow. The fetcher reaches its sources only through nbsandbox's **egress gateway**, and only the endpoints of that run's connections. The design is in [project/plan-data-access.md](../project/plan-data-access.md).

This is off unless the operator turns it on ([turning connections on](setup.md)).

**What works today:**
- PostgreSQL, MySQL and SQL Server databases, S3-compatible object storage (AWS S3, MinIO, Ceph, RustFS) and Azure Blob Storage, with CSV and Parquet files.
- HTTP APIs (JSON, uploads, server-sent events), called by the notebook's own code through the fetcher, which adds the credential: a header token, basic auth, or OAuth 2.0 client credentials ([Call an HTTP API](http-apis.md)).
- Runs, interactive sessions and published functions, on Docker and on Kubernetes.

**Not yet:** Azure Blob Storage with Entra ID (a managed identity or workload identity): a connection uses an account key, a SAS token or a connection string.

**In the web UI:** **Connections** on the spaces page lists yours, to add, change or delete (the secret field is write-only); each space's page has a **Connections** section, a name per row and an environment per column; and where a space has several environments, a picker next to **Run** chooses the one runs, sessions and function calls read in.

## What a run can and can't reach

| | |
|---|---|
| The credentials | Never in the run: only the fetcher has them, for APIs too, per-run ones included. The run gets a token for its own fetcher. |
| The sources directly | No: the run's network is private to it and its fetcher (and the gateway, which needs the fetcher's own token). |
| An API, beyond its connection | Only paths under the connection's `url`, with the run's token, and certificates checked. |
| Another run's fetcher | No: each reading run has its own network (Docker), or its own network policies (Kubernetes). |
| The internet | No. |
| The fetcher's files and settings | No: it reads only its run's buckets and containers, and its configuration is locked after start. |
| The gateway | Only to the endpoints in the run's token, never loopback or link-local (cloud metadata) addresses, whatever the token says. |

The integration tests check each row (`make test-connections`).

## When something fails

| What fails | What a notebook sees |
|---|---|
| A source stops | Its queries raise `nbsandbox.QueryError` with the source's error; they work again once it is back. |
| The gateway restarts | Queries work again once it is back: its tokens are signed, not stored. |
| The fetcher stops (out of memory, its Pod deleted) | Every query raises `QueryError`: "the fetcher can't be reached". A run carries on without its data; a session needs starting again. A fetcher whose network vanishes without closing its connections (a lost node) fails a waiting query within about six and a half minutes. |
| A Secret a connection references is deleted, or loses its key (Kubernetes) | The run or session fails at start within seconds, with the kubelet's message naming the Secret. A rotated value applies from the next run on. |
| nbsandboxd restarts | A session reconnects and reads through the same fetcher; a run ends as interrupted. Either way, a fetcher and its network don't outlive their run or session. |

The integration tests check each row (`TestConnectionsFetcherDies`, `TestConnectionsSessionFailures`, `TestConnectionsRunInterrupted`, `TestConnectionsKubernetesReference`).

---

Connections: **Overview** · [Create a connection](create.md) · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
