[Docs](../README.md) › [Architecture](README.md) › Where data lives

# Where data lives

What nbsandbox keeps, and where: PostgreSQL holds the index and every rule that needs consistency; object storage holds the bytes; a worker's disk holds only the working copies of what is active now. The [overview](overview.md) shows the parts; this page is what is inside them. The code is in `internal/store/` (PostgreSQL, with its migrations), `internal/blob/` (object storage) and `internal/spaces/` (files, quotas, working copies).

```
                 nbsandboxd (any node)
          ┌──────────────┴──────────────┐
          ▼                              ▼
     PostgreSQL                    object storage
  which file has which bytes,      sha256/ab/cd/<sum>   file contents, run inputs and
  runs and the queue, sessions,                         outputs, function bundles
  schedules, connections, audit    packages/<key>.tar   package sets
          │
          └─ worker's data folder: work/<id>/ and runs/<id>/ for active runs and sessions only
```

Every node shares one database and one object store; no node keeps anything it can't lose ([scaling out](../deploy/scaling.md)).

## PostgreSQL

**Migrations run at startup.** `store.Open` applies the numbered files in `internal/store/migrations/` (embedded in the binary) that are newer than the highest version in `schema_version`, in one transaction under an advisory lock, so processes starting together don't race. There is no separate migration step.

**The main tables, by area:**

| Area | Tables | What |
|---|---|---|
| Spaces and access | `spaces`, `space_members`, `caller_groups`, `space_idempotency` | each space (owner, name, expiry, image), its grants to callers and groups, each caller's groups as last seen, creation idempotency keys |
| Files | `files` | the index: one row per path in a space, `kind` (file or folder), `sha256`, `size`, `modified_at` |
| Runs | `runs`, `run_files`, `run_events`, `run_log_chunks`, `run_samples`, `idempotency` | the run and the queue (`status`, `queue_seq`, `worker`, `lease_until`, `token`); its stored files; status, item, progress and cell events; live log batches; usage samples; run idempotency keys |
| Run data access | `run_connections`, `run_credentials`, `run_writes` | the connections a run reads, its per-run credentials (sealed, deleted when it ends), the writes it made |
| Functions | `functions`, `function_versions`, `function_version_files` | each function, its immutable versions (contract, image, package lock), and each version's bundle |
| Sessions | `sessions`, `session_connections`, `session_samples` | each session (mode, status, worker), its connections, its usage |
| Connections | `connections`, `builtin_secrets`, `space_environments`, `space_names`, `space_bindings` | connections (never their credential, except sealed in `builtin_secrets` with the built-in provider), a space's environments, its declared names and each member's bindings |
| Schedules | `schedules`, `schedule_fires` | each schedule and its next fire time; one row per fire time |
| Packages | `package_sets` | each set's key and build status |
| Cluster | `workers`, `drain` | each worker's role, version, capacity, images, usage and session address; whether the workers are drained |
| Web UI and audit | `ui_logins`, `ui_sessions`, `audit_events` | sign-ins in progress, signed-in browsers (keyed by a hash of the cookie), the audit log |

