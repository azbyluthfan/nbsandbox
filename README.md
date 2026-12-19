# nbsandbox

Run Jupyter notebooks headless, each in its own isolated sandbox, with live logs and results over an API.

`nbsandboxd` is a self-hosted Go service:
- **Spaces:** you upload a notebook and its data files to a **space**.
- **Runs:** you start a **run**, with parameters if you like, and watch its console output live over Server-Sent Events.
- **Results:** when it finishes you get the status, the failing cell if any, resource usage, the executed notebook, a rendered HTML copy, and the files it wrote.
- **Functions:** publish a notebook as a versioned function that other services call with JSON and get JSON back, items streamed as they are produced ([docs/use/functions.md](docs/use/functions.md)).
- **Two APIs, one model:** REST with an OpenAPI spec, and gRPC (Connect) for the same operations.
- **For AI agents:** an MCP server (`nbsandbox-mcp`) lets Claude and other agents write notebooks, run them in the sandbox and read the results, as their user ([docs/reference/mcp.md](docs/reference/mcp.md)).
- **Web editor:** browse spaces, edit notebooks and files with completion from the runner's packages, run, follow the log, see charts and maps in the results, preview images, PDFs, workbooks and decks, and see Markdown (with diagrams) and HTML (with interactive charts) rendered. Users sign in with your identity provider (or a users file) ([docs/auth/web-ui-sign-in.md](docs/auth/web-ui-sign-in.md)).
- **Interactive sessions:** run a notebook's cells one by one in a live kernel, as in Jupyter, with a run's isolation. Completion comes from the real objects (`df.` lists a DataFrame's columns). In the editor, or over a WebSocket of Jupyter messages ([docs/use/sessions.md](docs/use/sessions.md)).
- **A space's own packages:** a `requirements.txt` is built once into a package set the space's runs import, with no network in the runs ([docs/use/packages.md](docs/use/packages.md)).
- **Data where it lives:** notebooks query PostgreSQL, MySQL, SQL Server, S3-compatible storage and Azure Blob Storage by names their space defines (`nbsandbox.sql("SELECT … FROM crm.orders")`), and call HTTP APIs (`nbsandbox.http("events").get("orders")`), per environment (dev, prod), never seeing a host or a password: a fetcher of the run's own reads for it and adds the credentials ([docs/connect/overview.md](docs/connect/overview.md)). Through a connection its owner makes writable, a notebook also appends rows to a table or writes a file to a folder ([docs/connect/writes.md](docs/connect/writes.md)).
- **Scheduled runs:** a notebook or a published function runs on a cron schedule, as the user who made it, with each fire recorded ([docs/use/schedules.md](docs/use/schedules.md)).
- **Python scripts:** a space's `.py` file runs, publishes as a function and is scheduled like a notebook ([docs/use/runs.md](docs/use/runs.md#python-scripts)).
- **Shared spaces:** a space's creator grants others `read`, `write` or `owner`; every member sees the space's runs, and each reads data with their own connections under the space's names ([docs/use/sharing.md](docs/use/sharing.md)).
- **For operators:** an audit log of every change and download, administrators who can list and stop any run, and draining before maintenance ([docs/operate/audit-log.md](docs/operate/audit-log.md)).

Every run executes in a **fresh, locked-down container or Pod**. Code in one space can't see another space's files, processes or memory, can't reach the network, and can't use up another run's resources. An automated test suite checks each of these and writes a report: Docker ([report](docs/isolation/isolation-report.md)), Linux with Docker Engine with `runc` and gVisor side by side ([report](docs/isolation/isolation-report-linux.md)), and Kubernetes ([report](docs/isolation/isolation-report-kubernetes.md)).

> **Status:** v0.7, pre-1.0: the API is versioned (`/v1`) and follows the compatibility policy in [docs/reference/http-api.md](docs/reference/http-api.md#compatibility-policy), but expect changes between minor versions. See [Limitations](#limitations).

**See it working:** [docs/start/tour.md](docs/start/tour.md) walks through the web editor and the API step by step, with a screenshot or the real output of each step.

## Why

Running other people's notebooks on a shared server usually means trusting them a lot or building a sandbox yourself. nbsandbox is that sandbox, kept small:
- **A Go service, PostgreSQL, and object storage.** No message queue. One process does everything on a laptop; the same binary splits into API and worker processes on several machines or in Kubernetes.
- **One model, two backends.** Runs are Docker containers (the default, with `runc` or gVisor) or Kubernetes Pods (with a deny-all NetworkPolicy and an optional sandbox RuntimeClass).
- **Isolation that is tested,** not just configured: every control has a check, and the reports show what each check observed.

## How it works

```
client ──HTTPS──> nbsandboxd (API) ───────┐
                    │                      │  PostgreSQL: spaces, runs, events, queue
                    │                      │  object storage (S3, Azure Blob): file contents and results
                    ▼                      │
              nbsandboxd (worker) ─────────┘
                    │
        Docker (through an allowlisting socket proxy)   or   Kubernetes API
                    │                                          │
        one container per run                       one Pod per run
        runc or gVisor (runsc)                      deny-all NetworkPolicy, optional RuntimeClass
        no network, read-only image, non-root, no capabilities, limits, only its own files
```

- **API and workers:** one process can be both (`role: all`), or run them separately and scale each ([docs/deploy/scaling.md](docs/deploy/scaling.md)). Workers claim queued runs from PostgreSQL, with leases so a run whose worker dies is taken over.
- **Runner image:** Python 3.13 with papermill, the data-science packages listed by `GET /v1/runtime`, and libraries for building decks, Word documents, workbooks and PDFs ([docs/use/results.md](docs/use/results.md#building-documents)). A space can add its own packages ([docs/use/packages.md](docs/use/packages.md)), or you build your own image for everyone.
- **Files:** contents live in object storage (RustFS, Ceph, AWS S3, Azure Blob), each stored once. A run works on its own copy, and its changes are written back with conflict checks.
- **Reading data where it lives:** a space names your databases, buckets and APIs (PostgreSQL, MySQL, SQL Server, S3-compatible storage, Azure Blob Storage, HTTP), and notebooks query them with `nbsandbox.sql(...)` or call them with `nbsandbox.http(...)`. A run never sees a credential: a fetcher container or Pod beside it holds them and reads the sources through an egress gateway, only the endpoints that run may reach ([docs/connect/overview.md](docs/connect/overview.md)). Through writable connections, the same fetcher writes a run's results back ([docs/connect/writes.md](docs/connect/writes.md)).
- **Interactive sessions** keep a notebook's kernel alive between cells, in the web editor or over the API ([docs/use/sessions.md](docs/use/sessions.md)); **published functions** let a service call a notebook ([docs/use/functions.md](docs/use/functions.md)).
- **Compute:** `GET /v1/workers` and the web UI's Compute page show the workers and how busy each is; a run's page charts its memory, CPU and disk writes ([docs/deploy/scaling.md](docs/deploy/scaling.md)).

## Quickstart (local, Docker Desktop or Linux)

Needs Docker, Go 1.27.5+, `make`, `curl` and `jq`.

```bash
git clone https://github.com/azbyluthfan/nbsandbox.git && cd nbsandbox
make runner-image      # build the runner image (a few minutes the first time)
make up                # API on http://127.0.0.1:8080, web UI on http://127.0.0.1:8090
```

On Linux, add `DOCKER_GID=$(getent group docker | cut -d: -f3)` to `make up`. Then try a run as the demo user:

```bash
export NBSANDBOX_URL=http://127.0.0.1:8080 NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=alice-dev-password
ID=$(scripts/nbsandbox.sh spaces create demo | jq -r .id)
scripts/nbsandbox.sh files upload "$ID" tests/workloads/smoke.ipynb
RUN=$(scripts/nbsandbox.sh runs start "$ID" smoke.ipynb | jq -r .id)
scripts/nbsandbox.sh runs follow "$ID" "$RUN"
```

You can also run `make seed`, which fills the stack with example spaces, notebooks, data, runs and a published function, then open http://127.0.0.1:8090, pick `alice` and the **Sales analysis** space, open a notebook and press **Run**. In the dev stack the web UI has no sign-in (deployments sign people in: [docs/auth/web-ui-sign-in.md](docs/auth/web-ui-sign-in.md)). The demo users' passwords are public: nbsandboxd warns at startup when they are loaded.

Stop with `make down`. `make report` runs the isolation suite on your machine and writes `docs/isolation/isolation-report.md`.

**On Kubernetes, locally:** `make k8s-up` starts a kind cluster with Cilium inside Docker and deploys the Helm chart (API on the same port). Add `K8S_RUNTIME_CLASS=gvisor` to run notebooks under gVisor.

## Production

| Where | Guide |
|---|---|
| One Linux server, Docker Compose, Caddy for TLS | [docs/deploy/docker.md](docs/deploy/docker.md) |
| Kubernetes (Helm chart; Terraform example for AKS) | [docs/deploy/kubernetes-install.md](docs/deploy/kubernetes-install.md) |
| Several machines without Kubernetes | [docs/deploy/scaling.md](docs/deploy/scaling.md) |
| Stronger isolation with gVisor | [docs/isolation/gvisor.md](docs/isolation/gvisor.md) |
| Sign-in with your identity provider (OpenID Connect) | [docs/auth/identity-providers.md](docs/auth/identity-providers.md) |
| Monitoring, backups, upgrades, runbooks | [docs/operate/README.md](docs/operate/README.md) |
| More Python packages for a space (`requirements.txt`) | [docs/use/packages.md](docs/use/packages.md) |
| Reading databases and object storage (connections, Vault) | [docs/connect/setup.md](docs/connect/setup.md) |

## Limitations

Read [docs/security/threat-model.md](docs/security/threat-model.md) before deploying. In short:
- **Users are trusted** not to attack the platform on purpose. Runs are hardened and tested, but with `runc` they share the host's kernel. For less trusted users, run notebooks under gVisor ([docs/isolation/gvisor.md](docs/isolation/gvisor.md)) or another sandbox RuntimeClass on Kubernetes.
- **Python notebooks only.** Runs use the Python 3 kernel; a notebook written for another kernel (R, Julia, …) is refused when you run or publish it.
- **No network in runs.** Notebooks can't `pip install`, and reach outside data only through their connections ([docs/connect/overview.md](docs/connect/overview.md)): databases, object storage, and HTTP APIs called through the run's fetcher, which adds the credential. A space's `requirements.txt` can add packages (wheels from the package index, built once into a set the space's runs import) when the operator turns it on, on Docker and Kubernetes ([docs/use/packages.md](docs/use/packages.md)); otherwise build a runner image with the packages you need.
- **Authentication:** bearer tokens from any OpenID Connect provider, or basic auth from a users file, with revocation, a limit on failed sign-ins, and a web UI sign-in. Spaces can be shared by caller ID ([docs/use/sharing.md](docs/use/sharing.md)); not yet with an identity provider's groups.
- **No widgets or `input()` in sessions:** an interactive session's kernel can't ask for input, and ipywidgets and other JavaScript outputs show as text.
- **Reference platforms:** the isolation reports that count are Linux with Docker Engine and your own Kubernetes cluster. Docker Desktop and kind work for development.

## Documentation

[docs/README.md](docs/README.md) is the index: every page, grouped by what you want to do, with the question each one answers. Each folder has its own index:

| Folder | For |
|---|---|
| [docs/start/](docs/start/README.md) | Concepts, and a guided tour, screen by screen, of the web editor and the API |
| [docs/architecture/](docs/architecture/README.md) | How it is built: the parts, runs and workers, sessions, storage, isolation, and the design decisions |
| [docs/use/](docs/use/README.md) | One page per task (spaces and files, runs, results, functions, sessions, schedules, sharing, packages, images), each in the web UI and with the API |
| [docs/reference/](docs/reference/README.md) | The HTTP API and [api/openapi.yaml](api/openapi.yaml), gRPC, MCP for AI agents, the notebook library, errors, scopes, settings |
| [docs/connect/](docs/connect/README.md) | Reading databases, object storage and HTTP APIs where the data lives, and writing results back |
| [docs/auth/](docs/auth/README.md) | Tokens, identity providers, groups, quotas, administration, web UI sign-in |
| [docs/deploy/](docs/deploy/README.md) | Installing it: one server, Kubernetes, several machines, checking a deployment |
| [docs/operate/](docs/operate/README.md) | Running it: monitoring, the audit log, backups, upgrades, capacity, images, runbooks |
| [docs/security/](docs/security/README.md), [docs/isolation/](docs/isolation/README.md) | What nbsandbox protects against, gVisor, and what the isolation tests found |
| [docs/perf/](docs/perf/README.md) | Performance measurements and soak tests |
| [docs/design/](docs/design/README.md) | The plans each feature was built from |
| [docs/project/](docs/project/README.md), [CHANGELOG.md](CHANGELOG.md), [ROADMAP.md](ROADMAP.md) | Releasing, versions and what's next |
| [examples/](examples/) | Complete clients (Python, Go) that run a notebook and call a function |

## Contributing

See [CONTRIBUTING.md](CONTRIBUTING.md). Every commit must be signed off (Developer Certificate of Origin).

## Security

Please report vulnerabilities privately. See [SECURITY.md](SECURITY.md).

## Licence

Apache License 2.0. See [LICENSE](LICENSE) and [NOTICE](NOTICE).
