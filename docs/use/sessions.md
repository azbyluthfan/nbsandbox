[Docs](../README.md) › [Use](README.md) › Interactive sessions

# Interactive sessions

A **session** is one notebook's live kernel. Run a cell, see its output, keep the variables, run the next cell, as in Jupyter, with nbsandbox's isolation. Completion and docs come from the real objects: `df.` lists a DataFrame's columns, `df["` its column names, `d["` a dict's keys.

A run executes a whole notebook once, in a fresh container, and returns its result to a caller. A session is for working on a notebook: the kernel stays until you end the session, or until nobody has used it for a while.

Opening a session, read-only included, needs `write` in the space; a member with `read` can't open one. What a deployment needs for them is in [Operating sessions](../operate/sessions.md).

## Files: read-write and read-only

The kernel sees the space's files at `/space` (its working directory), as a run does.

- **Read-write session (the default):**
  - What the kernel writes in `/space` is written to the space: when you **Save files**, every 5 minutes, and when the session ends.
  - While it is open, the session holds the space's write lock, as a writing run does: no writing run starts in the space (`409`). Read-only runs (function calls, runs marked read-only) still can.
  - A file changed in the space meanwhile (saved in the editor, uploaded) keeps that change. The session's version is kept beside it, as for a run.
- **Read-only session:** `/space` can't be written. You get one when you ask for it (`"mode": "read-only"`), or when something else writes the space: a writing run, or another read-write session (another notebook's, or another member's). The bar shows the mode.
- **In a shared space** ([sharing.md](sharing.md)), sessions are their opener's: two members opening the same notebook each get their own kernel. Owners see who has one open and can end it, not attach to it.

The editor saves the notebook file itself through the API, as before. A session doesn't need it saved: it runs the cells you send it.

## Notebooks written for runs

Notebooks that use `nbsandbox.parameters()`, `nbsandbox.output()`, `emit()` and `progress()` work in a session too:
- `parameters()` returns `{}`; the cell tagged `parameters` holds the defaults.
- `output()`, `emit()` and `progress()` also print what a run would return, under the cell.
- `NBSANDBOX_OUTPUT_DIR` is a scratch folder in `/tmp`: nothing in it is kept.

## What a session can't do

- **No network:** like a run, a session has no network at all.
- **No `input()`:** the kernel can't ask you for input; `input()` raises `StdinNotImplementedError`.
- **No widgets** (ipywidgets) and no interactive JavaScript outputs: their outputs show as text.
- **Packages:** the space's [package set](packages.md) is there, built from `requirements.txt` when the session starts. After changing `requirements.txt`, end the session and start a new one.

## Reading connections

A session reads its space's connections like a run ([connect/use.md](../connect/use.md#in-an-interactive-session)): `nbsandbox.sql("SELECT … FROM crm.orders")` in a cell. Open it with `"environment"` to choose dev or prod (the space's default otherwise); its fetcher lives as long as the session.

## Limits

