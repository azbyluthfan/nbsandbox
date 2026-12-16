[Docs](../README.md) › [Use](README.md) › Spaces and files

# Spaces and files

The examples use `scripts/nbsandbox.sh`, set up as in [Using nbsandbox](README.md).

## Spaces

A **space** is a folder for one project: notebooks, data files and run outputs. Code running in one space can't see any other space.

```bash
scripts/nbsandbox.sh spaces create sales-forecast       # → {"id":"…","name":"sales-forecast",…}
scripts/nbsandbox.sh spaces list
```

A space can hold up to 500 MiB by default (`uploads.max_space`), **including run outputs and published function versions**. Deleting a space deletes everything in it.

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

---

Using nbsandbox: **Spaces and files** · [Runs](runs.md) · [Results and live logs](results.md) · [The web UI](web-ui.md)
