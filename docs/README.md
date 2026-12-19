[nbsandbox](../README.md) › Docs

# nbsandbox documentation

Every page of the documentation is listed here once, under what you want to do, with the question it answers. Each folder has an index of its own (its `README.md`), and every page starts with a path back up to here.

**Reference files:** the HTTP API's [OpenAPI spec](../api/openapi.yaml) and the [gRPC definitions](../api/proto/nbsandbox/v1/nbsandbox.proto); every setting with its default in [config/settings.yaml](../config/settings.yaml), and the Helm chart's in [values.yaml](../deploy/helm/nbsandbox/values.yaml); complete clients in [examples/](../examples/). The project's [CHANGELOG](../CHANGELOG.md), [ROADMAP](../ROADMAP.md), [CONTRIBUTING](../CONTRIBUTING.md) and [SECURITY](../SECURITY.md) policy are at the repository's root.

## Get started

What nbsandbox does, screen by screen. Index: [start/](start/README.md).

- [Tour: the web editor](start/tour.md): the web editor screen by screen (spaces, editing with completion, a run followed live, publishing a function, a live session, connections, the workers, sharing with people and groups, a space's image and expiry, schedules, previewing a deck, writable connections).
- [Tour: the API](start/tour-api.md): the same things with curl (starting a run, following its log, getting the result, calling a function), the way another service uses nbsandbox.
- [Architecture](start/architecture.md): the parts (nbsandboxd, PostgreSQL, object storage, runner, fetcher, egress gateway), a run from start to end, and how a credential is used while a notebook reads data.

## Use nbsandbox

For people who run notebooks, in the web editor or with scripts. Index: [use/](use/README.md).

- [Spaces and files](use/spaces-and-files.md): creating a space and letting it expire; uploading, editing, moving and deleting its files.
- [Runs](use/runs.md): starting a run of a notebook or a Python script with parameters; what a run gets (limits, files, no network); its statuses; packages.
- [Results and live logs](use/results.md): a finished run's result, outputs and rendered notebook; building documents (decks, Word, Excel, PDF) as artifacts; following the log as it is written.
- [The web UI](use/web-ui.md): what the browser editor can do.
- [Schedules](use/schedules.md): running a notebook or calling a function at set times, as yourself: cron and time zones, what happens when a fire is skipped, waits or is refused, and pausing.
- [Interactive sessions](use/sessions.md): a notebook's live kernel, in the editor or through the API: read-write or read-only files, limits, usage.
- [Sharing a space](use/sharing.md): roles (read, write, owner), what sharing trusts, and each member reading data with their own connections.
- [A space's own packages](use/packages.md): adding Python packages with a requirements.txt, how the package set is built, and the operator's settings.
- [Choosing an image](use/images.md): the runner images a space can run in, setting a space's image, and what is refused.
- [Behind an agent app](use/agent-apps.md): one space per conversation, with an expiry, deleted when the conversation ends; what keeps a space alive; sizing.

## Call it from code

For services, scripts and AI agents that call nbsandbox. Index: [api/](api/README.md).

- [The HTTP API](api/overview.md): start here: authentication, IDs, errors, lists, the endpoint overview, viewing the spec, and the compatibility policy.
- [Spaces and files](api/spaces-and-files.md): setting up a space and its files, editing a file without overwriting someone else's changes, organising files, sharing.
- [Runs](api/runs.md): running a notebook and collecting its outputs, publishing and calling it, and which progress stream to use.
- [Schedules](api/schedules.md): creating, changing, pausing and firing schedules; their fires and the runs they started.
- [Sessions and connections](api/sessions-and-connections.md): opening a notebook's session and talking to its kernel; creating and binding connections.
- [Errors and retries](api/errors.md): every error code, which ones to retry, and retrying safely with an Idempotency-Key.
- [gRPC](api/grpc.md): the same operations over gRPC, gRPC-Web and Connect, and the services and their RPCs.
- [Publishing a function](api/functions.md): a notebook as a versioned function: writing the notebook, its input and output contract, publishing.
- [Calling a function](api/functions-call.md): invoking a function and reading its result, streamed output, status events, and the examples.
- [MCP for AI agents](api/mcp.md): nbsandbox-mcp: its tools, running it locally for one agent or shared for a team, and its scopes.

## Connect data

Reading databases, object storage and HTTP APIs where the data lives. Index: [connect/](connect/README.md).

- [Overview](connect/overview.md): what a connection is, where its credential goes, what a run can and can't reach, and what a notebook sees when something fails.
- [Create a connection](connect/create.md): every type and its settings (PostgreSQL, MySQL, SQL Server, S3-compatible, Azure Blob Storage, HTTP), and encryption.
- [Use a connection](connect/use.md): names in a space and environments, querying from a notebook, and reading in runs, sessions and function calls.
- [Call an HTTP API](connect/http-apis.md): calling an API from notebook code through the fetcher, which adds the credential: paths, auth, OAuth 2.0, errors.
- [Write to a source](connect/writes.md): making a connection writable, the grants to give the source, appending rows (once, on a key), upserting, creating tables and writing files from a notebook, retries and what is recorded.
- [Per-run credentials](connect/per-run-credentials.md): passing a user's own token with each run, and connections the operator defines for every space.
- [Turning connections on](connect/setup.md): for operators: settings, the egress gateway and the fetchers, on Kubernetes (Helm) and on Docker.
- [Vault or OpenBao](connect/vault.md): for operators: keeping connections' secrets in Vault or OpenBao, and its roles and policies.

## Sign-in and access

Tokens, scopes, identity providers, quotas and administration. Index: [auth/](auth/README.md).

- [Authentication](auth/overview.md): bearer tokens and basic auth, how a token is checked, and calling on behalf of a user (token exchange).
- [Scopes](auth/scopes.md): the scopes, and which endpoints each one allows.
- [Identity providers](auth/identity-providers.md): configuring OpenID Connect: settings, Entra ID, Keycloak, and troubleshooting a refused token.
- [Groups](auth/groups.md): granting roles in shared spaces to an identity provider's groups or users.yaml groups: `groups_claim`, Entra ID (object IDs, overage), Keycloak's mapper, and checks without a request (`groups_max_age`).
- [Revocation, sign-in limits and quotas](auth/limits.md): revoked tokens (introspection), locking out failed sign-ins, and quotas per owner.
- [Administration](auth/admin.md): the admin endpoints: every owner's spaces and runs, moving a space, draining, the audit log.
- [Web UI sign-in](auth/web-ui-sign-in.md): serving the web UI with sign-in: the OIDC flow, its settings and sessions, sign-out, serving it, and setting up Keycloak or Entra ID.

## Deploy

Installing nbsandbox on one server, on Kubernetes, or on several machines. Index: [deploy/](deploy/README.md).

- [One server with Docker](deploy/docker.md): from a fresh Linux server to nbsandbox behind HTTPS with Docker Compose, step by step.
- [nbsandbox on Kubernetes](deploy/kubernetes.md): runs as Pods: what a run Pod looks like, which clusters work, supported versions, the network probe, what each feature needs.
- [Installing on Kubernetes](deploy/kubernetes-install.md): the Helm chart, the Terraform examples (AKS), and trying it locally on kind.
- [Object storage](deploy/object-storage.md): nbsandbox's own store for file contents: what it holds, how nbsandboxd signs in (cloud identity, a Kubernetes Secret, environment variables), permissions, rotating a key.
- [Scaling out](deploy/scaling.md): API and worker roles on several machines: how they talk, tested failures, requirements.
- [Check your deployment](deploy/check-deployment.md): running the isolation, resource and failure checks against your own deployment.

## Operate

Running a deployment day to day. Index: [operate/](operate/README.md).

- [Monitoring](operate/monitoring.md): health and readiness, metrics, and the example alerts.
- [The audit log](operate/audit-log.md): what is recorded, where, for how long, and how to read it.
- [Backup and restore](operate/backup.md): what to back up, how, and a restore drilled end to end.
- [Upgrading](operate/upgrade.md): an upgrade step by step, draining first, and a new runner image.
- [Capacity and run sizes](operate/capacity.md): how big a host or worker must be, the run sizes users can choose, and the cleanup that deletes old runs and expired spaces.
- [Images](operate/images.md): offering more runner images: the catalog, building an image FROM the runner, runtimes and trust, pulling, disk.
- [Operating connections](operate/connections.md): the keys, the egress gateway, the fetcher image and HTTP APIs, in operation.
- [Operating sessions](operate/sessions.md): what interactive sessions need from a deployment, and how they behave across restarts and drains.
- [Operating schedules](operate/schedules.md): which processes fire them, exactly once across API nodes, restarts, settings, and acting without a token.
- [Runbooks](operate/runbooks.md): what to do when an alert fires or something breaks: nbsandboxd or Docker down, a full disk, a runaway run, a backlog.

## Security and isolation

What nbsandbox protects against, how runs are isolated, and what the tests observed. Index: [security/](security/README.md) and [isolation/](isolation/README.md).

- [Threat model](security/threat-model.md): what is protected, from whom, the trust boundaries, and each threat with its mitigation and test.
- [Security review](security/review.md): the review of each release: dependencies and images, memory safety, input handling, fuzzing, and how to repeat it.
- [gVisor](isolation/gvisor.md): running notebooks under gVisor (runsc): installing it, the results, how runs differ, reproducing them.
- [Isolation report: Docker](isolation/isolation-report.md): every isolation, resource and failure check on Docker, and what it observed (make report).
- [Isolation report: Linux](isolation/isolation-report-linux.md): the same on Linux with Docker Engine, runc and gVisor side by side (the weekly CI run).
- [Isolation report: Kubernetes](isolation/isolation-report-kubernetes.md): the same on Kubernetes (kind with Cilium), runc and gVisor, plus connections (the weekly CI run).

## Performance

Measured numbers behind the capacity guidance. Index: [perf/](perf/README.md).

- [Runs, logs and sessions](perf/runs-and-sessions.md): starting a run, several at once, live logs, package sets, sessions, and a run's footprint.
- [Reading external data](perf/fetchers.md): what a fetcher costs: memory, query times and throughput, for SQL and for HTTP APIs.
- [Soak tests](perf/soak-tests.md): long runs of mixed notebooks and sessions: each soak's stack, duration and results.

## Project and design history

Releasing, and the plans each feature was built from. Index: [project/](project/README.md).

- [Releasing](project/releasing.md): versions, the release checklist, and security fixes.
- [Design: interactive mode](project/plan-interactive.md): sessions (v0.3.0): the design, the spike, research on other tools, decisions.
- [Design: custom packages per space](project/plan-space-packages.md): package sets built from a space's requirements.txt: the build, when it runs, security.
- [Design: signing in to the web UI](project/plan-web-login.md): the web UI's OIDC sign-in: modes, the flow, sessions, CSRF, serving it.
- [Design: audit log and admin operations](project/plan-audit-admin.md): what the audit log records, and the administrators' operations.
- [Design: data outside nbsandbox](project/plan-data-access.md): connections, secrets, fetchers and the egress gateway: the design, the spike, research, decisions.
- [Design: shared spaces](project/plan-shared-spaces.md): roles, names per member, the API and the web UI for sharing a space.
- [Design: the compute view](project/plan-compute-view.md): workers and usage samples, and how users see them.
- [Design: v0.6](project/plan-v0.6.md): session scopes, spaces for automation, run limits, per-run credentials, the operator's connections, run sizes, packages on Kubernetes.
- [Design: scheduled runs](project/plan-scheduled-runs.md): running a notebook or function on a cron schedule, as the user who made it: firing once, skipping, missed fires, access checks.
- [Design: writes to external sources](project/plan-writes.md): writing results back to databases and object storage through connections: writable connections and their targets, who can write, the notebook calls, retries, audit and limits; keyed appends and upserts; creating tables.
- [Design: bring your own image](project/plan-images.md): images an operator offers beside the runner image, built `FROM` it: the catalog, choosing one per space, runtimes and trust, the contract.
