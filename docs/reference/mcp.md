[Docs](../README.md) › [Call it from code](../api/README.md) › MCP for AI agents

# MCP: nbsandbox for AI agents

`nbsandbox-mcp` is a [Model Context Protocol](https://modelcontextprotocol.io) server. With it, an AI agent (Claude Code, Claude Desktop, an IDE assistant, your own agent) can write a notebook into a space, run it in the sandbox and read the result: an agent gets somewhere safe to run the Python it writes, with no network and fixed limits, and every run is kept with its log, outputs and artifacts like any other.

It's a thin layer over the [REST API](http-api.md): every tool is one or two API calls, made **as the agent's user**. It holds no data and grants nothing; nbsandbox checks every call as usual.

## Tools

| Tool | What it does |
|---|---|
| `nbsandbox_runtime` | Python version, installed packages and per-run limits; it names the libraries for building decks, Word documents, workbooks and PDFs, to write to the artifacts folder ([use/results.md](../use/results.md#building-documents)) (runs have no network: a package not listed can't be installed in a run; with custom packages on, the space's `requirements.txt` adds packages: [use/packages.md](../use/packages.md)) |
| `list_images` | the runner images a space can use: `default` and the operator's others, each with whether the caller may use it and whether it is ready ([use/images.md](../use/images.md)) |
| `list_spaces`, `create_space` | the user's spaces, and those shared with them (with their role, expiry and image); `create_space` takes `expires_after` (`"24h"`), so a space made for one conversation is deleted once it has gone unused that long ([use/spaces-and-files.md](../use/spaces-and-files.md#expiry)), and `image`, a name from `list_images` |
| `delete_space` | delete a space with everything in it (owners); refused while a run is queued or running in it |
| `list_files`, `read_file`, `write_file` | the space's files. `read_file` returns a text file (up to 64 KiB; `start_line` and `end_line` for a part of it) with a note saying which lines of how many and the file's version, and a binary file as content ([files](#binary-files)). `write_file` writes text (a notebook as nbformat 4 JSON, a CSV), creating folders |
| `edit_file` | change one piece of a text file in place: `old_text` becomes `new_text`, refused unless `old_text` occurs exactly once (the answer says how often it does). In a notebook, `cell` (its index, from 0) with `new_source` replaces that cell's source, or with `old_text` and `new_text` edits within it; the rest of the notebook stays byte for byte. Written only if nobody changed the file since it was read (a conditional write, `If-Match`); returns a unified diff |
| `run_notebook` | run a notebook, or a Python script (`.py`: [use/runs.md](../use/runs.md#python-scripts)), with parameters (optionally `read_only`, and in a space `environment` whose connections it reads: [connect/overview.md](../connect/overview.md)) and wait for its result, up to `wait_seconds` (default 120, at most 600); a run still going then is returned with `finished: false`, not as an error |
| `get_run_result`, `get_run`, `list_runs` | keep waiting for a result; a run's details; the space's runs |
| `get_run_log` | the end of a run's log (up to 64 KiB) |
| `cancel_run` | stop a run; its partial output is kept |
| `list_artifacts`, `read_artifact` | the files a run wrote to its artifacts folder: text ones as text (up to 64 KiB), binary ones as content ([files](#binary-files)) |
| `list_functions`, `get_function`, `invoke_function` | published functions: their contracts, and calls with parameters (and an `environment`) |
| `list_schedules`, `list_schedule_fires` | the space's schedules (what each runs, when, whether it is paused and why, its next fire times) and a schedule's fires (started with their run, skipped or refused with the reason) ([use/schedules.md](../use/schedules.md)). Read-only: schedules are made in the API or the web UI |
| `open_session`, `list_sessions` | a notebook's live kernel, an **interactive session** ([use/sessions.md](../use/sessions.md)), optionally `read_only` and in an `environment`; the space's open sessions |
| `run_cell` | run code in a session and return what it printed, its result, the error with its traceback, charts as images (at most 4 a cell), and the files it left in its `OUTPUT_DIR` ([files](#files-a-cell-or-a-command-writes)); variables stay for the next cell. Waits up to `wait_seconds` (default 120, at most 600); a longer cell goes on in the session and is returned with `status: running`, not as an error |
| `run_command` | run a shell command (bash) in a session's container, in `/space`, and return its exit code, the end of its stdout and stderr (32 KiB of each), and the files it left in its `OUTPUT_DIR`. The same wait as `run_cell`; a command still running goes on, but its output isn't returned, so send a long command's output to a file |
| `complete_code` | completions from the session's live objects (a DataFrame's columns after `df["`) |
| `interrupt_session`, `end_session` | stop the running cell; end the session (its kernel stops; a read-write session's files are written to the space first) |

Tools are marked read-only, or as making changes (`write_file`, `edit_file`, `cancel_run`, `end_session` and `delete_space` as destructive), so clients can ask before the ones that change things. Long texts are cut with a note saying how much was left out.

### Limits in the tools' descriptions

`run_notebook`, `open_session`, `run_cell` and `run_command` state the limits in their own descriptions: memory, CPUs, `/tmp` space, a run's time limit, the wait, and that there is no network, so an agent plans around them without calling `nbsandbox_runtime` first. They are read from `GET /v1/runtime` (the default size's): over stdio when the server starts, over HTTP on the first call (the server has no credentials of its own; until then the descriptions point to `nbsandbox_runtime`). Something still running when the wait ends is a result that says so, with how to keep waiting, not an error.

### Binary files

`read_file` and `read_artifact` return a binary file (a chart, a PDF, a `.pptx` or `.xlsx`) as MCP content: an image (PNG, JPEG, GIF, WebP) as an image the model can see, anything else as an embedded resource (its bytes, with a MIME type from its extension). A file over the server's limit (`-max-embed`, 10 MiB by default) is returned as a resource link to its API URL instead, with its size: downloading it needs the caller's own credentials (an `Authorization` header), which the link doesn't carry. Only as much of a file as could be returned is downloaded.

### Files a cell or a command writes

Each `run_cell` and `run_command` gets a fresh, empty folder named in `OUTPUT_DIR`, both a Python variable and an environment variable (so a command and its child processes see it). The files it leaves at the folder's top level come back with its result: text as embedded text, images as images, others as embedded resources, up to `-max-embed` in all; a larger one is described, with where it is. Folders inside it, and more than 100 files, are not returned.

The folder is in the session's `/tmp` (`/tmp/nbsandbox-session/out/`), not in the space: nothing in it is written back to the space's files, and it counts toward the session's `/tmp` space until the session ends. To keep a file, copy it into `/space` (a read-write session writes it back). It works through the session's kernel, with code any cell could run: a silent request (no output, no execution count, like the web UI's variables panel) makes the folder before the cell, and others list it and read its files after, in chunks that fit the session's message limit (`sessions.max_message`). Nothing changed in nbsandbox's API for it.

`run_command` runs its command the same way, as a cell that calls `subprocess.run(…, shell=True)` with the command passed as data (base64-encoded JSON), never as Python source: it gives nothing a cell can't already do (`!ls`, `subprocess`), in the same container, as the same user, with the same limits and no network.

**Runs or a session?** A run starts fresh each time and is kept with its log and result: right for a finished notebook, or for a result someone else will look at. A session keeps the kernel between tool calls, so an agent exploring data loads it once and then tries one step after another in milliseconds each; it ends when the agent calls `end_session`, or after 30 minutes idle. Each tool call connects to the session and disconnects again, so a shared (HTTP) server keeps no state either.

## Local: the agent starts it (stdio)

Get `nbsandbox-mcp` from a release archive, or build it: `go build ./cmd/nbsandbox-mcp`. It acts as one user, from the environment:

- `NBSANDBOX_URL`: nbsandbox's address (`https://…`; plain `http` only to localhost or a private address);
- `NBSANDBOX_TOKEN`: an OIDC access token, or `NBSANDBOX_USER` and `NBSANDBOX_PASSWORD` (basic auth, for the users file).

**Claude Code:**

```bash
claude mcp add nbsandbox -e NBSANDBOX_URL=https://nbsandbox.example.com -e NBSANDBOX_TOKEN="$TOKEN" -- nbsandbox-mcp
```

**Claude Desktop and other clients** (their MCP configuration file):

```json
{
  "mcpServers": {
    "nbsandbox": {
      "command": "/usr/local/bin/nbsandbox-mcp",
      "env": { "NBSANDBOX_URL": "https://nbsandbox.example.com", "NBSANDBOX_TOKEN": "…" }
    }
  }
}
```

Against the local dev stack (`make up`): `NBSANDBOX_URL=http://127.0.0.1:8080 NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=alice-dev-password`.

`-max-embed` (or `NBSANDBOX_MCP_MAX_EMBED`) sets the most file content one tool result returns: `10MiB` by default, `0` for none (files are then always linked or described). Agents pay for what a result carries, so keep it near the size of the files they need to see.

## Shared: one server for a team (HTTP)

```bash
NBSANDBOX_URL=http://nbsandbox-api:8080 nbsandbox-mcp -http 0.0.0.0:8095
```

It serves MCP's streamable HTTP transport on `/mcp` (stateless; `/healthz` for probes). It has **no credentials of its own**: each request must carry its caller's `Authorization` header (a bearer token, or basic auth), which is passed to nbsandbox unchanged, so every agent acts as its own user. Requests without one get 401. Put it behind your TLS ingress, like the API.

## Scopes

With OIDC, the agent's token needs the scopes of the tools it uses:

| Scope | For |
|---|---|
| `nbsandbox.read` | every listing and read, results and logs, `list_sessions`, `list_schedules`, `list_schedule_fires` |
| `nbsandbox.spaces.write` | `create_space`, `delete_space` |
| `nbsandbox.files.write` | `write_file`, `edit_file` |
| `nbsandbox.runs` | `run_notebook`, `cancel_run` |
| `nbsandbox.sessions` | the session tools (`open_session`, `run_cell`, `run_command`, `complete_code`, `interrupt_session`, `end_session`) |
| `nbsandbox.functions.invoke` | `invoke_function` |

A token with only `nbsandbox.read` and `nbsandbox.functions.invoke` gives an agent the published functions and nothing else: a safe way to let an agent use notebooks someone else wrote and reviewed.

## Notes

- **The sandbox applies to what the agent runs.** Notebooks, cells and commands run with the same isolation as any run: no network, the run's limits, its own copy of the space. Files a run or a read-write session writes in `/space` are written back to the space (unless `read_only`), so an agent can change a space's files through them as well as through `write_file` and `edit_file`; give it its own space.
- **An app with conversations:** give each conversation its own space, with an expiry, and delete it when the conversation closes: [use/agent-apps.md](../use/agent-apps.md).
- **gRPC:** the MCP server uses the REST API. The gRPC services offer the same operations for programs that prefer them ([overview.md](http-api.md)).
