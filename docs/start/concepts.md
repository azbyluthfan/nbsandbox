[Docs](../README.md) › [Get started](README.md) › Concepts

# Concepts

The words nbsandbox uses, each in a short paragraph with a link to where it is explained. Read top to bottom: each term builds on the ones before it.

## Space

A **space** is a folder for one project: its notebooks, data files and run outputs. Code running in one space can't see any other space. A space has a quota (500 MiB by default) that counts its files, run outputs and published function versions, and deleting it deletes everything in it. See [spaces and files](../use/spaces-and-files.md#spaces).

## File and version

A space's **files** are notebooks, Python scripts and any other files, in folders. Every file has a **version**, the SHA-256 of its bytes, that changes whenever its contents do. Saving a file sends the version you edited, so the server refuses to overwrite someone else's change instead of losing it. See [editing and managing files](../use/spaces-and-files.md#editing-and-managing-files).

## Run

A **run** executes a whole notebook (or a Python script) once, from top to bottom, in a fresh container with no network, with the caller's parameters. It runs the notebook as it was when the run started. A run waits in a queue, then ends with a status: `succeeded`, `failed`, `oom`, `timeout`, `cancelled` and so on. See [runs](../use/runs.md).

**Read-only run.** A space has one active run that may change its files at a time. A run started with `"space": "read-only"`, and every function call, sees the files read-only and can run beside it. See [runs](../use/runs.md).

## Kernel

The **kernel** is the Python 3 process that executes a notebook's cells inside the container. In a run it lives as long as the run; a crash ends the run as `kernel_died`, and cancelling gives it 5 seconds to stop. In an interactive session it stays between cells, keeping the variables, and can be interrupted or restarted. Notebooks for other languages are refused. See [runs](../use/runs.md) and [interactive sessions](../use/sessions.md).

## Result, output and artifacts

A finished run has a **result**: its status, and the value the notebook returned with `nbsandbox.output()` (or, for a streamed output, the items it sent with `nbsandbox.emit()`), or an error saying what went wrong. Its other **outputs** are the executed notebook (`output.ipynb`), its rendered HTML and its log. **Artifacts** are the files the notebook wrote into the folder named by `NBSANDBOX_OUTPUT_DIR`, kept with the run and copied into the space on request. See [results and live logs](../use/results.md) and [the notebook library](../reference/notebook-library.md#returning-results).

## Run size

A run's limits (memory, CPUs, processes, `/tmp`, time) come from its **size**. An operator can offer several sizes, say `small` and `large`; a run or function call names one, and without one gets the default. A size other than the default needs the scope `nbsandbox.size.<name>`. See [run sizes](../operate/capacity.md#run-sizes).

## Runner image and image catalog

Every run and session runs in a **runner image**: Python 3.13 and a fixed set of packages, called `default`. The operator may list more images in an **image catalog**, each built on the default one with what a team needs (system software, fonts, packages), pinned by digest. A space picks one by name; users never give an image reference. See [choosing an image](../use/images.md) and [operating images](../operate/images.md).

## Package set

A space that needs more Python packages than its image has lists them in a `requirements.txt`. nbsandbox builds them once, in a separate build step with network access, into a **package set**, which the space's runs and sessions import as if it were in the image. Runs themselves still have no network. It is off unless the operator turns it on. See [a space's own packages](../use/packages.md).

## Function and version

A **function** is a notebook published for other services to call with JSON and get JSON back. Publishing copies the notebook, its contract and the files it lists into an immutable **version** (1, then 2, and so on), so editing the space changes nothing for callers until the next publish. Each call is a read-only run of that version. See [functions](../use/functions.md).

## Contract

A function's **contract** says what it accepts and how it returns its result: an input JSON Schema, and either an output schema for one value (`nbsandbox.output`) or a stream of items (`nbsandbox.emit`) with each item's schema. It lives in the notebook's metadata or in the publish request. Parameters that don't match are refused before anything runs; a result that doesn't match fails the call. See [the contract](../use/functions.md#the-contract).

## Interactive session

An **interactive session** is one notebook's live kernel: run a cell, see its output, keep the variables, run the next, with the same isolation and limits as a run. A session is read-write (its changes go back to the space) or read-only, belongs to whoever opened it, and ends when it has been idle for a while or after a maximum time. See [interactive sessions](../use/sessions.md).

## Schedule and fire

A **schedule** runs a notebook, or calls a function, at set times given by a cron expression and a time zone. Its runs act as the person who made it. Each time it is due is a **fire**, recorded with its outcome: a run started, skipped (the previous run still running, say), refused, or pending. See [schedules](../use/schedules.md).

## Connection

A **connection** is one of your data sources: a PostgreSQL, MySQL or SQL Server database, S3-compatible or Azure Blob object storage, or an HTTP API, with its credential. The credential goes to the deployment's secret provider and never comes back in any response, nor into a run. Connections are off unless the operator turns them on. See [connections](../connect/overview.md) and [create a connection](../connect/create.md).

**Writable connection.** A connection is read-only by default. Its owner can make a database or object storage connection writable (`"access": "read_write"`), listing the tables or the folder runs may write. Notebooks then append rows, upsert, create tables or write files there, and nowhere else. See [write to a source](../connect/writes.md).

**Per-run credential.** An HTTP connection can take its credential with each run instead of storing one, so an API sees the user a run acts for. See [per-run credentials](../connect/per-run-credentials.md).

## Name, environment and binding

Notebooks never name a connection directly. A space declares short **names** (`crm`, `lake`), and each **environment** of the space (`dev`, `prod`) says which connection each name means: that link is a **binding**. The same notebook then reads development or production data without edits; a run, session or function call picks the environment, or gets the space's default. In a shared space, owners declare the names and each member binds their own connections to them. See [use a connection](../connect/use.md#bind-names-in-a-space).

## Fetcher

A run that reads data gets a **fetcher**: a second container that holds the run's credentials and never runs notebook code. The notebook asks its fetcher, with a token for that fetcher only: SQL and files through DuckDB and Arrow Flight, HTTP APIs through a proxy that adds the credential. The fetcher lives as long as the run, session or call. See [connections](../connect/overview.md#where-a-credential-goes) and [the architecture](../architecture/overview.md#a-reading-run-runner-fetcher-gateway).

## Egress gateway

The **egress gateway** is a small proxy shared by all fetchers, and their only way out. It lets each fetcher reach only the endpoints its run's connections name, as a token signed by nbsandboxd says, and never loopback or link-local (cloud metadata) addresses. See [the architecture](../architecture/overview.md#the-parts) and [turning connections on](../connect/setup.md).

## Caller ID and scopes

Every request comes from a **caller ID**: a username from `users.yaml` for basic auth (`alice`), or `<prefix>:<claims>` for an identity provider's token (`entra:<tid>:<oid>`). There is no user table: spaces belong to the caller ID. A token's **scopes** say what kinds of request it may make (`nbsandbox.read`, `nbsandbox.runs`, `nbsandbox.functions.invoke` and so on). See [authentication](../auth/overview.md) and [scopes](../reference/scopes.md).

## Member, role and group

A space's **members** are the callers it is shared with, each with a **role**: `read` (see everything, call functions), `write` (also change files, start runs, open sessions, publish) or `owner` (also manage members, names and the space). The creator is always an owner. A role can also go to a **group** of the identity provider or of `users.yaml`, so everyone in the group has it. A token's scopes still apply on top of the role. See [sharing a space](../use/sharing.md#roles) and [groups](../use/sharing.md#groups).

## Expiry

A space can **expire**: nbsandbox deletes it, with everything in it, once it has gone unused for a set time (`expires_after`). Runs, sessions, file changes and publishing count as use; reading does not. A space with a schedule that is on, or a published function, never expires. See [expiry](../use/spaces-and-files.md#expiry).

## Worker and roles

nbsandboxd is one program that can play two **roles**: `api` (the API, the web UI and the streams) and `worker` (running runs and sessions in Docker containers or Kubernetes Pods). One process can do both (`role: all`, the default), or several processes split them, sharing one PostgreSQL database and one object store. A **worker** claims queued runs with a lease, so a run whose worker goes away is taken over by another. See [scaling out](../deploy/scaling.md) and [the architecture](../architecture/overview.md#a-run-start-to-end).