| | Default | Setting |
|---|---|---|
| A session ends after it has been **idle**: no cell running **and** nobody connected, for this long (Colab's rule) | 30 min | `sessions.idle` |
| A session ends in any case, this long after it started | 8 h | `sessions.max` |
| Open sessions per user | 2 | `sessions.per_user` |
| Sessions a worker holds, beside `runs.concurrency` | 4 | `sessions.per_worker` |
| One output larger than this is replaced by a notice | 2 MiB | `sessions.max_message` |

A session has a run's resource limits (`limits:` in `settings.yaml`, the default size's when there are [sizes](../operate/capacity.md#run-sizes)): memory, CPUs, processes, `/tmp`. A cell that uses more memory than the limit kills the kernel. Where only the kernel is killed, the session starts a new one (its variables are gone) and goes on: Docker with runc, and Kubernetes with gVisor (which enforces the limit inside its sandbox). Where the whole container is killed, the session ends, saying why, its files written back, and you start a new one: Kubernetes with the default runtime (the kubelet's `memory.oom.group`), and Docker with gVisor (runsc), where the host kills the sandbox that holds the notebook's memory. A long cell is never cut off by the idle rule; `sessions.max` still applies. The run time limit (`limits.timeout`) applies to runs, not to cells.

## Usage

A session's worker samples it as it does a run: memory and CPU every 5 seconds on Docker, every 15 on Kubernetes (every minute after its first hour). Its opener, and the space's owners, can read it:

- **`GET /v1/spaces/{id}/sessions/{session_id}/usage`**: its samples and their sum, CPU seconds and peak memory (gRPC `GetSessionUsage`).
- **`GET /v1/spaces/{id}/sessions?status=ended`**: the space's ended sessions, in the order they ended, each with its usage, and a `next_cursor` to pass as `ended_after` next time, so a backend that bills or meters sessions collects each once (gRPC `ListSessions` with `status: ended`). Ended sessions are kept for `sessions.retention` (7 days): collect well within it.

## In the web UI

Open a notebook. The bar above it says **No session**:

1. **Start session** (or just run a cell): a kernel starts in about two seconds. The bar shows its state: **Idle**, **Running**, **Restarting**.
2. **Run cells:**
   - each code cell's ▶ button;
   - **Shift-Enter** runs the cell and moves to the next one, adding a new cell at the end;
   - **Ctrl-Enter** (or **⌘-Enter**) runs the cell and stays on it;
   - **Run all** runs every code cell in order and stops at the first error.
3. **Outputs** appear as the cell produces them:
   - text, errors and tracebacks;
   - images (matplotlib's charts) inline;
   - HTML, such as pandas tables, in a sandboxed frame.

   Editing a cell keeps its output until it runs again, as in Jupyter. **Save** stores the outputs in the notebook, at most 1 MiB per cell.
4. **Completion** as you type comes from the kernel when it answers within 300 ms, merged with the editor's own index of the runner image's packages. While a cell runs, the kernel can't answer, and the editor's index still does. The highlighted suggestion shows its docs; hovering over a name shows them too. After `(`, a line under the cell shows the call's signature.
5. **Variables** (in the bar) lists the kernel's variables: name, type, shape or length, a DataFrame's columns, and the start of each value. It refreshes after every cell, with a silent request that doesn't count as a cell run.
6. **Interrupt** stops the running cell (`KeyboardInterrupt`). **Restart** starts a new kernel: the variables are gone, the files stay.
7. **End session** stops the kernel. You don't have to: leaving the page keeps the session (reopen the notebook to rejoin it), and an unused session ends by itself ([limits](#limits)).

## With the API

```bash
# Open (or get) the notebook's session.
curl -su alice:… -X POST "$URL/v1/spaces/$SPACE/sessions" -H 'Content-Type: application/json' -d '{"notebook": "analysis.ipynb"}'
```

Then open the WebSocket `GET /v1/spaces/{id}/sessions/{session_id}/channel` and exchange Jupyter messages, one JSON object per text message. [sessions.md](sessions.md#a-session-step-by-step) describes the protocol; the OpenAPI spec lists every endpoint. gRPC has the same as `SessionService` (the channel is a bidirectional stream). Opening, using and ending a session needs the `nbsandbox.sessions` scope (`nbsandbox.runs` allowed it before 0.6). It's a scope of its own, so a token can open sessions without being able to start runs.

AI agents get sessions as MCP tools (`open_session`, `run_cell`, `run_command`, `complete_code`, `end_session`), with the files each cell or command leaves in its `OUTPUT_DIR` returned with its result: [../reference/mcp.md](../reference/mcp.md#tools).

### A session step by step

A **session** is one notebook's live kernel, with a run's isolation (no network, the run limits, the space's files and package set). Run a cell, see its output, keep the variables, run the next; completion and docs come from the real objects (`df.` lists a DataFrame's columns). The web editor uses it; any client can ([use/sessions.md](sessions.md)).

```bash
# Open the notebook's session (or get its open one): 201, "starting", then "ready".
curl -su alice:… -X POST "$URL/v1/spaces/$SPACE/sessions" -H 'Content-Type: application/json' \
  -d '{"notebook": "analysis.ipynb"}'
# {"id": "c0de…", "notebook": "analysis.ipynb", "mode": "read-write", "status": "starting", …}
```

Then open the WebSocket `GET …/sessions/{session_id}/channel` and exchange **Jupyter messages**, one JSON object per text message, as Jupyter's own kernel WebSocket does:

```json
{"channel": "shell", "header": {"msg_id": "1", "msg_type": "execute_request"}, "content": {"code": "df = load()\ndf.head()"}}
```

- **Allowed:** `execute_request`, `complete_request`, `inspect_request`, `is_complete_request`, `kernel_info_request` (channel `shell`) and `interrupt_request` (channel `control`). The kernel's answers come back with their `parent_header`, and its outputs on `iopub` (`stream`, `display_data`, `execute_result`, `error`, `status`, …).
- **Refused:** anything else (`input()`, widgets, history): `{"channel": "bridge", "content": {"refused": true, "error": "…"}}`.
- **nbsandbox's own messages** are on the `bridge` channel. The first is the session's state (`"status": "attached"`, `"kernel": "idle"`); notices (file write-backs) carry `notice`; when the session ends, `"status": "ended"` with the reason, then the WebSocket closes.
- **Several connections** to one session see the same messages: tell your answers apart by `parent_header.msg_id`.
- **From a browser,** only this site's pages can open it (another site's `Origin` is refused).

| | |
|---|---|
| `POST …/sessions/{session_id}/interrupt` | stop the running cell (`KeyboardInterrupt`) |
| `POST …/sessions/{session_id}/restart` | a new kernel: the variables are gone, the files stay |
| `POST …/sessions/{session_id}/sync` | write a read-write session's file changes to the space now (also every 5 minutes, and at the end) |
| `DELETE …/sessions/{session_id}` | end it |

**Read-write and read-only.** A read-write session (the default) holds the space's write lock, like a writing run: no writing run starts while it's open (`409`), and what the kernel writes in `/space` is written back. While something else writes the space, a new session is read-only instead (`mode` says which). A session **ends by itself** after 30 minutes with no cell running and nobody connected, or 8 hours after it started. Open it with `"environment"` to read the space's connections in that environment ([connect/use.md](../connect/use.md#in-an-interactive-session)), and `"connection_credentials"` for names whose connection takes a credential per run; replace one while it is open with `PUT …/sessions/{session_id}/credentials/{name}` (Kubernetes; [connect/per-run-credentials.md](../connect/per-run-credentials.md)).
