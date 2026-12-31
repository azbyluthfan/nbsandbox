# Changelog

All notable changes. The format follows [Keep a Changelog](https://keepachangelog.com/en/1.1.0/), and versions follow [SemVer](https://semver.org/) (see [docs/project/releasing.md](docs/project/releasing.md)).

## [Unreleased]

### Security

- **The runner image no longer has Bleach**, which has an advisory without a fixed release: [GHSA-g75f-g53v-794x](https://github.com/advisories/GHSA-g75f-g53v-794x) (moderate: slow parsing of crafted text by `linkify` with `parse_email=True`, which nbsandbox never called). Only nbconvert needed it; nbconvert 7.18.0 (from 7.17.2) uses turbohtml instead. With it go tinycss2 and webencodings: a notebook that imports `bleach`, `tinycss2` or `webencodings` needs them in the space's package set.

## [0.8.1] - 2026-12-22

### Security

- **The web UI's bundled KaTeX is 0.18.10** (from 0.16.47), for [GHSA-238p-pmpm-9mq7](https://github.com/advisories/GHSA-238p-pmpm-9mq7) (CVE-2026-103923, low). KaTeX draws math in Mermaid diagrams in Markdown previews. Using it needs another flaw that pollutes JavaScript's object prototype first, and the preview frame has no network or access to the UI's page.

### Known issue

- **Pillow 13.0.0 in the runner image has an advisory without a fixed release yet:** [GHSA-rr9w-vmjp-9cg9](https://github.com/advisories/GHSA-rr9w-vmjp-9cg9) (CVE-2026-137940, moderate). Dividing a crafted image's pixels with `ImageMath` can crash Python. In a run or session, that ends only the user's own notebook process, inside its sandbox.

### Upgrading from 0.8.0

- Nothing to change besides the version: use the 0.8.1 images and chart. No migration and no new settings. Releases before 0.8.0 don't have the KaTeX issue: they have no Mermaid.

## [0.8.0] - 2026-12-21

### Upgrading from 0.7.0

- **Database migration 29** runs at startup: a connection's `upsert_tables` (empty for every existing connection), and on a run's writes the `upsert` op, the key and the rows inserted, updated and skipped (`null` for writes made before).
- **Use this release's runner and fetcher images for keyed writes:** an older runner has no `nbsandbox.upsert`, and an older fetcher refuses `append(..., key=...)` and upserts.
- **Database migration 30** runs at startup: a table of each caller's groups as last seen (`caller_groups`), empty until callers send requests. Nothing changes until a space grants a role to a group.
- **New settings:** `auth.oidc.groups_claim` (`NBSANDBOX_OIDC_GROUPS_CLAIM`, Helm `auth.oidc.groupsClaim`; empty: groups from tokens are off) and `auth.groups_max_age` (`NBSANDBOX_AUTH_GROUPS_MAX_AGE`, Helm `auth.groupsMaxAge`; 24h). `users.yaml` entries may have `groups`; an earlier release refuses a file with them, so add them after upgrading.
- **`auth.oidc.id_prefix` can't be `group`** (group principals start with `group:`), nor `basic` with `groups_claim` set. Startup refuses such settings; a deployment with `id_prefix: group` must move its spaces to new caller IDs ([auth/admin.md](docs/auth/admin.md)).
- **Database migration 31** runs at startup: a connection's `create_schemas` (empty for every existing connection), and on a run's writes the `create_table` op and `created` (`null` for the other ops). Use this release's runner and fetcher images to create tables: an older runner has no `nbsandbox.create_table`, and an older fetcher refuses it and keeps a connection with `create_schemas` alone read-only.
- **Database migration 32** runs at startup: a space's `image` (empty for every existing space: the runner image, `default`) and what each worker knows about the catalog's images.
- **On Docker, nbsandboxd now sets a run's entrypoint itself** (`python /opt/nbsandbox/nbsandbox_runner.py`) instead of taking the image's, so an image built FROM the runner image can't change what a run starts. Runner images of this release and earlier behave the same.
- **The runner manifest has two new fields,** `contract` (the runner's interface to nbsandboxd, 1 in this release) and `runner_version` (the release the image was built from). Images built `FROM` an older runner image have neither and can't be catalog images: rebuild them from this release's. The runner image itself (`docker.image`) keeps working as before.
- **Database migration 33** runs at startup: a published function version's image (its name and digest; empty for every existing version, which keeps following the runner image).
- **On Kubernetes, run and session Pods now carry the chart's `imagePullSecrets`** (settings `kubernetes.image_pull_secrets`), for catalog images from a private registry. A Pod uses only Secrets of its own namespace: to pull catalog images with them, create each one in the runs namespace too (the kubelet skips a missing one with a warning and pulls without it).
- **The Docker socket proxy allows image pulls** (`POST /images/create`) in the Compose files: nbsandboxd pulls catalog images by digest. If you run your own proxy and use the catalog, allow it there too.
- **The runner image is about 130 MB larger** on disk (36 MB more compressed): Altair, vl-convert (which carries its own JavaScript engine) and narwhals. Images built `FROM` it grow by as much when rebuilt.

### Added
- **Markdown and HTML files shown rendered in the web UI:** a space's `.md` and `.html` files, and a run's, open rendered, with **Edit** to switch to the editor. Markdown in GitHub's flavour, with Mermaid diagrams; HTML with its scripts, so a self-contained chart is interactive. Both are shown in a sandboxed frame that can't reach the network or nbsandbox ([use/web-ui.md](docs/use/web-ui.md)).

- **Keyed appends and upserts:** `nbsandbox.append(df, "crm", "public.scores", key=["id"])` inserts only the rows whose key the table doesn't have yet, so a retried run writes nothing twice; `nbsandbox.upsert(df, "crm", "public.scores", key=["id"])` also updates the others (every column of the data outside the key). The key must be the table's primary key or a unique constraint (checked in the database's catalog), every row's key whole and once; one transaction per write. PostgreSQL runs `INSERT … ON CONFLICT`, MySQL `INSERT … ON DUPLICATE KEY UPDATE` (refused when another unique key could catch a row), SQL Server `MERGE … WITH (HOLDLOCK)`. Upserting needs the table in the connection's new `upsert_tables` (some of its `write_tables`: HTTP, gRPC and the web UI's connection form); a keyed append needs only `write_tables`. Writes return and record `inserted`, `updated` and `skipped` (`null` where the database doesn't tell them apart: a MySQL upsert's), and the key: in the run's `writes` (HTTP, gRPC `RunWrite`, MCP `run_notebook`) and the audit log ([connect/writes.md](docs/connect/writes.md#5-keys-write-once-or-upsert)).
- **Creating tables:** `nbsandbox.create_table(df, "crm", "reports.daily", key=["id"])` creates a table with the DataFrame's columns (types mapped per database: integers, floats, booleans, text, decimals, dates, timestamps with or without a zone, binary; anything else refused, naming the column) and `key` as its `NOT NULL` primary key, then the notebook appends to it. No rows are written, and nothing is ever dropped, altered or truncated. A table already there with the same columns (types of the same kind) and key is left as it is (`{"created": false}`), so a retry is safe; one that differs is refused, saying how. A writable database connection's new `create_schemas` (HTTP, gRPC, OpenAPI and the web UI's connection form) names the schemas runs may create tables in; a table in one may be appended to as if listed in `write_tables`, and `upsert_tables` may name it. On PostgreSQL, MySQL and SQL Server, through each one's own `CREATE TABLE`; recorded as `create_table`, with `created`, in the run's `writes` (HTTP, gRPC `RunWrite`, MCP) and the audit log ([connect/writes.md](docs/connect/writes.md#6-create-a-table)).
- **Groups in shared spaces:** an owner grants `read`, `write` or `owner` to a group as to a caller, so a team's members get access as they join it: `group:<id_prefix>:<value>` for the identity provider's groups (the claim `auth.oidc.groups_claim`, values matched exactly as sent; Entra ID sends object IDs), `group:basic:<name>` for `users.yaml`'s new `groups`. A caller's role is the highest of their own grant and their groups'; `GET /v1/spaces` lists spaces reached through a group; members lists show groups as `group:…` principals, and the web UI's Members section grants to a caller or a group and marks groups. A space's creator is always a caller, and a space is handed over only to an owner by a grant of their own, so it can't be orphaned by a change of group. Checks without a request (schedule fires, a run's writes) use each caller's groups as last seen on a request, for up to `auth.groups_max_age` (24h); older, a schedule that needs a group's role pauses, saying so. HTTP and gRPC take group principals wherever they take members; grants to groups are audited like any grant ([use/sharing.md](docs/use/sharing.md#groups), [auth/groups.md](docs/auth/groups.md)).
- **Bring your own image:** the operator lists more runner images in the settings (`images.catalog`), each built `FROM` the runner image, pinned by digest (`repo@sha256:…`) and from a registry in `images.allowed_registries`; a space picks one by name (`image` on create, `PATCH`, and every space view, over HTTP and gRPC), and its runs and sessions run in it. The runner image is always there, as `default`. nbsandboxd refuses to start with a tag instead of a digest, a registry not allowed, or an image other than default without gVisor (`docker.runtime: runsc`) or a sandbox RuntimeClass, unless the image is `trusted: true` (logged as a warning under runc). An image may need a scope (`scope`), from whoever sets it on a space or starts a run or session in it (`403`). On Docker each catalog image is pulled by digest at startup, then its manifest is read by running `export_manifest.py` in it (no network), with its contract checked, and its completion index read; until then runs and sessions in its spaces get `503 image_unavailable` with the reason, `/readyz` reports it under `runner_image` without making the process unready, and the other images keep working. An image removed from the catalog refuses its spaces' runs and sessions (`409`) until an owner picks another; a space on another image than default with a `requirements.txt` at its top level is refused (`400`, naming the file and the image). The dependency check reads the space's image; a run's result names its image (`image.name`, `ref`, `id`); `GET /v1/runtime?image=<name>` and `GET /v1/runtime/completions?image=<name>` (gRPC `GetRuntime`, `GetCompletions`) describe one image. On Kubernetes the kubelet pulls each image by digest (Pods carry the chart's `imagePullSecrets`), and each worker reads its manifest in a one-off Pod of the image; Helm `images.allowedRegistries` and `images.catalog`. A published function version keeps its space's image name and digest (`image` on a version, HTTP and gRPC): its calls run on that digest after the operator updates the image, workers keep the digests published versions use, and a version whose image left the catalog is refused (`409`) until it is published again. Schedules follow their target's image; a fire whose image isn't ready waits. `GET /v1/images` (gRPC `ListImages`, MCP `list_images`) lists the catalog as the caller may use it, with each image's state; MCP `create_space` takes `image`; the web UI asks for an image when creating a space (if there is a choice), shows and changes a space's image, and its import check and completion follow it; `nbsandbox-report check -image <name>` runs the deployment checks in a catalog image; the weekly Docker jobs run the derived test image (under gVisor with the isolation suite in it). `make test-images` runs a derived test image end to end ([use/images.md](docs/use/images.md), [operate/images.md](docs/operate/images.md)).
- **Interactive charts in the runner image:** Altair (Vega-Lite) and vl-convert. `chart.save("chart.html", inline=True)` writes one HTML page with the Vega libraries inlined, so it opens with no network (runs have none); `chart.save("chart.png")` (or `.svg`, `.pdf`) draws it for a deck or a PDF with no browser. `alt.renderers.enable("svg")` shows it in the notebook and `output.html`, where Altair's default display would load the libraries from a CDN. [examples/notebooks/charts.ipynb](examples/notebooks/charts.ipynb) saves a chart as HTML, PNG and its spec ([use/results.md](docs/use/results.md#building-documents)). MCP `nbsandbox_runtime` names it.
- **A documents image, as an example:** [examples/images/documents](examples/images/documents/Dockerfile) builds a catalog image `FROM` the runner image with LibreOffice (Writer, Impress, Calc, without their GUI) and WeasyPrint, and a `to-pdf FILE [OUTDIR]` helper that keeps LibreOffice's profile in `/tmp` (a run's root is read-only). An example for teams to build and patch, not an image nbsandbox publishes. `make documents-image` builds it; `make test-documents-image` runs it in the dev stack's catalog, converting a deck with LibreOffice and HTML with WeasyPrint to PDFs. `scripts/images-settings.sh` takes the catalog name and description ([operate/images.md](docs/operate/images.md#example-a-documents-image)).

### Changed
- **The documentation is a tree by task:** `docs/architecture/` (how nbsandbox is built, and a log of its design decisions), `docs/use/` with one page per task, each saying how to do it in the web UI and with the API, `docs/reference/` (the HTTP API, gRPC, MCP, the notebook library, errors, scopes, settings) and `docs/design/` (the plans). `docs/api/` is gone: its guides are in the task pages, its reference in `docs/reference/`. The tour is retaken, with groups, images, expiry, schedules, a deck preview and writable connections.

### Fixed

- **Docker: the one-off containers that read a file out of an image are removed when nbsandboxd stopped mid-read.** They were left behind, stopped, and kept their image from being removed; nbsandboxd now removes those older than 10 minutes once Docker is up.

## [0.7.0] - 2026-12-17

### Upgrading from 0.6.0

- **Each SQL or object-storage fetcher reserves 512 MiB, not 1 GiB** (`connections.fetcher_memory`). With the spill on disk every measured workload completes there ([perf/fetchers.md](docs/perf/fetchers.md)); set it back to `1GiB` (Helm `connections.fetcherMemory`) if your notebooks aggregate or join much more data in one query.
- **Workers on Docker with sizes may start fewer large runs at once.** A worker now counts its runs' memory, by default `runs.concurrency` runs of the default size (and at least the largest size). If you sized hosts for `runs.concurrency` runs of the largest size, set `runs.worker_memory` to that to keep the old behaviour. Without sizes, and on Kubernetes, nothing changes.
- **The fetcher image has DuckDB's `azure` extension.** Use this release's fetcher image; an older one skips Azure Blob connections, and queries of them fail.
- **On Kubernetes, SQL fetcher Pods reserve ephemeral storage:** `connections.fetcherSpill` (4 GiB) plus an eighth and 64 MiB, about 4.6 GiB each. Nodes of the runs namespace need that much allocatable ephemeral storage per reading run, or fetchers stay pending; lower `fetcherSpill`, or set it to `"0"` for the old spill to memory. Use this release's fetcher image: an older one spills to `/tmp` (memory) as before. On Docker each fetcher's spill is a volume on the host's disk, bounded only by DuckDB: leave room for it.
- **Azure Blob connections need a secret** now, unless their new `auth` is `none` (a public container), and their `account` and `container` must be Azure names. One made before that isn't is refused when a run reads it, saying why; change it to fix it.
- **The runner image is about 105 MB larger** (48 MB more to pull, compressed): the document libraries below (40 MB, 13 MB compressed) and the Noto fonts (63 MB, 35 MB compressed).
- **Database migration 26** runs at startup: schedules, their fires, and a run's schedule and fire time.
- **Database migration 27** runs at startup: a connection's `access` (every existing connection stays `read`), `write_tables` and `write_prefix`, and a table of runs' writes.
- **Database migration 28** runs at startup: a space's `expires_after` and `expires_at`. Existing spaces get no expiry: nothing expires until an owner sets an expiry or you set `spaces.default_expiry`.
- **gRPC `UpdateSpaceRequest.name` is `optional`** (wire-compatible). Go clients of the generated package set it with `proto.String(…)`; an `UpdateSpace` with neither `name` nor `expires_after` is `INVALID_ARGUMENT`.
- **Writes through connections are on** (`connections.writes.enabled: true`) but nothing is writable until a connection's owner makes it `read_write`. To keep nbsandbox read-only whatever owners choose, set `connections.writes.enabled: false` (`NBSANDBOX_CONNECTIONS_WRITES_ENABLED`, Helm `connections.writes.enabled`). Use this release's runner and fetcher images for writes: an older fetcher refuses them.
- **A new scope, `nbsandbox.schedules`,** for creating and managing schedules. Nothing that works today needs it. To let OIDC users and services create schedules, add it at your identity provider (an Entra ID delegated permission or app role, a Keycloak client scope) and to the tokens that should have it; grant it on purpose, since a schedule keeps acting after the token that made it expires. Basic-auth users hold it already. The web UI doesn't ask for it yet.

### Added

- **Writes to external sources:** a connection's owner can make a database or object storage connection writable (`access: read_write`) and list its targets: `write_tables` (`schema.table`) or one `write_prefix` folder. A notebook then calls `nbsandbox.append(df, "crm", "public.scores")` (one transaction) or `nbsandbox.write_file(df, "lake", "exports/x.parquet")` (Parquet or CSV; `key=` names the object, so a retry replaces it). The fetcher writes, with the connection's credential and to the listed targets only; SQL stays `SELECT` only. Runs, schedules, function calls and read-write sessions write when their caller has `write` in the space; read-only sessions never do. Each write is recorded on the run (`writes` in its view, and in MCP `run_notebook`'s result) and in the audit log (`connection.write`, refused ones too). A cap per run, `connections.writes.max_bytes` (1 GiB), and `connections.writes.enabled` to turn them off. HTTP `access`, `write_tables`, `write_prefix` on connections, gRPC the same; the web UI's connection form has them, and a space's Connections section marks writable connections ([connect/writes.md](docs/connect/writes.md)).
- **Expiring spaces:** a space may have an expiry, `expires_after` (1h to `spaces.max_expiry`, a year by default): nbsandbox deletes it once it has gone unused that long, as `DELETE /v1/spaces/{id}` would. Runs and function calls, sessions, file changes and publishes are use and move `expires_at` forward. The cleanup never deletes a space with a run queued or running or a session open, nor one with a schedule that is on or a published function; each deletion is logged and audited (`space.expired`, actor `nbsandbox`). Set it when creating a space (HTTP `expires_after`, gRPC `CreateSpace`, MCP `create_space`), change or remove it as an owner (`PATCH /v1/spaces/{id}`, gRPC `UpdateSpace`); space views carry `expires_after` and `expires_at`. Settings `spaces.default_expiry` (off) and `spaces.max_expiry`. The web UI's space page says when the space expires if unused, and owners change it there. A new page on the pattern for apps with conversations: one space per conversation, with an expiry ([use/spaces-and-files.md](docs/use/spaces-and-files.md#expiry), [use/agent-apps.md](docs/use/agent-apps.md), [operate/capacity.md](docs/operate/capacity.md#the-cleanup-and-expiring-spaces)).
- **MCP `delete_space`:** an owner's agent deletes a space it no longer needs.
- **Scheduled runs:** a schedule runs a notebook of a space, or calls a published function, at the times of a cron expression in an IANA time zone, with parameters, an environment and a size, as the user who created it. Each fire checks again from nbsandbox's own records that the creator still has their role, the target, the environment and their connection bindings, and pauses the schedule with the reason if not. A fire is skipped while the previous run is still going; a notebook fire waits a while for a busy space; after downtime at most one run for the missed times. Every fire is recorded with its outcome, and its run carries `schedule` and `fire_time` (`GET …/runs?schedule=`). HTTP `…/spaces/{id}/schedules` (create, change, pause, resume, delete, fire now, fires), gRPC `ScheduleService`, MCP `list_schedules` and `list_schedule_fires` (read-only), audited. API processes fire them, each fire time once however many there are. Needs the new scope `nbsandbox.schedules`; an administrator can pause any schedule (`POST /v1/admin/schedules/{schedule_id}/pause`). Settings `schedules.enabled`, `min_interval` (5m), `max_per_space` (20), `max_per_creator` (100) ([use/schedules.md](docs/use/schedules.md), [docs/use/schedules.md](docs/use/schedules.md), [operate/schedules.md](docs/operate/schedules.md)). In the web UI, a space's page lists its schedules, and each has a page with its next fires, its fires and their runs, and the buttons its creator or an owner may use.
- **Document libraries in the runner image:** python-pptx, python-docx, openpyxl, xlsxwriter, reportlab, pypdf and seaborn, so a run or session builds a PowerPoint deck, a Word document, an Excel workbook or a PDF as an artifact without custom packages ([use/results.md](docs/use/results.md#building-documents)). Editor completion covers them; MCP `nbsandbox_runtime` names them.
- **Fonts in the runner image:** Noto for Latin, Greek, Cyrillic, Arabic, Hebrew, Indic, Thai and the other scripts, and Noto Sans CJK for Chinese, Japanese and Korean. Charts draw any of them, mixed in one label, with no boxes: matplotlib's default font list falls back from DejaVu Sans to Noto, character by character, and its font list is built with the image so runs don't scan the fonts. For reportlab, register a Noto font by its path; reportlab doesn't shape Arabic, Hebrew or Indic text, and draws Chinese, Japanese and Korean with its CID fonts ([use/results.md](docs/use/results.md#building-documents)).
- **Previews in the web UI:** images, PDFs (in the browser's own PDF viewer), Excel workbooks (a sheet at a time, its first 200 rows and 40 columns) and PowerPoint decks (each slide's text, tables and pictures, as an outline) open in the page, from a space's files and from a run's artifacts (**Preview**, also for CSV, text and notebooks), up to 25 MB; **Download** always. Built in the browser from the file's bytes; the page's CSP now allows `blob:` frames for the PDF viewer ([use/web-ui.md](docs/use/web-ui.md), [security/threat-model.md](docs/security/threat-model.md)).
- **Azure Blob Storage is read like S3:** an `azureblob` connection reads CSV and Parquet files in one container (`lake.csv('…')`, `lake.parquet('…')`), with an account key, a SAS token or a connection string, or none for a public container. Other containers of the account are out of reach. Its `endpoint` is Azure's by default; another cloud's, or an emulator's such as Azurite (the account in the path, plain http when the URL says so), can be set. `ca` trusts a private authority ([connect/create.md](docs/connect/create.md#azure-blob-storage)).
- **MCP tools shaped for agents** ([docs/reference/mcp.md](docs/reference/mcp.md#tools)):
  - `edit_file` changes one exact piece of a text file in place (refused unless it occurs exactly once), or a notebook's cell by its index, and returns a unified diff. It writes only if nobody changed the file since it was read. `read_file` takes `start_line` and `end_line` and says which lines of how many it returned.
  - `run_command` runs a shell command in a session's container and returns its exit code, stdout and stderr: through the kernel, with nothing a cell can't do.
  - Each `run_cell` and `run_command` gets a fresh `OUTPUT_DIR` in the session's `/tmp` (never written back to the space); the files left there come back with the result.
  - `read_file` and `read_artifact` return binary files: images as images, others as embedded resources, up to `nbsandbox-mcp -max-embed` (10 MiB by default), larger ones as a link to download with the caller's own credentials.
  - `run_notebook`, `open_session`, `run_cell` and `run_command` state the limits (memory, CPUs, `/tmp`, time, the wait, no network) in their descriptions, from `GET /v1/runtime`; a call that outlives its wait is a result that says how to keep waiting, not an error.

- **Python scripts as runs and functions:** a space's `.py` file (UTF-8) runs, publishes as a function, is scheduled, and runs through MCP `run_notebook`, wherever a notebook can: give its path as `notebook`. Its parameters are global variables set before its first line (and in `nbsandbox.parameters()`); `__file__`, `sys.argv` and `sys.path` are as for `python <script>`; its log, result (`nbsandbox.output`, `nbsandbox.emit`) and artifacts are a notebook's. A failure names the script's line ("line 5 of report.py raised ValueError: …", `cell_index` null). A script has no metadata, so a function's contract comes from the publish request. Underneath, nbsandbox runs it as a notebook of three cells, which `output.ipynb` shows. Interactive sessions stay notebooks-only. In the web UI a script's page has Run and Publish (with a contract field), and the schedule dialog offers scripts ([use/runs.md](docs/use/runs.md#python-scripts)).

### Changed

- **A worker on Docker starts runs by their memory:** `runs.worker_memory` (`NBSANDBOX_RUN_WORKER_MEMORY`) is the memory a worker's runs have together, each counted at its size's limit; a run starts when its size fits, and `runs.concurrency` still bounds the number. Runs start in queue order, so a large run is never passed over by smaller ones behind it. Sessions and fetchers aren't counted ([operate/capacity.md](docs/operate/capacity.md#run-sizes)).
- **A SQL fetcher spills to disk, not memory:** past three quarters of `connections.fetcher_memory`, DuckDB spills to a folder of the fetcher's own on disk (Docker: an anonymous volume, removed with the fetcher; Kubernetes: an emptyDir with a size limit and ephemeral storage to match), up to the new `connections.fetcher_spill` (4 GiB; `0` keeps the spill in `/tmp`, in memory). Before, it spilled into the fetcher's `/tmp`, a tmpfs counted toward the same limit, so a query needing more than the limit was killed; now it slows down, and one that would spill more than `fetcher_spill` fails saying so ([perf/fetchers.md](docs/perf/fetchers.md#a-fetcher-that-serves-sql)).
- **The docs are a tree:** pages live in folders by task (`docs/start/`, `docs/use/`, `docs/connect/`, `docs/api/`, `docs/auth/`, `docs/deploy/`, `docs/operate/` and the others), and [docs/README.md](docs/README.md) maps every page. New pages: [deploy/object-storage.md](docs/deploy/object-storage.md) and [docs/architecture/overview.md](docs/architecture/overview.md) (#104).

### Fixed

- **A connection can't reference nbsandbox's own Kubernetes Secrets.** A referenced Secret (`name#key`) was only checked for existing, so a connection could name another connection's stored secret or a live run's fetcher configuration and have its own fetcher send the value on. References to `nbsandbox-conn-…`, `nbsandbox-fetch-…` and Secrets labelled as nbsandbox's are refused when a connection is saved, and checked again when a run mounts one (so a connection saved earlier is refused at its next run).
- **Write records survive a long fetcher line.** A fetcher output line over nbsandboxd's limit (a notebook could cause one with a long HTTP path) stopped the reading of later write records, so writes went unrecorded; long lines are now read in pieces, and the fetcher shortens its request log lines.
- **The web UI with OIDC sign-in starts without users.yaml,** as the settings check already allowed; the Helm chart (which mounts users.yaml only for basic auth) failed to start with `ui.enabled: true` and `ui.auth: oidc`.
- **`nbsandbox.emit()` raised in an interactive session** ("this notebook returns one value"): a session has no contract to fix the output mode. It now shows its items under the cell, as `output()` does ([use/sessions.md](docs/use/sessions.md#notebooks-written-for-runs)).
- **A session's kernel completed with Jedi,** which the interactive design had turned off for speed (2–5 ms without it, 36 ms median with it): the kernel's completer now runs without Jedi; columns and keys still complete ([perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md)).
- **A space's open sessions didn't say whose they were:** an owner's `GET …/sessions` listed every member's sessions without `owner`, which the list of ended sessions has. Both lists now carry it; gRPC `ListSessions` the same.
- **The web editor could join another member's session:** opening a notebook in a shared space, an owner's editor joined the first open session of it, which could be another member's, and then failed (`404`). It joins only the caller's own ([use/sessions.md](docs/use/sessions.md)).
- **Creating a space didn't return its `owner` and `role`,** which a retry with the same `Idempotency-Key` returned: the first answer now has them too (HTTP and gRPC `CreateSpace`).
- **The Helm chart couldn't set quotas or the settings it has no value for:** `quotas:` (`maxSpaces`, `maxRuns`, `maxCalls`, `owners`) sets them, and `extraSettings` takes any other setting of `settings.yaml`, merged into the file the chart writes (the chart's own keys win). The chart now writes the settings file sorted by key: an upgrade rolls the Pods once ([deploy/kubernetes-install.md](docs/deploy/kubernetes-install.md)).
- **AWS's IPv6 instance metadata address (`fd00:ec2::254`) wasn't refused** by the egress gateway and `connections.allowed`, which refuse loopback, link-local (`169.254.169.254`), unspecified and multicast addresses whatever the token or the list says. Both refuse it now ([security/threat-model.md](docs/security/threat-model.md)).
- **No pipeline ran the scheduled-runs and packages suites:** the weekly workflow now runs `make test-schedules` and `make test-packages` on Docker, in a job of their own; their cluster twins stay manual ([project/releasing.md](docs/project/releasing.md)).
- **gRPC errors had no `retry-after` where REST sends `Retry-After`:** a run limit (`RESOURCE_EXHAUSTED`, 10 s), Docker unavailable (`UNAVAILABLE`, 10 s), sessions unavailable (`UNAVAILABLE`, 30 s) and a package set still building (`FAILED_PRECONDITION`, 30 s) now carry it in the metadata ([docs/reference/grpc.md](docs/reference/grpc.md)).

### Not yet

- **CPUs aren't counted** when a worker on Docker starts runs: a run's CPUs are a cap, so runs that share cores run slower.
- **Nobody is notified** when a fire is refused or a schedule paused: read its fires (the schedule's page in the web UI, or the API).
- **Azure Blob Storage with Entra ID** (a managed identity or workload identity): connections use an account key, a SAS token or a connection string.
- **`append` takes no key yet:** a run that runs again appends its rows again. Upserts come later ([connect/writes.md](docs/connect/writes.md)).
- **SQL Server connections can't be verified** (`tls: verify` is refused), as before.
- **Shared spaces' principals are caller IDs only;** an identity provider's groups come later.
- **Replacing a session's credential needs Kubernetes:** on Docker a session keeps the credentials it was opened with.

### Security

- Built with Go 1.27.5 and golang.org/x/net v0.64.0, which fix vulnerabilities in net/http, its HTTP/2 code, mime/multipart and encoding/json (GO-2026-7037, 7038, 7039, 7049, 7052). The API, web UI and egress gateway parse requests with them.

## [0.6.0] - 2026-11-30

### Upgrading from 0.5.0

- **Breaking: sessions need `nbsandbox.sessions`.** Opening, using and ending interactive sessions needs the new `nbsandbox.sessions` scope; `nbsandbox.runs` no longer allows them. Add the scope at your identity provider (an Entra ID delegated permission or app role, a Keycloak client scope) and to the tokens that open sessions, including the web UI's `ui.oidc.scopes` if you set it. Basic-auth users hold it already. There is no compatibility setting.
- **Database migrations 21 to 25** run at startup: idempotency keys for creating spaces; indexes for run limits; per-run credentials; session samples; run sizes.
- **The fetcher image's entry point is `start.py`** (it was `fetcher.py`); a fetcher's per-run credentials are a second key of its Secret on Kubernetes, mounted beside its configuration. Nothing to configure.
- **Helm:** the workers' Role may now update Secrets in the runs namespace (replacing a session's per-run credential). With `packages.enabled`, build Pods get a NetworkPolicy to the gateway, and the gateway lets them in.
- **A run's result and view carry `size`**, and `GET /v1/runtime` `sizes` and `default_size`, when the operator offers sizes; nothing changes without them.

### Added

- **A scope for sessions:** a token can open sessions without being able to start runs, or the other way round ([auth/overview.md](docs/auth/overview.md)).
- **Creating spaces for automation:** `members` in `POST /v1/spaces` (and gRPC `CreateSpace`) grants roles in the same transaction, and an `Idempotency-Key` makes a retried creation return the space the first one made ([docs/use/spaces-and-files.md](docs/use/spaces-and-files.md#set-up-a-space-and-its-files)).
- **Run limits:** `quotas.max_runs` (runs queued or running in the spaces one creator owns, whoever started them) and `quotas.max_calls` (function calls queued or running per caller), off by default, with overrides per caller ID; over either, `429` with code `quota_exceeded` ([auth/limits.md](docs/auth/limits.md#quotas-per-owner)).
- **A user's own credential, per run:** an `http` connection with `credential: per_run` keeps no secret; each run, session or function call supplies its own in `connection_credentials` (a user's short-lived token), sealed until the run ends and never in the run. With `expires_at`, a run whose credential would expire before its time limit fails before any code runs (`credential_expired`). An open session's credential can be replaced (Kubernetes) ([connect/per-run-credentials.md](docs/connect/per-run-credentials.md)).
- **The operator's connections:** `connections.defined` defines `http`, per-run connections once for every space, their URL pinned in settings; a space's owner declares a name as one (`defined:<name>`), and nobody binds it ([connect/per-run-credentials.md](docs/connect/per-run-credentials.md#the-operators-connections)).
- **Usage for sessions:** a session's memory and CPU are sampled like a run's; `GET …/sessions/{session_id}/usage` returns them and their sum, and `GET …/sessions?status=ended` lists ended sessions with their usage, with a cursor, for a backend to collect each once ([use/sessions.md](docs/use/sessions.md#usage)).
- **Run sizes:** `limits.sizes` lets a run or call choose its size (`"size": "large"`); a size other than `default_size` needs the scope `nbsandbox.size.<name>`. The run records its size; sessions use the default ([operate/capacity.md](docs/operate/capacity.md#run-sizes)).
- **Custom packages on Kubernetes:** builds run as Pods that reach the package index only through the egress gateway (connections must be on), and each run's and session's Pod gets its space's set copied in by its worker, read-only for the notebook ([use/packages.md](docs/use/packages.md#on-kubernetes)). Helm: `packages.*`.
- **A fetcher for HTTP APIs only:** a run that reads only HTTP APIs gets a fetcher without DuckDB or Arrow Flight, with limits of its own (`connections.fetcher_http_memory`, `fetcher_http_cpus`: 128 MiB and 0.25 CPU, measured in [perf/fetchers.md](docs/perf/fetchers.md#a-fetcher-for-http-apis-only)).

### Fixed

- **The docs said runs count toward `runs.per_user`,** a setting that never existed; runs had no limit before `quotas.max_runs`.
- **`check-deployment.md` named a scope that doesn't exist** (`nbsandbox.write`); it lists the scopes the check uses.
- **A read-write session could wipe its space's files when it ended.** The periodic write-back could still run for a session that was ending, while its working copy was being removed, and took the missing files for deleted. A session's end now holds off every other write-back until its copy is gone, and a write-back after the end does nothing. Writing changes back (runs too) also no longer ignores errors reading the working copy, which looked like an empty one. Found by the 12 h soak, three times in about 9,000 sessions.

### Not yet

- **Replacing a session's credential needs Kubernetes:** on Docker a session keeps the credentials it was opened with.
- **Package sets are copied into each Pod** on Kubernetes (a few seconds for large sets); a cache per node waits for image volumes (Kubernetes 1.35 and later) to be the lowest supported version.
- **Worker capacity counts runs, not their size:** on Docker, size workers for the largest size.
- **Azure Blob storage** connections still aren't read, **SQL Server** connections still can't be verified, and shared spaces' principals are still caller IDs only.

## [0.5.0] - 2026-11-28

### Upgrading from 0.4.0

- **Database migrations 19 and 20** run at startup: roles in shared spaces; names per member. A space's bindings become its declared names (each name with its connection's type) and its creator's own bindings: nothing changes for a space nobody else is in.
- **`PUT /v1/spaces/{id}/connections` without `default_environment`** sets only the caller's own bindings once the space declares names (with it, an owner declares them as before). Removing a name or an environment is done with `PUT /v1/spaces/{id}/names`.
- **Sessions:** one open session per notebook per caller (was per notebook), so members of a shared space each get their own.
- **Fetchers serve a second port, 8816,** for HTTP APIs. Helm's per-run NetworkPolicies include it; nothing to configure.
- **An `oauth2` HTTP connection's token URL** is reached through the gateway too: its host must be in `connections.allowed`.
- **Runs** in REST and gRPC answers now always carry `owner` (who started them), not only in administrators' lists.

### Added

- **HTTP APIs in notebooks:** an `http` connection's API is called by the notebook's own code, with any HTTP client, through its run's fetcher, which adds the credential: `nbsandbox.http("events").get("orders")`, or `nbsandbox.connection("events")` (a base URL and the run's token) for other clients and SDKs. JSON, uploads and server-sent events stream both ways. The credential never enters the run ([connect/http-apis.md](docs/connect/http-apis.md)).
- **HTTP connections take `auth`:** `header` (the default, as before), `basic`, `oauth2` (client credentials: the fetcher gets and renews the access token) or `none`; and `ca` for an HTTPS API with a private authority. A connection allows paths under its `url` only.
- **The isolation report** has seven rows for HTTP APIs, and the soak's reading space calls one.
- **Shared spaces:** a space's creator grants other callers (users or apps, by caller ID) `read`, `write` or `owner` (`/v1/spaces/{id}/members`, gRPC, the web UI's Members section); no role is `404`, a role too low `403`. Every member sees every run, with who started it (`owner`, `?owner=`); sessions stay their opener's. Owners declare the space's names, their types and environments (`/v1/spaces/{id}/names`); each member binds their own connections, and runs, sessions and function calls read with their caller's ([use/sharing.md](docs/use/sharing.md)). The creator can hand the space over. Audited. The isolation report has a Shared spaces section, and the soak a second member.
- **Examples:** [python/shared_space.py](examples/python/shared_space.py) (two people in one space) and [notebooks/github_api.ipynb](examples/notebooks/github_api.ipynb) (an HTTP API from notebook code).
- **The tour** reuses its spaces instead of creating new ones each time, and shows a space's members (step 20).

### Fixed

- **The fetcher's HTTP proxy** no longer forwards the notebook's own `Content-Length` beside its own (found in the security review; [review](docs/security/review.md)).

### Not yet

- **Azure Blob storage** connections can be created and bound, but nothing reads them yet.
- **SQL Server connections can't be verified** (`tls: verify` is refused), as in 0.4.0.
- **Shared spaces' principals are caller IDs only;** an identity provider's groups come later. **Injected credentials** (a raw credential given to notebook code) wait for a client that needs one.

## [0.4.0] - 2026-11-26

### Upgrading from 0.3.0

- **Database migrations 13 to 18** run at startup: connections, their bindings, and the built-in secret store; the environment a run or session read in, and which connection each name meant; the names a function version reads; the workers' role, version, capacity and usage, and runs' usage samples. Upgrades from 0.3.0 are tested with Compose and with Helm.
- **Helm:** the workers' Role gains `get` on Pods' metrics (`metrics.k8s.io`) in the runs namespace, for the usage charts.
- **Helm, with `connections.enabled`:** the workers' Role gains Secrets and NetworkPolicies in the runs namespace; with the `kubernetes` secret provider, the API processes get a service account token and a Role for Secrets in the runs namespace (and nothing else).
- **With connections on,** the settings need `connections.gateway.key` (and the gateway the same key), and the Docker socket proxy must allow network create, connect, disconnect, list and delete: the Compose files in `deploy/` do.

### Added

- **Connections, the first part of reading data outside nbsandbox** ([docs/design/data-access.md](docs/design/data-access.md)): a user's data sources (PostgreSQL, MySQL, SQL Server, S3-compatible object storage), created through the API and gRPC (`ConnectionService`) and bound to a space's names per environment (dev, prod). Secrets go to a secret provider (Kubernetes Secrets, or a built-in encrypted store for development) and are never returned. Connections may point only where the operator allows (`connections.allowed`). Off by default (`connections.enabled`). A new scope, `nbsandbox.connections`, for changing them.
- **Notebooks read their space's connections** ([docs/connect/overview.md](docs/connect/overview.md)): `nbsandbox.sql("SELECT … FROM crm.orders")` returns a DataFrame, `nbsandbox.stream(…)` Arrow batches, `nbsandbox.connections()` the names. PostgreSQL databases, and CSV and Parquet in S3-compatible storage (`lake.parquet('sales/*.parquet')`), joined in one query if need be. Each reading run gets a **fetcher**, a container that holds its credentials (the run never sees them) and answers with DuckDB over Arrow Flight, locked to one `SELECT` on the run's own sources; and reaches them only through the new **egress gateway** (`nbsandboxd gateway`), with a token naming the run's endpoints. A run picks the space's environment (`"environment": "prod"`; the default otherwise) and records it. On Docker (with `runc` or gVisor) and on Kubernetes.
- **The fetcher image** (`make fetcher-image`), and `pyarrow` in the runner image.
- **MySQL and SQL Server connections** are read like PostgreSQL (SQL Server through DuckDB's community `mssql` extension), and **interactive sessions and published functions read connections** too: a session opens in an environment (`"environment"`), and a function's version declares the names it reads and their types, which the call's environment must bind ([docs/connect/overview.md](docs/connect/overview.md)).
- **Vault and OpenBao** keep connections' secrets (`connections.secrets.provider: vault`, Helm `connections.vault.*`): nbsandboxd writes managed secrets under its own path and checks references, never reading a value; each fetcher logs in with Vault's Kubernetes auth (a service account token for Vault's audience only), through the gateway, reads only its run's paths and revokes its token ([docs/connect/vault.md](docs/connect/vault.md)).
- **Connections in the web UI:** a Connections page (secrets write-only), a space's names per environment, and an environment picker for runs, sessions and function calls.
- **Encrypted connections** ([docs/connect/overview.md](docs/connect/overview.md)): a database connection's `tls` is `off`, `prefer` (the default: encrypted if the server offers it), `require`, or `verify` (the certificate must come from a trusted authority, or the connection's own `ca`, and name its host); object storage over HTTPS always checks the certificate.
- **The workers, in the API and the web UI** ([docs/deploy/scaling.md](docs/deploy/scaling.md)): `GET /v1/workers` (gRPC `ListWorkers`) lists each worker with its state, runtime and version, and the runs and sessions it holds of what it can take; a single process lists itself. A run names its `worker`; administrators filter runs and sessions by worker. The web UI's **Compute** page shows them, with what each worker's runs and sessions use now.
- **A run's memory, CPU and disk writes over its life** (`GET …/runs/{run_id}/usage`, gRPC `GetRunUsage`): its worker samples it every 5 seconds on Docker (every minute after its first hour), and the run's page charts them, live while it runs. On Kubernetes the workers read memory and CPU from the metrics API every 15 seconds, when the cluster has metrics-server (no disk writes there).
- **MCP:** `run_notebook`, `invoke_function` and `open_session` take the space `environment` whose connections they read.
- **A warning for public keys:** nbsandboxd and the gateway warn at startup when given the repository's development master key or gateway key (from the dev and kind stacks), as they do for the demo users' passwords.
- **Connections on Kubernetes** ([docs/deploy/kubernetes.md](docs/deploy/kubernetes.md#reading-external-data)): a reading run's fetcher is a Pod with its connections' Secrets mounted (nbsandboxd never reads them), its own NetworkPolicies, and the egress gateway as a Deployment of the chart (`connections.*` values).

### Fixed

- **Interactive sessions on Kubernetes ended at every upgrade:** a session belongs to the worker that holds it, and a rolling upgrade (or a crashed Pod, a drained node) replaces worker Pods with new ones, which left it alone; it ended as interrupted two minutes later, though its Pod and kernel were still running. Now a worker that can reach a gone worker's sessions takes them over within seconds (on Kubernetes any worker, on Docker one on the same host), and clients reconnect. Found by the new Helm upgrade test.
- **Signing in to the web UI with a user name and password failed in every browser** ("Sign in from the web UI's own page"): the UI's pages said `Referrer-Policy: no-referrer`, under which a browser sends `Origin: null` with its own form posts and requests, and the sign-in checks that the origin is the UI's. The pages now say `same-origin`: the UI's own origin goes with its requests, and still nothing goes to other sites. The tests had set the origin themselves; a browser now checks it.
- **An interrupted session cell could leave its client waiting for good:** an interrupt that reached the kernel just as a cell started (after it said `execute_input`, before the cell's code) was caught by ipykernel itself, and the cell ended without an `execute_reply`. About 1 interrupt in 250 under load. The session bridge now sends that reply (`KeyboardInterrupt`) when the kernel doesn't within 2 seconds.

### Not yet

- **Azure Blob storage and HTTP API connections** can be created and bound, but nothing reads them yet.
- **SQL Server connections can't be verified** (`tls: verify` is refused): DuckDB's SQL Server extension accepts any certificate. Use `require`, over a network you trust.
- **Published functions read their space owner's connections:** functions are called by their space's owner today; with shared spaces, each caller's own connections will stand behind the same names.

## [0.3.0] - 2026-11-22

### Upgrading from 0.2.1

- **Database migrations 11 and 12** run at startup: interactive sessions, and where API nodes reach a worker's sessions.
- **The Docker socket proxy must allow attach** (`POST /containers/{id}/attach`) for interactive sessions: the Compose files in `deploy/` do. A proxy configured by hand needs it added, or set `sessions.enabled: false`.
- **Kubernetes:** the workers' Role needs `pods/attach` in the runs namespace (the Helm chart adds it).
- **With API and worker processes,** sessions need `sessions.secret` (`NBSANDBOX_SESSIONS_SECRET`; Helm: `sessions.secretName`), the same on every process, and API nodes able to reach the workers' port 8091. Without it, sessions stay off there, and nbsandboxd says so at startup.
- **The web UI's page policy** allows `frame-src data:`, for a session's HTML outputs.

### Fixed

- **Kubernetes: a run could stay `running` for good,** past its time limit and any cancel, with its Pod left behind. Copying a run's files into its Pod ignored the run's end, and an exec into the Pod could block forever while client-go closed a stalled connection. Both now end with the run (abandoning a stuck exec), so the run stops and its Pod is removed. Seen once under the weekly CPU-fairness check.

### Added

- **Interactive sessions** ([docs/use/sessions.md](docs/use/sessions.md)): a notebook's live kernel, with a run's isolation (no network, the run limits, the runtime, the space's package set). Run cells one by one and keep the variables, as in Jupyter.
  - **In the web editor:** a session bar on each notebook (start, Run all, Interrupt, Restart, Save files, Variables, End), the variables panel listing the kernel's variables (type, shape, a DataFrame's columns), refreshed after every cell; run a cell with its button, Shift-Enter or Ctrl-Enter; outputs stream in, tables and charts included, and are saved with the notebook. Completion merges the live kernel's answers (`df.` lists a DataFrame's columns, `df["` its column names) with the static index, with a 300 ms deadline; docs on hover and for the highlighted item, and a signature line after `(`.
  - **Through the API:** `POST/GET /v1/spaces/{id}/sessions`, `GET/DELETE …/sessions/{session_id}`, `POST …/interrupt`, `…/restart`, `…/sync`, and `GET …/channel`, a WebSocket of Jupyter messages (filtered both ways). gRPC: `SessionService`, the channel as a bidirectional stream. Administrators: `GET /v1/admin/sessions`, `POST /v1/admin/sessions/{session_id}/end`.
  - **Files:** a read-write session holds the space's write lock with writing runs, and its changes are written back every 5 minutes, on request and at the end, with the runs' conflict rules. Otherwise a session is read-only.
  - **Limits:** a session ends after 30 minutes with no cell running and nobody connected, or 8 hours after it started; 2 per user, 4 per worker (`sessions.*`).
  - **Docker, Kubernetes and clusters:** sessions survive a restart of nbsandboxd (re-attached). With API and worker processes, API nodes relay to the worker holding a session, authenticated with `sessions.secret`.
  - **Isolation report:** a new section, "Interactive sessions": no network, the same isolation as a run, the memory limit, read-only sessions, re-attaching.
- **MCP tools for interactive sessions** in `nbsandbox-mcp`: `open_session`, `list_sessions`, `run_cell` (printed output, the result, errors with their traceback, charts as images), `complete_code`, `interrupt_session` and `end_session`, so an agent loads data once and tries one step after another ([docs/reference/mcp.md](docs/reference/mcp.md)).
- **An example session client:** [examples/python/interactive_session.py](examples/python/interactive_session.py) opens a session over the API and its WebSocket, runs cells, completes, interrupts, saves a file and ends it. The [tour](docs/start/tour.md) shows sessions in the editor; [docs/perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md) has their timings (about 2 s to a ready kernel, then milliseconds per small cell or completion).
- **`nbsandbox-report check` checks interactive sessions** through the API: no network, the same isolation as a run, read-only sessions, the memory limit ([docs/deploy/check-deployment.md](docs/deploy/check-deployment.md)).
- **A check of the published release** (`scripts/check-published.sh`): deploys a release from GHCR as `docs/deployment.md` does and runs notebooks through it, an interactive session included for releases that have them. Weekly for the newest release, and part of the release checklist.
- **The soak test runs interactive sessions** beside its runs (cells, completion, reattaching, interrupting, restarting, files written back) and fails on leftover session containers.

### Changed

- **`make wipe-dev` asks first** (type `wipe`; `YES=1` skips the question): it deletes the dev stack's spaces, files and runs.

## [0.2.1] - 2026-11-16

### Fixed

- **The published runner images work with the Docker backend.** Every runner image on GHCR up to 0.2.0 (`ghcr.io/azbyluthfan/nbsandbox-runner:0.1.0` to `0.2.0`) had a broken `io.nbsandbox.manifest` label: the release workflow passed it through an input that is parsed as CSV, which stripped quotes inside the JSON. nbsandboxd refused those images (`/readyz`: `runner image manifest is not valid JSON`), so a deployment that pulled the published runner image never became ready. Images built with `make runner-image`, and the Kubernetes backend (which reads the manifest from the image itself), weren't affected. The release workflow now sets the label directly and checks it on the published image for both platforms.

### Upgrading from 0.2.0

- Nothing to change besides the version: use the 0.2.1 images (nbsandboxd, the runner and the builder) and chart. The code is the same as 0.2.0.

## [0.2.0] - 2026-11-15

### Upgrading from 0.1.2

- **Database migrations 8 to 10** run at startup: web UI sessions, the audit log, the drain flag and package sets.
- **The web UI without sign-in now listens on loopback only** (see Changed). Deployments that served it to a network must set `ui.auth` to `oidc` or `basic`.
- **A new image,** `ghcr.io/azbyluthfan/nbsandbox-runner-builder`, is needed only with `packages.enabled`.
- **The Compose stack's socket proxy** now also allows bind mounts from `<data_dir>/packages`. Take the new `deploy/docker-compose.yml`.
- **New settings,** all off or unchanged by default: `auth.login_limit`, `auth.trusted_proxies`, `auth.oidc.introspection`, `ui.auth` and its sign-in settings, `audit.*` (on), `packages.*`.

### Added

- **Token revocation:** with `auth.oidc.introspection`, nbsandboxd asks the identity provider (RFC 7662) whether a token is still active, so a token revoked there stops working within 30 s instead of at its expiry. Fails closed; only tokens that pass the local checks are sent. Tested against Keycloak; Entra ID has no introspection endpoint ([auth/limits.md](docs/auth/limits.md#revoked-tokens)).
- **Failed sign-in limit:** basic auth allows 5 failed sign-ins per username, then one a minute (`429` with `Retry-After`; gRPC `RESOURCE_EXHAUSTED`), and per client address when the proxies in front are named in `auth.trusted_proxies`. The Compose stack names Caddy; the Helm chart has `auth.loginLimit` and `auth.trustedProxies` ([auth/limits.md](docs/auth/limits.md#failed-sign-ins)).
- The API's error codes gain `too_many_requests`, and every authenticated operation documents its `429` response.
- **Signing in to the web UI:** with `ui.auth: oidc`, people sign in with the identity provider (authorization code with PKCE) and are the same caller as through the API; with `ui.auth: basic`, with a `users.yaml` password. Sessions are server-side (tokens never reach the browser), end after 1 h idle or 12 h, follow revocation at the provider, and sign out of the provider too. The Compose stack serves the UI at the domain's root with `NBSANDBOX_UI_ENABLED=true`; the Helm chart with `ui.enabled` ([auth/web-ui-sign-in.md](docs/auth/web-ui-sign-in.md)).

- **Audit log:** every change, download and administrative operation (refused ones included) and every web UI sign-in and sign-out is recorded with who, what, when, how it ended and from where, in REST, gRPC and the UI alike. Administrators read it with `GET /v1/admin/audit` (gRPC `AdminListAudit`); each row also goes to the service log. Kept 90 days (`audit.retention`) ([operate/audit-log.md](docs/operate/audit-log.md)).
- **Admin operations:** list every owner's runs (`GET /v1/admin/runs`), stop any run (`POST /v1/admin/runs/{run_id}/cancel`), and drain the workers before maintenance (`PUT /v1/admin/drain`: no queued run starts, running ones finish, new ones queue). Also in gRPC's `AdminService` ([auth/admin.md](docs/auth/admin.md)).
- Metric `nbsandbox_audit_failures_total`.
- **Custom packages per space (Docker):** with `packages.enabled`, a space's `requirements.txt` is installed into a package set its runs import: built once per requirements and runner image by a build container (the new `nbsandbox-runner-builder` image: the runner's packages plus pip; wheels only; network, but no space files), shared between spaces, mounted read-only. A run waits, queued, for its set (`waiting_for: packages`); a failed build fails it (`error_kind: packages`), and later runs get `422 packages_failed` with the build log. Published versions keep their exact packages. `GET`/`POST /v1/spaces/{id}/packages` (gRPC `GetSpacePackages`, `BuildSpacePackages`) and the web UI's Packages section show and build them. Off by default ([use/packages.md](docs/use/packages.md)).

- **Two richer example notebooks:** `sales_dashboard.ipynb` (charts: weekly trends with rolling averages, stacked categories, store growth, small multiples) and `sales_map.ipynb` (a map of Java with matplotlib alone: provinces shaded by a metric, stores as bubbles, labels, scale bar; a GeoJSON artifact), on synthetic data from `examples/notebooks/data/make_orders.py` and Natural Earth's public-domain province shapes ([examples/README.md](examples/README.md)).
- **`make seed`** fills a dev stack with example spaces, notebooks (the two above included), data, runs and a function (as the demo users; safe to run again).

### Changed

- **The Compose stack's Docker socket proxy** allows bind mounts from `<data_dir>/packages` (package sets and their builds) besides the spaces.
- **The web UI without sign-in (`ui.auth: none`, the default) refuses to listen beyond loopback**; it used to start with a warning. To serve the UI to a network, set `ui.auth` to `oidc` or `basic`. A container whose port is published only on the host's loopback can set `ui.no_login_beyond_loopback: true` (the dev Compose stack does).

## [0.1.2] - 2026-11-15

### Security

- **tornado 6.6.1 in the runner image** (was 6.6): an incomplete fix for an open redirect in tornado's `RedirectHandler` ([GHSA-pw9p-v7r6-gx4p](https://github.com/advisories/GHSA-pw9p-v7r6-gx4p) and its follow-up). The runner doesn't serve HTTP (tornado is there for the Jupyter kernel, and runs have no network), so it wasn't reachable; updated anyway.

### Fixed

- **gVisor on the local Kubernetes cluster:** `make k8s-up K8S_RUNTIME_CLASS=gvisor` (and the weekly CI job) failed with "gVisor … not found": gVisor's apt repository only lists its newest release, so the pinned one dropped out. The pinned release now comes from gVisor's release bucket, checked against its SHA-512, unpacked on the host (the kind node has no bzip2) and copied into the node.

### Changed

- **Faster results: rendering `output.html` takes about 0.1 s instead of 1 s.** The runner renders with nbconvert's library, warmed up in the background while the kernel starts, instead of starting a new `python -m nbconvert` (same HTML, same 5-minute limit; a failure still leaves `rendered: false`). A small call on Docker: 2.9 s → 2.5 s ([docs/perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md#starting-a-run)).
- **The reference reports come from the weekly CI run's results:** it runs the whole suite on Linux with Docker Engine with `runc` and gVisor at the default limits (2 GiB per run, where the last Linux report used 512 MiB), and on Kubernetes 1.37 (kind, Cilium) with both runtimes, and attaches the findings to the run. CI never writes to the repository: a person renders the reports from a passing run with `scripts/render-reports.sh` and commits them, usually in the release's pull request. `make report-linux` and `make report-k8s` still run them on your own machine.

## [0.1.1] - 2026-11-15

### Added

- **Check your deployment:** `nbsandbox-report check` runs the isolation, resource and failure checks against a running deployment (Docker or any Kubernetes cluster) through its API, as two users, and writes the isolation report for that deployment. With a kubeconfig it also checks that run Pods are gone, probes the API server, a worker and the kubelet, and records the cluster version and the runs' NetworkPolicies. It never restarts or stops anything; see [docs/deploy/check-deployment.md](docs/deploy/check-deployment.md). The integration suite runs the same checks, from one copy of the code.

- **Where a run's time goes:** each run records its phases (queued, preparing files, container start, runner start, kernel start, the cells, rendering, teardown) in its result (`usage.phases_seconds`, REST and gRPC), the `nbsandbox_run_phase_seconds` metric (with a dashboard panel) and its log line; the runner's status file has the matching `timings`. The isolation report's start-latency row shows the breakdown ([docs/perf/runs-and-sessions.md](docs/perf/runs-and-sessions.md#starting-a-run)).

- **Keycloak, end to end:** `make test-keycloak` runs a real Keycloak (26.8) beside the dev stack and checks that a user's token runs a notebook, that scopes and the audience are enforced, and that a backend calls on behalf of its user with token exchange (RFC 8693), the run recording the backend. Also in the weekly CI run. [docs/auth/identity-providers.md](docs/auth/identity-providers.md#keycloak) describes the tested setup; [deploy/keycloak/realm.json](deploy/keycloak/realm.json) is a complete example.

- **MCP server for AI agents:** `nbsandbox-mcp` gives agents (Claude Code, Claude Desktop, others) 17 tools over the REST API: spaces, files, running a notebook and waiting for its result, logs, artifacts, functions and the runtime. Over stdio it acts as one user from the environment; over HTTP (`-http`) it holds no credentials and passes each caller's own `Authorization` header to nbsandbox. Released with the other binaries; see [docs/reference/mcp.md](docs/reference/mcp.md).

### Changed

- **Kubernetes 1.34 to 1.37 are supported** ([docs/deploy/kubernetes.md](docs/deploy/kubernetes.md#supported-versions)). The weekly CI run tests 1.37 with both runtimes and 1.34 with the default one; the local cluster is kind 0.33 with Cilium 1.20 (`K8S_VERSION=1.34` for the oldest, `K8S_RUN_MEMORY` for small Docker hosts).

### Security

- **Go 1.27.4** for the binaries and the server image: Go 1.27.3's `net/http` server could crash on a header race with `MaxBytesReader` ([GO-2026-6859](https://pkg.go.dev/vuln/GO-2026-6859)).

### Fixed

- **Kubernetes: copying a run's files in and out took 10–90 s** (since 0.1.0): the files container of each run Pod had 10 millicores of CPU, and the events follower started a process four times a second, so the container was throttled in nearly every CPU period. The follower now starts no process while it waits, and the files container gets 250 millicores (requests equal limits, so run Pods stay Guaranteed). On kind, a small call is back to about 5 s and a cancel to about 1 s.
- **Kubernetes: a space whose owner has a larger quota** (`quotas.owners[].max_space`) could be evicted at twice the server's default: a run Pod's `/space` and `/run`, and what is copied back, are now sized from the run's own allowance.
- **Kubernetes:** on a busy cluster, the first items of a streamed result could reach the caller together, about a second late, instead of as they were emitted.

## [0.1.0] - 2026-11-08

The first release. Everything below is new. A guided tour: [docs/start/tour.md](docs/start/tour.md).

### Running notebooks

- **Spaces and files:** create, list, rename and delete spaces; upload files (all or nothing, with size limits and a per-space quota), organise them in folders, rename, move, download and delete them. Saving a file checks the version it replaces (`If-Match`), so concurrent edits never overwrite each other silently. Another user's space is always `404`.
- **Runs:** start a notebook with parameters (any JSON, up to 1 MiB); a queue with a configured concurrency; one writing run per space, read-only runs beside it; cancel; time limit; idempotent submission (`Idempotency-Key`). Each run executes a snapshot of the notebook taken when it was submitted, on its own copy of the space's files; its changes are written back when it ends, and a conflicting edit made meanwhile is kept beside them.
- **Results:** status (the notebook's fault or the platform's, and whether a retry may help), the failing cell and exception, the value returned with `nbsandbox.output(...)`, resource usage, the executed notebook, a rendered HTML copy, the log, and artifacts (files written to the output folder).
- **Live logs and status:** Server-Sent Events for a run's log, its status, its result and every run in a space, each resumable with `Last-Event-ID`; long-polling with `?wait=`. A slow viewer never slows a run and is never disconnected.
- **Python notebooks only, checked:** a notebook for another kernel is refused with a clear message. A dependency check warns (or, optionally, refuses) when a notebook imports a package the runner image doesn't have; `GET /v1/runtime` lists the image's packages, modules and limits.

### Notebook functions

- **Publish a notebook as a function:** an immutable, numbered version of the notebook and the files it needs; other services call it with JSON and get JSON back ([docs/use/functions.md](docs/use/functions.md)).
- **Contracts:** optional JSON Schemas for input and output in the notebook's metadata or the publish request. Bad input is `400 invalid_parameters` with JSON pointers, before anything runs; an output that breaks the contract fails the call.
- **Streamed output:** a notebook can send its result as items with `nbsandbox.emit(...)`, which callers receive as they are made; progress (`nbsandbox.progress`) and cell starts and ends on request. Items are never dropped silently.
- **Calls run side by side,** each in its own fresh, read-only container.

### APIs

- **REST** under `/v1`, described by an OpenAPI spec (`api/openapi.yaml`, checked against the routes by a test), with a compatibility policy ([docs/reference/http-api.md](docs/reference/http-api.md)).
- **gRPC, gRPC-Web and Connect** on the same port, with the same operations, scopes and errors (`api/proto`); uploads, downloads and streams are streamed. Go clients can import the generated package.
- **Examples:** complete clients in Python and Go (`examples/`).

### Isolation

- **Every run in a fresh container or Pod:** no network, a read-only image, uid 1000 with no capabilities and no privilege escalation, only its own files mounted, and limits on memory, CPU, processes, `/tmp`, time and log size.
- **Docker backend:** nbsandboxd reaches Docker only through a socket proxy that allows a fixed list of calls and bind mounts from the spaces folder only. Runtime `runc` (the default) or **gVisor** (`docker.runtime: runsc`), which handles system calls in user space ([docs/isolation/gvisor.md](docs/isolation/gvisor.md)).
- **Kubernetes backend** (`backend: kubernetes`, [docs/deploy/kubernetes.md](docs/deploy/kubernetes.md)): runs as hardened Pods (meeting the `restricted` Pod Security Standard, no service-account token, no DNS, Guaranteed resources) in a namespace with a deny-all NetworkPolicy. A probe Pod checks at startup and every 10 minutes that nothing is reachable, and workers refuse to run notebooks if anything is (tested with Cilium and Calico, and with kind's own plugin, which doesn't enforce the policy and is refused). Files go in and out through the Kubernetes API, so run Pods need no shared storage or credentials. An optional sandbox RuntimeClass (gVisor, Kata).
- **Isolation reports** generated from the integration suite: [Docker](docs/isolation/isolation-report.md) 49/49; [Linux with Docker Engine](docs/isolation/isolation-report-linux.md), `runc` and gVisor, 49/49 each; [Kubernetes](docs/isolation/isolation-report-kubernetes.md), `runc` and gVisor, 45/45 each.

### Storage and scaling

- **PostgreSQL** for spaces, the file index, runs, events and functions, and as the queue.
- **Object storage** for file contents, run outputs and published versions: S3-compatible stores (RustFS, Ceph, AWS S3, ...) or Azure Blob Storage (Workload Identity, or a connection string). Each content is stored once; renames and moves are index updates; unreferenced contents are cleaned up.
- **API and worker roles** (`role: all | api | worker`, [docs/deploy/scaling.md](docs/deploy/scaling.md)): any number of each share PostgreSQL and object storage. Workers claim runs with leases and fencing tokens; a worker that goes away has its runs queued again or ended as `interrupted`; cancels, live logs and status streams work across nodes. Tested by killing workers, API processes and PostgreSQL mid-run.

### Authentication

- **OpenID Connect bearer tokens** (Entra ID, Keycloak, Okta, Auth0, ...): nbsandbox keeps no user accounts; spaces belong to the caller's ID. Tokens are checked against the issuer's keys (asymmetric algorithms only), issuer, audience and expiry ([docs/auth/overview.md](docs/auth/overview.md)).
- **Scopes per endpoint** (`nbsandbox.read`, `.spaces.write`, `.files.write`, `.runs`, `.functions.invoke`, `.functions.publish`, `.admin`); calls on behalf of users, with the calling application recorded on runs.
- **Quotas per owner** (spaces per caller, space size) and **administration** endpoints to list, reassign and delete any owner's spaces.
- **Basic auth** from a users file, for development and small private hosts; nbsandboxd warns when the repository's demo users are loaded.

### Web editor (local, for development)

- Spaces, files and folders; notebooks edited cell by cell and text files with syntax highlighting, syntax checks, and **completion and hover documentation** from the runner image's packages; runs with parameters and a live log; results; publishing and calling functions from a form built from the contract. Light and dark, down to phone width. Off by default, and with no login: never expose it ([CONTRIBUTING.md](CONTRIBUTING.md#web-ui)).

### Operations

- **Deployment:** production Docker Compose with Caddy (automatic TLS), PostgreSQL and RustFS ([docs/deploy/docker.md](docs/deploy/docker.md)), every service with a read-only root, no capabilities and `no-new-privileges` (checked by `scripts/compose-lint.sh`); a Helm chart and Terraform examples for AKS and existing clusters.
- **Health, readiness and Prometheus metrics**, with example alerts and a Grafana dashboard; graceful shutdown; recovery after Docker or nbsandboxd restarts.
- **Backup and restore** of the database and the object store (`scripts/backup.sh`, [docs/operate/README.md](docs/operate/README.md)).
- **Releases** with signed multi-arch images, SBOMs, a signed Helm chart, and the isolation report for the tagged commit ([docs/project/releasing.md](docs/project/releasing.md)).

### Evidence

- Unit, integration, conformance and fuzz tests; soak tests on one process, a Compose cluster and Kubernetes ([docs/perf/soak-tests.md](docs/perf/soak-tests.md)); a security review with dependency, image and secret scans ([docs/security/review.md](docs/security/review.md)); a threat model ([docs/security/threat-model.md](docs/security/threat-model.md)).

### Known limitations

- **Trusted users:** runs are hardened and tested, but with `runc` they share the host's kernel. Use gVisor or a sandbox RuntimeClass for less trusted users.
- **The web UI has no login** and is a local development tool.
- **No sharing of spaces** between users; no token revocation before expiry; no rate limiting of failed basic-auth logins.
- **Storage quotas are checked** every few seconds while a run writes, not enforced by the filesystem.
- **Starting a run takes 3–5 s** (a fresh container and Python kernel).
- Docker Desktop and kind work for development but aren't reference isolation platforms.
