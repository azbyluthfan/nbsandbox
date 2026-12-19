[Docs](../README.md) › [Architecture](README.md) › Design decisions

# Design decisions

The decisions that shape nbsandbox, one line each: what was chosen, why, and what it was chosen over. Each links to the design document that argues it in full ([design/](../design/README.md)), or to the page that explains its result. A decision that changed says what replaced it.

## The platform

| Decision | Why | Instead of | Where |
|---|---|---|---|
| **One Go binary, `nbsandboxd`**, with roles (`api`, `worker`, `all`) to split across machines | one thing to build, ship and upgrade; a single server runs everything, a larger deployment splits API and workers | separate services from the start | [scaling out](../deploy/scaling.md), [runs and workers](runs.md#roles) |
| **PostgreSQL is the index and the queue** (`FOR UPDATE SKIP LOCKED`, leases and fencing tokens) | exactly-once claiming and failover without another moving part | a message broker | [runs and workers](runs.md#leases-and-fencing-tokens) |
| **File contents in object storage, stored once by their SHA-256** | spaces, outputs and bundles share contents; the database stays small | files on a shared volume | [where data lives](storage.md) |
| **Isolation behind one `Backend` interface**, Docker and Kubernetes, each passing the same conformance suite | one product on a laptop and on a cluster; a new backend (Firecracker) must pass the same checks | a backend per product | [isolation](isolation.md#the-backend-interface) |
| **A run gets no network** | a notebook can't exfiltrate or reach internal services; data comes through its fetcher | an egress allow-list on the run itself | [overview](overview.md#a-run-start-to-end), [threat model](../security/threat-model.md) |
| **Calls take seconds, with no warm pool**: a fresh container and kernel per run (about 2.5 s for a small call) | every run starts clean; a pool waits until a caller needs under 1 s | pre-started kernels | [ROADMAP](../../ROADMAP.md) (fast starts) |
| **No completion webhooks**: status streams and long-polling tell a caller when a run ends | no outbound calls from nbsandboxd, no delivery guarantees to keep | webhooks | [ROADMAP](../../ROADMAP.md) (won't do) |

## Data and credentials

| Decision | Why | Instead of | Where |
|---|---|---|---|
| **Mediated access:** a fetcher beside the run reads the source with the credential; the notebook never gets it | a hostile notebook can use the data while it runs but can't take the credential away | handing the notebook the credential (injected mode, kept for clients that need it) | [data access design](../design/data-access.md#two-modes-mediated-and-injected) |
| **The fetcher in Python with DuckDB 1.5 and plain Arrow Flight** | one engine for databases, buckets and files; Flight streams Arrow to the notebook | Flight SQL; DuckDB 2.0 (slower, its Python API changed) | [data access design](../design/data-access.md#the-fetcher) |
| **One egress gateway, with each run's endpoints in a signed token** | plain NetworkPolicy is enough on every cluster, and Docker uses the same path | per-run network policies to each source | [data access design](../design/data-access.md#egress-on-aks-and-on-premises) |
| **Connections belong to a user; spaces give them names per environment** | the same notebook reads dev or prod; sharing a space never shares a credential | connections owned by a space | [data access design](../design/data-access.md#spaces-names-and-environments) |
| **Secrets in the operator's provider**: Kubernetes Secrets, Vault or OpenBao; a built-in sealed store for small installs | credentials stay where the organisation already manages them | a store of nbsandbox's own only | [data access design](../design/data-access.md#secrets), [Vault](../connect/vault.md) |
| **A credential per run** for APIs that act as the user | a user's own token reaches the source for that run only | a shared service credential | [v0.6 design, V4](../design/v0.6.md#v4-a-credential-per-run) |
| **Writes only through a writable connection, to the targets it lists** (tables, schemas, a folder), done by the fetcher | the source's own grants and the list both limit a run; each write is recorded | SQL writes from the notebook | [writes design](../design/writes.md#w2-a-writable-connection) |
| **Retries write once**: keyed appends and upserts on a key the table enforces | a retried run doesn't add its rows twice | appends without a key (refused) | [writes design](../design/writes.md#u2-the-key-the-table-enforces) |
| **Creating a table never drops or alters one**, and does nothing when an identical table is there | safe to retry; nothing a run creates can destroy data | create-or-replace | [writes design](../design/writes.md#c2-a-table-already-there) |

## People and access

| Decision | Why | Instead of | Where |
|---|---|---|---|
| **Roles `read`, `write`, `owner` per space**; no access answers `404`, too low a role `403` | simple to reason about; a space's existence isn't leaked | per-file permissions | [shared spaces design](../design/shared-spaces.md#roles) |
| **Each member reads data with their own connections** under the space's names | sharing a space shares the work, not anyone's access to data | the creator's connections for everyone | [shared spaces design](../design/shared-spaces.md#names-per-member) |
| **Groups from the identity provider's claim**, kept as last seen for background work and trusted for 24 hours | a team's members get access as they join; schedules don't keep a leaver's access | syncing groups from the directory | [shared spaces design](../design/shared-spaces.md#groups), [groups](../auth/groups.md) |
| **The web UI signs in as a backend for the browser**: tokens stay server-side, the browser holds a session cookie | no token reaches the browser | tokens in the browser | [web UI sign-in design](../design/web-login.md#how-it-fits-with-oidc) |
| **An audit log in PostgreSQL**, with admin operations recorded like any other | one place to look, kept with the data it describes | a log shipped elsewhere only | [audit design](../design/audit-admin.md#audit-log) |
| **Spaces can expire when unused** | an agent app makes one space per conversation and nothing lingers | manual cleanup | [agent apps](../use/agent-apps.md) |

## Runs, sessions and images

| Decision | Why | Instead of | Where |
|---|---|---|---|
| **Sessions talk to the kernel over the container's stdio** | works the same under Docker, gVisor and Kubernetes, with no ports or socket files | a port or a Unix socket per session | [sessions design](../design/sessions.md#decisions-for-review) |
| **One read-write session or file-changing run per space at a time**; read-only ones run beside it | changes written back never race | merging concurrent changes | [sessions](sessions.md#read-write-read-only-and-the-write-lock) |
| **A schedule's runs act as its creator** and fire once across API nodes; a fire is skipped while the previous run goes | the creator's role and bindings apply, and nothing runs twice | a service identity for schedules | [scheduled runs design](../design/scheduled-runs.md#s2-who-a-scheduled-run-acts-as) |
| **A space's packages are a package set, built from wheels and mounted**, off by default | no image builds per space; nothing compiled from source | a derived image per space | [packages design](../design/space-packages.md#decisions-agreed-2026-11-15) |
| **Run sizes from the operator's list**; a Docker worker counts its runs' memory | a run asks for what it needs without overcommitting a host | one size for every run | [capacity](../operate/capacity.md), [v0.6 design, V9](../design/v0.6.md#v9-run-sizes) |
| **More runtimes as an operator's image catalog**, built `FROM` the runner image, pinned by digest, chosen per space; gVisor or a sandbox unless trusted | teams get the software they need without nbsandbox growing to hold it all | users naming any image; installing the runner into any image | [images design](../design/images.md) |

## Where to go next

- [Architecture overview](overview.md): the parts and a run from start to end.
- [Design documents](../design/README.md): each feature's plan, with its research and the decisions above in full.
- [Threat model](../security/threat-model.md): what each of these protects, and how it is tested.
