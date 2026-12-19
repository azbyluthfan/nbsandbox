# Roadmap

Where nbsandbox is going. Items are roughly in priority order within each section; none has a date yet. Comment on or open an issue if one matters to you.

## Released in v0.1.0

The first release covers what was planned as v0.1 to v0.4, plus scaling out and Kubernetes. The [CHANGELOG](CHANGELOG.md) has the details:
- **Runs:** spaces, runs with parameters, live logs, results with artifacts and resource usage.
- **Functions:** notebooks published as versioned functions with JSON contracts, called with JSON, with streamed output.
- **Storage and scaling:** PostgreSQL and object storage (S3-compatible, Azure Blob) in every mode; API and worker roles, so one binary runs on a laptop or on many machines ([deploy/scaling.md](docs/deploy/scaling.md)).
- **Backends:**
  - **Docker**, with `runc` or gVisor ([isolation/gvisor.md](docs/isolation/gvisor.md));
  - **Kubernetes**, with a deny-all NetworkPolicy checked by a probe Pod and an optional sandbox RuntimeClass, plus a Helm chart and a Terraform example for AKS ([deploy/kubernetes.md](docs/deploy/kubernetes.md)).
- **Authentication:** OpenID Connect bearer tokens with scopes per endpoint, per-owner quotas, admin endpoints, and the calling app recorded on runs ([auth/overview.md](docs/auth/overview.md)).
- **Local web editor:** completion and documentation from the runner image's packages.
- **Isolation reports** for Docker, Linux with `runc` and gVisor, and Kubernetes with both runtimes.

## Released in v0.1.1

A patch release with two fixes (Kubernetes runs copied their files slowly; Go 1.27.4 for a `net/http` vulnerability) and these additions:

