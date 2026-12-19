[Docs](../README.md) › [Call it from code](README.md) › Spaces and files

# Spaces and files through the API

Creating a space, uploading and editing its files, and sharing it. The examples use the `nb` helper from [Basics](overview.md#basics).

## 1. Set up a space and its files

A **space** holds a notebook and the files it reads. Runs see the space's files as their working directory.

**Create the space:**

```bash
nb -H 'Content-Type: application/json' -d '{"name": "forecast"}' "$NBSANDBOX_URL/v1/spaces"
```
```json
{"id": "6f1c…", "name": "forecast", "owner": "alice", "role": "owner", "created_at": "2026-11-07T08:00:00Z", "updated_at": "2026-11-07T08:00:00Z",
 "usage": {"bytes_used": 0, "quota_bytes": 524288000, "file_count": 0, "run_count": 0}}
```

Keep the `id`: every other call uses it (`SPACE=6f1c…` below).

**For automation:** `members` grants roles in the same call (`[{"principal": "bob", "role": "write"}]`), so the space never exists without them ([use/sharing.md](../use/sharing.md)). An `Idempotency-Key` header makes a retry safe: the same key and body within `runs.idempotency_window` (24 hours) return the space the first request created, with `200`; another body with that key is `422`.

**Let it expire:** `expires_after` (`"72h"`, `"90m"`, or a number of seconds; 1 hour to `spaces.max_expiry`) has nbsandbox delete the space once it has gone unused that long. Every view of the space then has `expires_after` and `expires_at`; both are `null` for a space that never expires. Without it the space gets `spaces.default_expiry` (none by default). The guide, with what counts as use: [use/spaces-and-files.md](../use/spaces-and-files.md#expiry).

**Upload files:** one request takes any number of parts named `file`. It is all or nothing: if one part is refused, nothing is stored. `?folder=` puts them in a folder (created if missing).

```bash
nb -F file=@forecast.ipynb "$NBSANDBOX_URL/v1/spaces/$SPACE/files"
nb -F file=@q1.csv -F file=@q2.csv "$NBSANDBOX_URL/v1/spaces/$SPACE/files?folder=data"
```
```json
{"files": [{"path": "data/q1.csv", "type": "file", "size": 5120, "modified": "…", "version": "9f86d081…"},
           {"path": "data/q2.csv", "type": "file", "size": 4980, "modified": "…", "version": "2c26b46b…"}]}
```

- **`201`:** stored. An upload replaces files with the same name.
- **`400`:** a bad name (a filename can't contain `/` or `..`; use `?folder=`), or a notebook that isn't nbformat 4.
- **`413`:** a file is over `uploads.max_file` (50 MB by default) or the space would go over its quota. Nothing was stored.

**Check what's there:** `GET /v1/spaces/$SPACE/files` lists files and folders, sorted by path, each file with its `version`. `GET /v1/spaces/$SPACE` gives the space with its usage against the quota.

**Check the runtime first (optional):** `GET /v1/runtime` lists the runner image's Python version, packages and module names, and the limits a run gets: the default size's, and the sizes a run may choose (`sizes`, `default_size`), if the operator offers them. A notebook that imports something not on the list fails with `missing_package`. If the operator offers more images, `GET /v1/images` lists them and a space picks one with `image` ([use/images.md](../use/images.md)); `GET /v1/runtime?image=<name>` describes one.

## 3. Edit a file without overwriting someone else's changes

Every file has a **version** that changes whenever its contents do (the SHA-256 of its bytes; treat it as an opaque string). Send the version you edited when saving; if the file changed in the meantime, the server refuses rather than silently overwriting.

```
GET file ──► ETag: "v1" ──► edit ──► PUT with If-Match: "v1"
                                        ├─ 200: saved; the response has the new version
                                        └─ 412: changed meanwhile; current_version says to what
```

**1. Get the file and its version:**

```bash
nb -D - -o model.py "$NBSANDBOX_URL/v1/spaces/$SPACE/files/src/model.py"   # the ETag header is the version
```

The version is also in the file listing.

**2. Save it back:**

```bash
nb -X PUT --data-binary @model.py -H 'If-Match: "9f86d081884c7d65…"' "$NBSANDBOX_URL/v1/spaces/$SPACE/files/src/model.py"
```

| Answer | Meaning | What to do |
|---|---|---|
| `200` | Saved. The body is the file with its new `version`. | Use the new version for the next save. |
| `412 version_mismatch` | Someone changed the file since your version. `current_version` names the version now there (`""` if the file was deleted). | Reload and redo your edit, save under another name, or overwrite deliberately by sending `If-Match: "<current_version>"`. |
| `428 version_required` | The file exists and you sent no `If-Match`. | Get the version first. |

**Create a new file:** `PUT` with `If-None-Match: *` creates it only if it doesn't exist (`201`); if it does, `412`. A `PUT` with neither header creates the file when it doesn't exist.

Saves have the same limits as uploads: size, quota, and nbformat 4 for notebooks. A run works on a copy of the space taken when it starts, so save before you start the run.

**Runs that change files.** A run that can write the space (the default) works on its own copy. When it ends, whatever the outcome, its changes are written back, each checked against the version the run started from:
- a file nobody else touched gets the run's version;
- a file you saved while the run worked keeps **your** version, and the run's version is kept beside it as `name.conflict-<first 8 characters of the run id>.ext`;
- a file the run deleted but you changed meanwhile is not deleted;
- if the changes would take the space over its quota, none of them are stored.

The run's log ends with a line for each of these cases, so nothing is lost silently. Changes appear in the space when the run finishes, not while it runs; links and special files the run creates are not stored.

## 4. Organise files

| Task | Request | Notes |
|---|---|---|
| New folder | `POST …/folders` `{"path": "data/2026"}` | Creates missing parents. `409` if something is there. |
| Rename or move a file or folder | `PATCH …/files/{path}` `{"path": "new/path"}` | `409` if the new path exists. Add `If-Match` to move a file only if it is still that version. |
| Delete a file | `DELETE …/files/{path}` | `204`. |
| Delete a folder | `DELETE …/files/{path}` | An empty folder only; add `?recursive=true` for a folder and everything in it. `409` if not empty without it. |
| Download | `GET …/files/{path}` | Always sent as an attachment. `If-None-Match` with the version gives `304` when it hasn't changed. |

## 5. Change a space

`PATCH /v1/spaces/$SPACE` (owners) takes `name`, `expires_after` or both:

```bash
nb -X PATCH -H 'Content-Type: application/json' -d '{"expires_after": "720h"}' "$NBSANDBOX_URL/v1/spaces/$SPACE"
nb -X PATCH -H 'Content-Type: application/json' -d '{"expires_after": null}' "$NBSANDBOX_URL/v1/spaces/$SPACE"   # never expires
```

| Answer | Meaning |
|---|---|
| `200` | Changed: the space as it is now. A new expiry counts from now. |
| `400 bad_request` | Neither field given; a name too long; `expires_after` not a duration, under 1 hour or over `spaces.max_expiry`; or `null`/`0` while the operator sets `spaces.default_expiry` (every space must expire then). |
| `403 forbidden` | Your role in the space is below `owner`. |
| `404` | No such space, or you have no role in it. |

`DELETE /v1/spaces/$SPACE` (owners) deletes the space with everything in it (`204`); `409` while a run is queued or running in it. Its open sessions are ended first.

## 10. Share a space

An owner of the space grants other callers (users or apps, by caller ID) a role: `read`, `write` or `owner`. Each member reads data with their own connections under the space's names. The guide is [use/sharing.md](../use/sharing.md).

```bash
curl -su alice:… -X PUT "$URL/v1/spaces/$SPACE/members/bob" -H 'Content-Type: application/json' -d '{"role": "write"}'
curl -su bob:… "$URL/v1/spaces"                       # alice's space too, "role": "write", "owner": "alice"
curl -su bob:… "$URL/v1/spaces/$SPACE/members"
```

- Every member sees every run in the space; each run's `owner` is who started it (`?owner=` lists one caller's).
- `DELETE …/members/{principal}` revokes (owners), or leaves (anyone, for themselves); `POST …/transfer` hands the space over to another owner (one by a grant of their own).
- A principal can be a group, `group:<provider>:<name>`, URL-encoded in the path (`group:kc:%2Feng`): its members have the role, and a caller's role is the highest of their own and their groups' ([use/sharing.md](../use/sharing.md#groups)).

---

The API guide: [The HTTP API](overview.md) · **Spaces and files** · [Runs](runs.md) · [Schedules](schedules.md) · [Sessions and connections](sessions-and-connections.md) · [Errors and retries](errors.md) · [gRPC](grpc.md)
