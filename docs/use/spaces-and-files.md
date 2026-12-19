[Docs](../README.md) › [Use](README.md) › Spaces and files

# Spaces and files

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

## Spaces

A **space** is a folder for one project: notebooks, data files and run outputs. Code running in one space can't see any other space.

```bash
scripts/nbsandbox.sh spaces create sales-forecast       # → {"id":"…","name":"sales-forecast",…}
scripts/nbsandbox.sh spaces list
```

A space can hold up to 500 MiB by default (`uploads.max_space`; the Helm chart's default is 512 MiB, and 100 MiB per file), **including run outputs and published function versions**. Deleting a space deletes everything in it.

A space can be **shared**: its creator grants others `read`, `write` or `owner`, and each reads data with their own connections ([sharing.md](sharing.md)).

## Expiry

A space can **expire**: nbsandbox deletes it once it has gone unused for a set time. Use it for spaces that belong to one task or one conversation, so abandoned ones don't pile up ([agent-apps.md](agent-apps.md)).

```bash
curl -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" -H 'Content-Type: application/json' \
  -d '{"name": "chat-81f3", "expires_after": "72h"}' "$NBSANDBOX_URL/v1/spaces"
# → {"id":"…","name":"chat-81f3","expires_after":"72h","expires_at":"2026-12-19T09:00:00Z",…}
```

- **How long:** `expires_after` is a duration such as `"24h"` or `"90m"`, from 1 hour to `spaces.max_expiry` (a year by default). Without it, a space gets `spaces.default_expiry`, which is off by default: the space never expires.
- **Use keeps it:** each of these moves the expiry to now + `expires_after`: a run or function call starting or ending, a session opening or ending, a file change (upload, save, move, delete, new folder), a publish. Reading files and listing do not. The move is written at most about once a minute, so the time you see may be up to a minute (or 1% of a long expiry) behind.
- **What it shows:** the space has `expires_after` and `expires_at` (both `null` when it never expires). The web UI's space page says "Expires in … if unused", with the exact time on hover.
- **Change or remove it:** owners send `PATCH /v1/spaces/{id}` with `{"expires_after": "720h"}`, counted from now, or `{"expires_after": null}` to remove it. While the operator sets `spaces.default_expiry`, every space must have an expiry: removing it is refused.
- **What is deleted:** everything, as when an owner deletes the space: files, runs, functions, schedules, members. It can't be undone.
- **What never expires:** a space in use (a run queued or running, a session open) waits for the next check after it is done. A space with a schedule that is on, or a published function, never expires: pause or delete the schedules and delete the functions first if you want it to.
- **When:** nbsandbox checks every `runs.cleanup_every` (an hour by default), so a space may outlive its `expires_at` by up to that long.

## Files

```bash
scripts/nbsandbox.sh files upload "$ID" forecast.ipynb data.csv
curl -u "$NBSANDBOX_USER:$NBSANDBOX_PASSWORD" -F file=@q1.csv "$NBSANDBOX_URL/v1/spaces/$ID/files?folder=data"
scripts/nbsandbox.sh files list "$ID"
```

- **All or nothing:** an upload either stores every file or none.
- **Replacing:** uploading a file with an existing name replaces it.
- **Folders:** use `?folder=`. A filename itself may not contain `/` or `..`.
- **Limits:** 50 MiB per file by default (`uploads.max_file`), and at most 100 files per upload. Notebooks must be nbformat 4.
- **Python only:** runs use the Python 3 kernel. You can store any notebook, but running or publishing one whose kernel is another language (its `kernelspec` or `language_info` says R, Julia, …) is refused with `400`. A notebook that names no kernel is treated as Python.
- **Reserved names:** names starting with `.nbsandbox` are reserved.

Notebooks read files with paths relative to the space, e.g. `pd.read_csv("data/q1.csv")`. The working directory is the space.

### Editing and managing files

```bash
scripts/nbsandbox.sh files list "$ID"                          # files and folders, each file with its version
scripts/nbsandbox.sh files put "$ID" src/model.py model.py new  # create (fails if it exists)
scripts/nbsandbox.sh files put "$ID" src/model.py model.py 5b-mx2  # replace the version you have
scripts/nbsandbox.sh files move "$ID" src/model.py src/forecast.py
scripts/nbsandbox.sh files new-folder "$ID" data/2026
scripts/nbsandbox.sh files delete-folder "$ID" data/2026       # a folder and everything in it
```

- **Versions:** every file has a **version** that changes whenever the file does. You get it in the listing, and as the `ETag` header when you download the file.
- **Saving:** `PUT .../files/{path}` saves a file. Replacing one needs `If-Match` with the version you are replacing. If someone saved it since, you get `412` with the current version: reload, then save again (or save as a new file). Without `If-Match` you get `428`. `If-None-Match: *` creates a file only if it doesn't exist.
- **Rename or move:** `PATCH .../files/{path}` with `{"path": "new/place"}` renames or moves a file or folder. The target must not exist (`409`).
- **Folders:** `POST .../folders` with `{"path": "..."}` creates an empty one. `DELETE .../files/{path}` deletes a file or an empty folder; add `?recursive=true` for a folder with files in it.

## In the web UI

The first page lists your spaces and those shared with you ([tour, step 1](../start/tour.md#1-spaces)); **New space** makes one, and asks for its image when the operator offers more than one. A space's page ([step 2](../start/tour.md#2-a-space)) shows its notebooks with their last run, its files, its connections' names, schedules and members; its header says when it expires if unused and which image it runs in, with **Change** for owners ([step 21](../start/tour.md#21-a-space-on-its-own-image-deleted-when-unused)).

The file tree on the left uploads files and folders (or drop them on it), makes folders, renames, moves and deletes. Notebooks open in the editor, Markdown and HTML files rendered (**Edit** opens them in the editor), other text files in a plain editor, and images, PDFs, workbooks and decks in a preview. Saving sends the version you opened, so the editor tells you when someone changed the file meanwhile instead of overwriting it. Everything else the web UI does is in [web-ui.md](web-ui.md).

## With the API

Creating a space, uploading and editing its files, and sharing it. The examples use the `nb` helper from [Basics](../reference/http-api.md#basics).

### Set up a space and its files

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

**For automation:** `members` grants roles in the same call (`[{"principal": "bob", "role": "write"}]`), so the space never exists without them ([use/sharing.md](sharing.md)). An `Idempotency-Key` header makes a retry safe: the same key and body within `runs.idempotency_window` (24 hours) return the space the first request created, with `200`; another body with that key is `422`.

**Let it expire:** `expires_after` (`"72h"`, `"90m"`, or a number of seconds; 1 hour to `spaces.max_expiry`) has nbsandbox delete the space once it has gone unused that long. Every view of the space then has `expires_after` and `expires_at`; both are `null` for a space that never expires. Without it the space gets `spaces.default_expiry` (none by default). The guide, with what counts as use: [use/spaces-and-files.md](spaces-and-files.md#expiry).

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

**Check the runtime first (optional):** `GET /v1/runtime` lists the runner image's Python version, packages and module names, and the limits a run gets: the default size's, and the sizes a run may choose (`sizes`, `default_size`), if the operator offers them. A notebook that imports something not on the list fails with `missing_package`. If the operator offers more images, `GET /v1/images` lists them and a space picks one with `image` ([use/images.md](images.md)); `GET /v1/runtime?image=<name>` describes one.

### Edit a file without overwriting someone else's changes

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

### Organise files

| Task | Request | Notes |
|---|---|---|
| New folder | `POST …/folders` `{"path": "data/2026"}` | Creates missing parents. `409` if something is there. |
| Rename or move a file or folder | `PATCH …/files/{path}` `{"path": "new/path"}` | `409` if the new path exists. Add `If-Match` to move a file only if it is still that version. |
| Delete a file | `DELETE …/files/{path}` | `204`. |
| Delete a folder | `DELETE …/files/{path}` | An empty folder only; add `?recursive=true` for a folder and everything in it. `409` if not empty without it. |
| Download | `GET …/files/{path}` | Always sent as an attachment. `If-None-Match` with the version gives `304` when it hasn't changed. |

### Change a space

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