- **Check your deployment:** `nbsandbox-report check` produces the isolation report for any running deployment, Docker or Kubernetes ([deploy/check-deployment.md](docs/deploy/check-deployment.md)). Kubernetes 1.34 to 1.37 are supported, the ends tested weekly.
- **MCP server for AI agents** (`nbsandbox-mcp`): agents write, run and read notebooks as their user ([docs/reference/mcp.md](docs/reference/mcp.md)).
- **Keycloak, end to end:** user tokens, scopes, audience and token exchange against a real Keycloak, weekly ([auth/identity-providers.md](docs/auth/identity-providers.md#keycloak)).

## Released in v0.1.2

A patch release with two fixes (tornado 6.6.1 in the runner image; gVisor installs again on the local Kubernetes cluster) and:

- **Faster results:** rendering `output.html` takes about 0.1 s instead of 1 s, so a small call on Docker takes 2.5 s instead of 2.9 s ([perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md#starting-a-run)).
- **The reference reports at production sizes:** the weekly CI run tests Linux with Docker Engine (runc and gVisor, default 2 GiB per run) and Kubernetes 1.37 (runc and gVisor); the reports in `docs/isolation/` are rendered from a passing run by a person and reviewed like any change ([project/releasing.md](docs/project/releasing.md)).

## Released in v0.2.0

Security and operations for real deployments, and a space's own packages. The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **Token revocation and login rate limiting:** introspection (RFC 7662) for tokens revoked at the provider, and a limit on failed basic-auth sign-ins per username and per client address ([auth/limits.md](docs/auth/limits.md#revoked-tokens)).
- **Custom packages per space (Docker):** a space's `requirements.txt` is built once into a package set its runs import; runs keep no network; published functions keep their exact versions ([use/packages.md](docs/use/packages.md)). Kubernetes is next.
- **Audit log and admin operations:** who did what, when and from where, for every change, download and administrative operation; administrators list and stop any run, and drain the workers before maintenance ([operate/audit-log.md](docs/operate/audit-log.md)).
- **Web UI login:** the editor is usable beyond one's own machine. Users sign in with the identity provider (or `users.yaml`) and are the same caller as through the API; server-side sessions; served at the domain's root by Caddy or the Ingress ([auth/web-ui-sign-in.md](docs/auth/web-ui-sign-in.md)).

## Released in v0.2.1

A patch release: the runner images published on GHCR up to 0.2.0 had a broken manifest label, so nbsandboxd's Docker backend refused them; 0.2.1 fixes the release workflow and checks the published label. A weekly job now deploys the newest release from its published images, as [deploy/docker.md](docs/deploy/docker.md) does, and runs notebooks through it (`scripts/check-published.sh`).

## Released in v0.3.0

Interactive mode. The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **Interactive sessions:** a notebook's live kernel with a run's isolation (no network, the run limits, the runtime, the space's packages). Run cells one by one and keep the variables, as in Jupyter, on Docker, Kubernetes and clusters ([use/sessions.md](docs/use/sessions.md)).
- **In the editor:** a session bar (run all, interrupt, restart, save files, end), outputs with tables and charts, completion, signatures and docs from the live kernel (`df.` lists the columns), and a variables panel.
- **Through the API and for agents:** REST, a WebSocket of Jupyter messages, gRPC's `SessionService` ([docs/reference/http-api.md](docs/reference/http-api.md)), and MCP tools to open a session, run cells and read their output ([docs/reference/mcp.md](docs/reference/mcp.md)).
- **Checked like runs:** sessions are in the isolation reports, `nbsandbox-report check`, the soak, and the weekly check of the published release.

## Released in v0.4.0

Data outside nbsandbox, the first phase of [docs/design/data-access.md](docs/design/data-access.md), and a view of the compute. The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **Notebooks read the user's data where it lives,** without copying it in and without secrets in notebook code: `nbsandbox.sql("SELECT … FROM crm.orders")` returns a DataFrame, `nbsandbox.stream(…)` Arrow batches. PostgreSQL, MySQL, SQL Server, and CSV and Parquet in S3-compatible storage, joined in one query if need be ([connect/overview.md](docs/connect/overview.md)).
- **Connections** are defined once per user and named per space, with environments (dev, prod); runs, interactive sessions and published functions pick one. Through the API, gRPC, MCP and the web UI.
- **Credentials** in Kubernetes Secrets (mounted into the fetcher), Vault or OpenBao (the fetcher logs in itself), or a built-in store for development; nbsandboxd never reads them when a run starts.
- **Each reading run gets a fetcher** (DuckDB, Arrow Flight) on a network of the run's own, locked to one `SELECT` on the run's sources, reaching them only through nbsandbox's egress gateway with a token for exactly their endpoints. On Docker and Kubernetes; the isolation report has a Connections section.
- **The compute view:** the workers and how busy each is (`GET /v1/workers`, the web UI's Compute page), and each run's memory, CPU and disk writes over its life, charted on its page (Docker's stats API; Kubernetes' metrics API, with metrics-server).
- **Fixed:** interactive sessions now survive a Kubernetes rolling upgrade (another worker takes them over), and signing in to the web UI with a password works in browsers.
- **Checked:** upgrades from 0.3.0 with Compose and with Helm, in the weekly run.

## Released in v0.5.0

The second phase of reading data where it lives, and shared spaces. The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **HTTP APIs in notebooks:** a notebook's own code calls the user's APIs (JSON, uploads, streaming SSE) with any HTTP client, through its run's fetcher, which adds the credential (a header token, basic auth, or OAuth 2.0 client credentials): the secret never enters the run ([connect/http-apis.md](docs/connect/http-apis.md)).
- **Shared spaces:** a space's creator grants others `read`, `write` or `owner` by caller ID; every member sees the space's runs, and each reads data with their own connections under the names the space's owners declare, functions included ([use/sharing.md](docs/use/sharing.md)).
- **Checked:** the isolation report's new rows for both, the soak with a second member, and the upgrade from 0.4.0 turning existing bindings into declarations.

## Released in v0.6.0

For a backend that runs notebooks on its users' behalf: it creates its users' spaces, starts runs with its own identity, and opens sessions with its users' tokens ([docs/design/v0.6.md](docs/design/v0.6.md)). The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **A user's credential for one run:** an `http` connection can take its credential per run or session (a user's short-lived token): sealed until the run ends, never in the run; a run whose credential would expire before its time limit fails before any code runs; an open session's credential can be replaced on Kubernetes ([connect/per-run-credentials.md](docs/connect/per-run-credentials.md)).
- **The operator's connections:** defined once in settings, URL pinned, no stored secret; spaces declare a name as one.
- **Run limits:** runs queued or running per space creator, and function calls per caller, refused with `429` over them ([auth/limits.md](docs/auth/limits.md#quotas-per-owner)).
- **A scope for sessions:** `nbsandbox.sessions`, apart from `nbsandbox.runs` (a breaking change).
- **Creating spaces for automation:** an `Idempotency-Key`, and members granted in the same call.
- **Usage for sessions:** CPU seconds and peak memory, and a list of ended sessions to collect ([use/sessions.md](docs/use/sessions.md#usage)).
- **A fetcher for HTTP APIs only:** no DuckDB or Arrow Flight, limits of its own (128 MiB, 0.25 CPU by default, measured).
- **Run sizes:** chosen per run from an operator's list, each allowed by a scope ([operate/capacity.md](docs/operate/capacity.md#run-sizes)).
- **Custom packages on Kubernetes:** builds through the egress gateway, sets copied into each Pod ([use/packages.md](docs/use/packages.md#on-kubernetes)).

## Released in v0.7.0

For agents and the jobs around them: notebooks and scripts on a schedule, tools shaped for agents, documents built in a run, results written back to the user's sources, and spaces that clean themselves up. The [CHANGELOG](CHANGELOG.md) has the details and upgrade notes:

- **Scheduled runs:** a notebook or a published function runs on a cron schedule, as the user who made it, with each fire recorded ([use/schedules.md](docs/use/schedules.md)).
- **Editing files in place, for agents:** MCP `edit_file` replaces one exact piece of text (refused unless it occurs once), or a notebook's cell by its index, and returns a small diff; `read_file` takes a line range ([docs/reference/mcp.md](docs/reference/mcp.md#tools)).
- **Files a cell writes come back with its result:** each `run_cell` and `run_command` gets a fresh `OUTPUT_DIR` in the session's `/tmp`; every file left there comes back embedded, up to a budget shared by all of them (`-max-embed`), and the rest are described and stay in the session's `/tmp` ([docs/reference/mcp.md](docs/reference/mcp.md#files-a-cell-or-a-command-writes)).
- **Limits in the tools' own descriptions:** `run_notebook`, `open_session`, `run_cell` and `run_command` state the memory, CPUs, `/tmp`, time, the wait and that there is no network; a call that outlives its wait comes back as a result with a status, not an error.
- **Shell commands for agents:** MCP `run_command` runs a command in a session's container and returns its exit code, stdout, stderr and the files it left in its output folder: nothing a cell can't already do.
- **Python scripts as runs and functions:** a `.py` file runs, publishes as a function and is scheduled wherever a notebook can; nbsandbox runs it as a notebook it builds around it, so a failure names the script's line ([use/runs.md](docs/use/runs.md#python-scripts)).
- **Document libraries in the runner image:** python-pptx, python-docx, openpyxl, xlsxwriter, reportlab, pypdf and seaborn ([use/results.md](docs/use/results.md#building-documents)).
- **Binary files back to agents:** MCP `read_file` and `read_artifact` return a binary file embedded up to `-max-embed` (10 MiB by default); above it, a link to its API URL, which needs the caller's own credentials ([docs/reference/mcp.md](docs/reference/mcp.md#binary-files)).
- **Expiring spaces:** a space created with `expires_after` is deleted once it has gone unused that long, never while in use or while a schedule or a published function keeps it; for apps that make one space per conversation ([use/agent-apps.md](docs/use/agent-apps.md)). MCP gains `delete_space`.
- **Writes to external sources:** a connection's owner makes a database or object storage connection writable, with its targets; a notebook appends rows to a listed table or writes a Parquet or CSV file under a listed folder, through its run's fetcher, recorded on the run and in the audit log ([connect/writes.md](docs/connect/writes.md)).
- **Fonts and previews:** Noto fonts in the runner image, so text beyond Latin doesn't render as boxes; images, PDFs, workbooks and decks preview in the web UI ([use/web-ui.md](docs/use/web-ui.md)).

## Built, not yet released (v0.8.0)

For teams: the software and data a team needs, and access that follows the team.

- **Bring your own image:** the operator lists more runner images, built `FROM` the runner image and pinned by digest; a space chooses one, and functions keep the digest they were published with ([use/images.md](docs/use/images.md), [operate/images.md](docs/operate/images.md)).
- **Groups in shared spaces:** owners grant a role to an identity provider's group (or a users.yaml group), so a team's members get access as they join it ([auth/groups.md](docs/auth/groups.md)).
- **Keyed appends and upserts:** a retried run writes its rows once, and runs can update rows on a key ([connect/writes.md](docs/connect/writes.md)).
- **Creating tables:** a run creates a table from a DataFrame's columns in the schemas a connection allows, never dropping or altering one ([connect/writes.md](docs/connect/writes.md)).
- **Docs as a tree:** architecture and design decisions, one page per task with the web UI and the API, and a reference section ([docs/README.md](docs/README.md)).

## Next
- **Authentication against Entra ID, end to end.** Keycloak is tested end to end (tokens, scopes, audience, token exchange); Entra ID is unit-tested against a local issuer and documented, and needs the same end-to-end test with a real tenant.
- **Sandboxes on real clusters.** Run the suite under GKE Sandbox (gVisor) and AKS Pod Sandboxing (Kata), and add a GKE Terraform example beside the AKS one. `nbsandbox-report check` makes each one a deploy, a check and a teardown.

## Later

| Item | What it adds | Where it lands |
|---|---|---|
| Rendered Markdown and HTML previews | The web UI renders a space's or a run's Markdown (with Mermaid diagrams) and HTML instead of showing their text: the common formats agents write reports in. HTML in an iframe sandboxed without same-origin access, as notebook outputs already are, so a file's scripts can't act as the viewer | web UI |
| Interactive charts in the runner image | Plotly or Altair (Vega-Lite) beside matplotlib, with static export (kaleido or vl-convert), so the same chart is a live view in a preview and an image in a PDF or deck. A chart as a spec is small and easy for an agent to change | runner image, web UI |
| Views in the agent's chat (MCP Apps) | `nbsandbox-mcp` returns a run's HTML artifact or chart as an MCP Apps view (a `ui://` resource, `text/html;profile=mcp-app`, stable since 2026-01-26), so hosts that support it (Claude, ChatGPT) show it live in the conversation rather than as a file. Needs a short design first: which outputs become views, what a view may call back, its content security policy | MCP |
| More writes to external sources | What writes still leave out: Iceberg writes ([plan](docs/design/writes.md)) | fetcher, runs |
| Other notebook languages | R first, then Julia if asked for. One runner image per language, chosen from the notebook's kernel against an allow-list (smaller and patched separately, rather than one image with every language): the language's kernel, parameter injection (papermill supports R and Julia), a `nbsandbox.output()` equivalent writing the same status file, its package list for the missing-import check, and editor highlighting. Until then, non-Python notebooks are refused | runner images, runs, web UI |
| A documents image, as an example | Converting PowerPoint and Word files to PDF (LibreOffice) and rendering HTML and CSS to PDF (WeasyPrint): system software pip can't install, too large for the default image. Published as an example built `FROM` the runner image on top of bring your own image, not as a second image nbsandbox maintains to the default image's standard: a team that wants it builds and patches its own copy. Waits for bring your own image | examples, runner images |
| Injected credentials | A connection's raw credential given to the notebook's own code, for clients that need it themselves (an SDK that signs requests or runs its own OAuth flow, a database driver in the notebook), redacted from logs, outputs and results, with the run's network open to that endpoint only, through the gateway ([plan](docs/design/data-access.md#two-modes-mediated-and-injected)). Waits for a client that needs it | runs, runner image, gateway |
| Fast starts (under 1 s) | A small call takes about 2.5 s, which suits batch work and most function calls. What remains is CPU work on the run's one CPU (the Jupyter client libraries and the kernel's imports, about 0.6 s each; [perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md#starting-a-run)): starting the kernel earlier doesn't help on one CPU, so going under 1 s takes **a pool of single-use pre-started containers** per published function version (created and kernel started ahead of time, used once, then removed), and later restoring a booted kernel from a snapshot (gVisor checkpoint/restore, Firecracker snapshots). Waits for a caller that needs it | isolation, runs, runner image |
| Deeper lint in the editor | ruff (as WebAssembly, in the browser): undefined names, unused imports, common mistakes across all cells | web UI |
| Iceberg | Iceberg tables and their catalogs, read like the other sources | fetcher |
| Distributed runs | One run over several machines: an orchestrator and workers on the run's private network, each reading its share of the data; DuckDB per worker first, a distributed engine (DataFusion with Ballista, or Daft on Ray) when a workload needs one ([plan](docs/design/data-access.md#distributed-mode)) | isolation, runs, Helm |
| Filesystem quotas | Quotas enforced by the filesystem, not just checked every few seconds | host setup, spaces |
| Firecracker backend | Same `Backend` interface; must pass `internal/isolation/backendtest` | isolation |

## Won't do

| Item | Why not |
|---|---|
| Completion webhooks | The status streams (`GET .../runs/{id}/events` and `GET .../events`) and long-polling (`?wait=`) already tell a caller when a run finishes, without nbsandbox having to call out to other systems. Webhooks would also need outbound network access from nbsandboxd, request signing, retries and a delivery log. |

## Good first issues

Look for the `good first issue` label. Typical ones:
- web UI polish;
- more workload notebooks for the integration tests;
- documentation fixes found while following [docs/deploy/docker.md](docs/deploy/docker.md) or the [tour](docs/start/tour.md).
