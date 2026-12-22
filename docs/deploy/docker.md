[Docs](../README.md) › [Deploy](README.md) › One server with Docker

# Deploying nbsandbox

From a fresh Linux server to a working nbsandbox behind HTTPS, with Docker Compose. For Kubernetes, see [kubernetes.md](kubernetes.md); for several machines without it, [scaling.md](scaling.md). Every command is meant to be copied as is. If a step doesn't work as written, that's a documentation bug: please open an issue.

**Reference host:** Ubuntu 24.04 LTS, x86_64 or arm64, cgroup v2 (the default). Sizing is in [operate/capacity.md](../operate/capacity.md); a start is 4 CPUs, 8 GB RAM and 50 GB disk for the default two concurrent runs of 2 GB each.

**What runs:** Caddy (TLS) → nbsandboxd → a Docker socket proxy → Docker, which starts one locked-down container per run. nbsandboxd keeps its records in PostgreSQL and file contents in an S3-compatible object store (RustFS), both bundled. Only Caddy is reachable from outside.

## 1. Get the release

```bash
sudo apt-get update && sudo apt-get install -y git make
git clone https://github.com/azbyluthfan/nbsandbox.git
cd nbsandbox
git checkout v0.8.1
```

## 2. Prepare the host

```bash
sudo deploy/provision/provision.sh
```

It installs Docker Engine, sets Docker's log defaults, makes sure uid 1000 exists, and creates `/srv/nbsandbox` (uid 1000, mode 700) and `/etc/nbsandbox` with the example settings. It only adds what's missing, so it's safe to run again.

## 3. Add users

In production, sign people in with your identity provider (Entra ID, Keycloak, Okta and so on): see [auth/overview.md](../auth/overview.md), then turn basic auth off. For a first check, or a small private host, basic-auth users are enough. Each user needs a bcrypt hash. Run this once per user and type the password (at least 8 characters) twice:

```bash
sudo docker run --rm -it ghcr.io/azbyluthfan/nbsandboxd:0.8.1 hash-password
```

Then edit the users file:

```bash
sudo nano /etc/nbsandbox/users.yaml
```

```yaml
users:
  - username: alice
    password_hash: "$2a$10$..."   # the line hash-password printed
```

nbsandboxd refuses a users file that other accounts can read. The provisioning script already set it to `600`, owned by uid 1000.

