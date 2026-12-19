[Docs](../README.md) › [Reference](README.md) › Settings

# Settings

nbsandboxd reads one settings file, then `NBSANDBOX_*` environment variables, and checks the result before it starts. Every setting has a default. The full list, each key with its default and a comment, is [config/settings.yaml](../../config/settings.yaml); the Helm chart's values are in [values.yaml](../../deploy/helm/nbsandbox/values.yaml). This page says how the pieces fit together and where each section is explained.

## How configuration works

**The settings file** is YAML, at the path given by `nbsandboxd serve -config <path>` or `NBSANDBOX_CONFIG`. Without one, nbsandboxd uses the defaults and the environment alone. An empty file means every default. **An unknown key is an error**, so a typo stops the service instead of being ignored.

**Precedence,** lowest to highest:

1. the built-in defaults (the values in `config/settings.yaml`);
2. the settings file;
3. `NBSANDBOX_*` environment variables. An empty variable counts as unset.

**Environment variables** cover the settings most often set per deployment, and every secret: `NBSANDBOX_DATABASE_URL`, `NBSANDBOX_S3_SECRET_KEY`, `NBSANDBOX_CONNECTIONS_MASTER_KEY`, `NBSANDBOX_GATEWAY_KEY`, `NBSANDBOX_SESSIONS_SECRET` and the client secrets belong there, not in the file. Not every key has a variable: the header of `config/settings.yaml` lists them by section, and each key's comment names its variable.

- **Durations** are Go durations: `90s`, `10m`, `720h` (no `d`).
- **Sizes** take units: `512MiB`, `1GiB`.
- **Lists** (`NBSANDBOX_CONNECTIONS_ALLOWED`, `NBSANDBOX_PACKAGES_ALLOWED`, `NBSANDBOX_TRUSTED_PROXIES`, `NBSANDBOX_OIDC_ID_CLAIMS`) are comma-separated; `NBSANDBOX_UI_OIDC_SCOPES` takes commas or spaces.
- **Booleans** are `true` or `false`.
- **`NBSANDBOX_DOCKER_HOST`** falls back to `DOCKER_HOST`. **`NBSANDBOX_OIDC_ISSUER`** turns token authentication on.