Rules that several nodes must agree on are enforced by the database itself: one writing run per space (a unique index), the run queue and claims (`FOR UPDATE SKIP LOCKED`, [runs](runs.md#the-queue)), fencing tokens, version checks on files, quotas, run limits, and exactly-once schedule fires. Nodes wake each other with `LISTEN/NOTIFY` (`internal/store/notify.go`) and re-check on timers.

## Object storage

`blob.Store` (`internal/blob/blob.go`) is deliberately small: put, get, head, and delete and list for cleanup. Objects are **immutable**; anything that needs consistency (which path has which bytes, renames, quotas) is in PostgreSQL. That is the common ground of S3-compatible stores and Azure Blob Storage, and every adapter (`internal/blob/s3store`, `internal/blob/azstore`, an in-memory one for tests) passes the same suite (`internal/blob/blobtest`).

| Key | Holds | Referenced by |
|---|---|---|
| `sha256/<2>/<2>/<sum>` | **content-addressed** bytes: spaces' files, a run's notebook snapshot, parameters and outputs, function bundles | `files`, `run_files`, `function_version_files` |
| `packages/<key>.tar` | a built [package set](../use/packages.md) | `package_sets` |

- **Stored once.** A content key is the SHA-256 of the bytes, so identical files in any space, run or version are one object, and putting the same bytes again is harmless. Bytes are spooled to a temporary file first, since the key is known only after reading them all.
- **Only nbsandboxd has the credential.** It reads it from its environment or gets it from the cloud's identity, keeps it in memory, and never passes it to a run, a fetcher or a package build ([object storage](../deploy/object-storage.md)).

### Cleanup of unreferenced contents

Deleting a file, a run or a version removes only index rows. The hourly cleanup ([runs](runs.md#cleanup)) then removes `sha256/` objects that no row in `files`, `run_files` or `function_version_files` refers to and that were last written more than an hour ago (`CollectGarbage` in `internal/spaces/cleanup.go`). Each candidate is checked again just before it goes. A write that reuses contents older than 10 minutes writes them again (`blob.RefreshAfter`), so the cleanup never removes bytes an upload is about to record. Package sets nobody used for `packages.retention` are removed separately.

## File versions and If-Match

A file's **version** is the SHA-256 of its bytes, the `sha256` column of its `files` row. It is the `ETag` of a download and `version` in a listing. nbsandbox keeps the current contents of each path, not a history of earlier ones.

```
PUT …/files/report.csv   If-Match: "<sha256 the client read>"
  stage and hash the bytes ──► put sha256/… if not there ──► one transaction:
      compare the row's sha256 with If-Match ──► 412 version_mismatch (current_version)
      write the row, check the space's quota  ──► 413 payload_too_large
      commit ──► 200 with the new version
```

- Replacing a file needs `If-Match` (`428` without it); `If-None-Match: *` creates only. The checks are in `internal/spaces/manage.go` and `PutFiles` in `internal/store/files.go`.
- Uploads, saves, a run's write-back and a session's sync all go through the same index with the same checks. A run or session compares each path with the version it checked out, which is how an edit made meanwhile wins and the other version becomes a conflict file ([runs](runs.md#a-runs-files)).

The client's side of this is in [edit a file without overwriting someone else's changes](../use/spaces-and-files.md#edit-a-file-without-overwriting-someone-elses-changes).

## Quotas

A space's quota (`uploads.max_space`, 500 MiB by default) covers its files, its runs' stored files, its published versions, and its working copies on the worker. nbsandboxd enforces it, not the file system:

- **Writes to the index** check the files' total inside the transaction (`checkQuota`), against the quota less what is on the worker's disk.
- **Runs** are checked every few seconds while they work and stopped over quota (`resource_disk`); their changes are then not written back. On Kubernetes, `/space` and `/run` also have an ephemeral-storage limit.
- **Sessions** over quota are ended; their changes aren't stored.

Per-file limits (`uploads.max_file`) and capacity planning are in [capacity](../operate/capacity.md).

## How a run's files reach it

1. **At submission** the notebook and its parameters are stored as content objects and recorded in `run_files`, so any worker can start the run and later edits don't change it.
2. **When it starts** the worker builds two folders in its data folder from the index and object storage: `work/<run>/`, the working copy of the space (or of the function version's bundle), and `runs/<run>/`, the run's own folder with the snapshot. Package sets are unpacked once per worker into its cache.
3. **Docker** bind-mounts them at `/space` and `/run` (and the set read-only). **Kubernetes** copies them as tar streams into the Pod's own volumes through `pods/exec`, and copies them back out at the end ([isolation](isolation.md#kubernetes)).
4. **When it ends** the worker writes back the working copy (writing runs), stores the run's folder as content objects in `run_files`, and removes both folders.

A session works the same way, with a working copy that lives as long as the session ([sessions](sessions.md#writing-files-back)).

## Backups

Everything worth keeping is in the two stores, and **both are needed**: the database without the objects has no bytes, and the objects without the database have no names. The worker's data folder holds only active runs' and sessions' copies and isn't backed up. A run that was active when the backup was taken ends `interrupted` after a restore. With connections on, the built-in secret store's values need `connections.secrets.master_key`, which is kept apart from the backups. Procedures, and the restore drill: [backup and restore](../operate/backup.md).

## Where to go next

- [Runs and workers](runs.md): the queue and leases these tables carry.
- [Object storage](../deploy/object-storage.md): choosing a store and its credential.
- [Backup and restore](../operate/backup.md): the commands.
- [Spaces and files](../use/spaces-and-files.md): files from the user's side.