After 5 wrong passwords, a username (and the address they came from, as Caddy reports it) gets `429 Too Many Requests` for a while; one more attempt is allowed each minute ([auth/limits.md](../auth/limits.md#failed-sign-ins)).

## 4. Configure

```bash
cp deploy/.env.example deploy/.env
getent group docker | cut -d: -f3        # put this number in DOCKER_GID
nano deploy/.env
```

Set at least the following:
- **`NBSANDBOX_DOMAIN`:** the server's host name. Its DNS must point to this server.
- **`NBSANDBOX_TLS`:** your e-mail address, for Let's Encrypt (ports 80 and 443 must be reachable from the internet). For a private host without public DNS, use `internal`: Caddy then uses its own certificate authority, and clients need `-k` or Caddy's root certificate.
- **`DOCKER_GID`.**
- **`NBSANDBOX_DB_PASSWORD`:** the password of the bundled PostgreSQL, long and random (`openssl rand -hex 24`; hex, because it goes into a URL). The database lives in the Docker volume `nbsandbox_pgdata`. To use your own PostgreSQL instead, remove the `postgres` service and its `depends_on` entry under `nbsandboxd` in `deploy/docker-compose.yml`, and change `NBSANDBOX_DATABASE_URL` in nbsandboxd's `environment` there (it overrides `settings.yaml`).
- **`NBSANDBOX_S3_SECRET_KEY`:** the secret key of the bundled object store, long and random (`openssl rand -hex 24`). File contents live in the Docker volume `nbsandbox_objects`. To use your own S3 store or Azure Blob Storage instead, remove the `rustfs` service and its `depends_on` entry under `nbsandboxd` in `deploy/docker-compose.yml`, and change `NBSANDBOX_STORAGE` and the `NBSANDBOX_S3_*` lines in nbsandboxd's `environment` there, or replace them with `NBSANDBOX_AZURE_*` (they override `settings.yaml`; its `storage:` section documents them). ([Object storage](object-storage.md))

Per-run limits, concurrency, retention and the rest are in `/etc/nbsandbox/settings.yaml`, which documents each setting.

**Reading external data** ([connect/overview.md](../connect/overview.md)) is off by default. To let notebooks read your databases and object storage, set the connections lines at the end of `.env.example`: both keys, where connections may point (`NBSANDBOX_CONNECTIONS_ALLOWED`), and `COMPOSE_PROFILES=connections`, which starts the egress gateway beside nbsandboxd. Pull the fetcher image with the runner image (step 5). The gateway must be able to reach your sources; nothing else of nbsandbox's can.

**Interactive sessions** ([use/sessions.md](../use/sessions.md)) are on by default (`sessions:` in `settings.yaml`; 2 per user, 4 per process). Their channel is a WebSocket (`/v1/spaces/{id}/sessions/{session_id}/channel`): Caddy passes it as is. If you put another proxy or load balancer in front, it must allow WebSocket upgrades on that path and keep an idle connection open for at least a minute.

## 5. Runner image

Releases publish the runner image on GHCR, so pulling it is enough:

```bash
sudo docker pull ghcr.io/azbyluthfan/nbsandbox-runner:0.8.1
```

With connections on, the fetcher image too:

```bash
sudo docker pull ghcr.io/azbyluthfan/nbsandbox-fetcher:0.8.1
```

To build it yourself instead (for example, to change the packages), use `make runner-image RUNNER_IMAGE=nbsandbox-runner:custom`, set `NBSANDBOX_RUNNER_IMAGE=nbsandbox-runner:custom` in `deploy/.env`, and see [operate/upgrade.md](../operate/upgrade.md#runner-image).

## 6. Preflight

```bash
sudo NBSANDBOX_DATA_DIR=/srv/nbsandbox NBSANDBOX_USERS_FILE=/etc/nbsandbox/users.yaml \
  NBSANDBOX_RUNNER_IMAGE=ghcr.io/azbyluthfan/nbsandbox-runner:0.8.1 scripts/preflight.sh
```

Every line should say `ok`. It checks Docker, cgroup v2, the runner image, the data directory's owner and mode, free disk, and the users file's permissions.

## 7. Start

```bash
sudo docker compose -f deploy/docker-compose.yml --env-file deploy/.env up -d --wait
```

`--wait` returns once nbsandboxd reports ready, which includes Docker, the runner image, the database and the data directory.

## 8. Check

From any machine:

```bash
curl -s -u alice:YOUR_PASSWORD https://nbsandbox.example.com/v1/runtime | head -c 300
```

A full round trip with the example client:

```bash
export NBSANDBOX_URL=https://nbsandbox.example.com NBSANDBOX_USER=alice NBSANDBOX_PASSWORD=YOUR_PASSWORD
ID=$(scripts/nbsandbox.sh spaces create first | sed 's/.*"id":"\([^"]*\)".*/\1/')
scripts/nbsandbox.sh files upload "$ID" tests/workloads/smoke.ipynb
RUN=$(scripts/nbsandbox.sh runs start "$ID" smoke.ipynb | sed 's/.*"id":"\([^"]*\)".*/\1/')
scripts/nbsandbox.sh runs follow "$ID" "$RUN"     # the live log, ending with [done] {"status":"succeeded"}
```

## 9. Verify the isolation on this host (recommended)

The integration suite, including the isolation report, runs against a separate dev stack on the same host. It doesn't touch the production stack or its data:

```bash
sudo apt-get install -y golang-go     # or Go 1.27.5+ from go.dev
sudo make runner-image
sudo NBSANDBOX_DATA_DIR=/srv/nbsandbox-test DOCKER_GID=$(getent group docker | cut -d: -f3) make dev-data
sudo chown -R 1000:1000 /srv/nbsandbox-test
sudo NBSANDBOX_DATA_DIR=/srv/nbsandbox-test NBSANDBOX_PORT=18080 NBSANDBOX_UI_PORT=18090 NBSANDBOX_URL=http://127.0.0.1:18080 \
  NBSANDBOX_UI_URL=http://127.0.0.1:18090 DOCKER_GID=$(getent group docker | cut -d: -f3) NBSANDBOX_CPU_FAIRNESS_GATE=1 make report
```

`docs/isolation/isolation-report.md` is then the reference-platform report for this host. Stop the test stack afterwards:

```bash
sudo NBSANDBOX_DATA_DIR=/srv/nbsandbox-test make down
```

To check the running production deployment itself, through its API and without a second stack, use [`nbsandbox-report check`](check-deployment.md) with two user accounts. It covers the isolation, resource and failure checks; the tests that restart services stay in `make report`.

## Next

- **Operations:** monitoring, backups, upgrades and runbooks are in [operate/README.md](../operate/README.md).
- **Using nbsandbox:** see [use/README.md](../use/README.md).
- **gVisor**, for stronger isolation: install `runsc` and set `docker.runtime: runsc` ([isolation/gvisor.md](../isolation/gvisor.md)). It costs about a second more per run and slower small-file work, and passes the same isolation report.

## Not for production

To let spaces bring their own Python packages (`requirements.txt`), set `NBSANDBOX_PACKAGES_ENABLED=true` in `.env` and read [use/packages.md](../use/packages.md#for-operators) first: build containers are the only ones with network.

`make up` and `make run-native` are development tools. So is the web UI without sign-in (`ui.auth: none`): it acts as any user without a password, and listens on loopback only. To give your users the web UI, turn it on with sign-in ([auth/web-ui-sign-in.md](../auth/web-ui-sign-in.md)): set `NBSANDBOX_UI_ENABLED=true`, `NBSANDBOX_UI_OIDC_CLIENT_ID` and `NBSANDBOX_UI_OIDC_CLIENT_SECRET` in `.env` (or `NBSANDBOX_UI_AUTH=basic` for `users.yaml`), and Caddy serves it at `https://<NBSANDBOX_DOMAIN>/`.