**On Kubernetes, the Helm chart writes the settings file** into a ConfigMap from its values, under their own camelCase names (`runs.memory` becomes `limits.memory`, `worker.concurrency` becomes `runs.concurrency`, `uploads.maxFile` becomes `uploads.max_file`), and sets `NBSANDBOX_CONFIG` to it. It fixes some keys itself (`listen`, `data_dir`, `users_file`, `backend: kubernetes`) and passes secrets as variables from Kubernetes Secrets. For a setting the chart has no value for, use `extraSettings`, with the settings file's own keys, merged under the chart's (the chart's keys win); `extraEnv` adds more `NBSANDBOX_*` variables to every process. See [installing on Kubernetes](../deploy/kubernetes-install.md).

**On Docker Compose,** the settings file is `/etc/nbsandbox/settings.yaml`, and `deploy/.env` sets the variables for secrets and storage, which override it ([deploying with Docker](../deploy/docker.md#4-configure)).

**What is checked at startup.** nbsandboxd validates the whole configuration before it opens anything, and reports every problem at once; any problem stops the service. Among the checks:

- `database_url` is a `postgres://` URL with a host; the storage's endpoint and bucket (or container) are set; `data_dir` is an absolute path.
- Someone can sign in: basic auth on, or an OIDC provider set; `users_file` is set while basic auth or the web UI needs it.
- Every limit is within its range (`limits.memory` at least 128 MiB, `limits.tmp_size` below it, `runs.max_output` from 1 KiB to 64 MiB, and so on), and `limits.default_size` names one of `limits.sizes`.
- Settings that need each other: `kubernetes.namespace` with the Kubernetes backend; `connections.secrets.master_key` as 32 random bytes for the built-in store; packages on Kubernetes only with connections on (builds go through the egress gateway); a web UI without sign-in on loopback only.
- Catalog images pinned by digest, from `images.allowed_registries`, and run in a sandbox unless trusted.

After the settings, startup checks the data folder is writable, then connects to PostgreSQL and object storage. For a Docker host, `scripts/preflight.sh` checks Docker, cgroup v2, the runner image and file permissions before the first start ([preflight](../deploy/docker.md#6-preflight)).

## The sections

Each row is a top-level key of `config/settings.yaml`. The main keys are named; the file has the rest.

| Section | What it controls | Main keys | Explained in |
|---|---|---|---|
| `listen`, `shutdown_grace`, `log_level` | the API's address; how long to wait for active runs on SIGTERM; the log level (`debug`, `info`, `warn`, `error`) | | [operate/upgrade.md](../operate/upgrade.md) |
| `role`, `worker_id` | what this process does: `all`, `api` or `worker`, and the worker's unique name in run leases | | [deploy/scaling.md](../deploy/scaling.md) |
| `data_dir` | the host folder for the working copies of active runs, not backed up; the same absolute path on the host and in the container | | [operate/backup.md](../operate/backup.md), [deploy/docker.md](../deploy/docker.md#2-prepare-the-host) |
| `users_file` | the `users.yaml` for basic auth and the web UI's sign-in form | | [deploy/docker.md](../deploy/docker.md#3-add-users) |
| `database_url` | PostgreSQL: spaces, the file index, runs, functions (required; set it as `NBSANDBOX_DATABASE_URL`) | | [operate/backup.md](../operate/backup.md) |
| `storage` | object storage for file contents, run outputs, function versions and package sets | `kind`, `s3.*`, `azure.*` | [deploy/object-storage.md](../deploy/object-storage.md) |
| `backend` | what runs start as: Docker containers or Kubernetes Pods | | [deploy/kubernetes.md](../deploy/kubernetes.md) |
| `docker` | the Docker host, the runtime (`runsc` for gVisor) and the runner image | `host`, `runtime`, `image` | [isolation/gvisor.md](../isolation/gvisor.md), [operate/upgrade.md](../operate/upgrade.md#runner-image) |
| `kubernetes` | where run Pods go and how: namespace, RuntimeClass, node selector, tolerations | `namespace`, `runtime_class`, `node_selector`, `tolerations`, `probe_targets` | [deploy/kubernetes.md](../deploy/kubernetes.md) |
| `images` | more runner images a space can pick by name, and the registries they may come from | `allowed_registries`, `catalog` | [operate/images.md](../operate/images.md) |
| `limits` | each run's memory, CPUs, processes, `/tmp`, log and time; the run sizes callers may choose | `memory`, `cpus`, `pids`, `tmp_size`, `log_cap`, `timeout`, `sizes`, `default_size` | [operate/capacity.md](../operate/capacity.md#run-sizes), [use/runs.md](../use/runs.md#what-a-run-gets) |
| `uploads` | the largest file, and each space's quota | `max_file`, `max_space` | [use/spaces-and-files.md](../use/spaces-and-files.md) |
| `quotas` | per-owner limits on spaces, runs and function calls, with exceptions per caller ID | `max_spaces`, `max_runs`, `max_calls`, `owners` | [auth/limits.md](../auth/limits.md#quotas-per-owner) |
| `runs` | how many runs a worker runs at once, its memory for them, retention, leases, the largest parameters and output | `concurrency`, `worker_memory`, `retention`, `lease`, `max_parameters`, `max_output`, `cleanup_every` | [operate/capacity.md](../operate/capacity.md), [use/runs.md](../use/runs.md) |
| `spaces` | expiring spaces: the default expiry and the longest allowed | `default_expiry`, `max_expiry` | [operate/capacity.md](../operate/capacity.md#the-cleanup-and-expiring-spaces), [use/spaces-and-files.md](../use/spaces-and-files.md#expiry) |
| `functions` | whether a function needs input and output schemas | `require_schemas` | [use/functions.md](../use/functions.md#the-contract) |
| `schedules` | whether schedules fire, the shortest interval, how many per space and per creator | `enabled`, `min_interval`, `max_per_space`, `max_per_creator` | [operate/schedules.md](../operate/schedules.md) |
| `audit` | the audit log: on or off, retention, whether downloads are recorded | `enabled`, `retention`, `downloads` | [operate/audit-log.md](../operate/audit-log.md) |
| `sessions` | interactive sessions: idle and total time, per user and per worker, write-back, and the internal listener API nodes reach workers on | `enabled`, `idle`, `max`, `per_user`, `per_worker`, `listen`, `address`, `secret` | [operate/sessions.md](../operate/sessions.md), [use/sessions.md](../use/sessions.md#limits) |
| `packages` | a space's own packages: on or off, the package index, allowed distributions, sizes, the builder image | `enabled`, `index_url`, `allowed`, `max_size`, `cache_size`, `builder_image` | [use/packages.md](../use/packages.md#for-operators) |
| `ui` | the web UI: on or off, its address, how people sign in, sign-in session length, its OIDC client | `enabled`, `listen`, `auth`, `public_url`, `session`, `oidc` | [auth/web-ui-sign-in.md](../auth/web-ui-sign-in.md) |
| `connections` | reading and writing data sources: on or off, where they may point, the secret provider, the egress gateway, the fetchers' image and limits, the operator's connections, writes | `enabled`, `allowed`, `secrets`, `gateway`, `fetcher_image`, `fetcher_memory`, `defined`, `writes` | [connect/setup.md](../connect/setup.md), [connect/vault.md](../connect/vault.md), [connect/writes.md](../connect/writes.md#9-for-operators), [perf/fetchers.md](../perf/fetchers.md) |
| `auth` | who may call the API: basic auth, the OIDC provider, failed sign-in limits, trusted proxies, how long groups count without a request | `basic`, `oidc`, `login_limit`, `trusted_proxies`, `groups_max_age` | [auth/overview.md](../auth/overview.md), [auth/identity-providers.md](../auth/identity-providers.md), [auth/groups.md](../auth/groups.md), [auth/limits.md](../auth/limits.md#failed-sign-ins) |
