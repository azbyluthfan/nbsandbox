[Docs](../README.md) › [Connect data](README.md) › Turning connections on

# Turning connections on

Connections are off until an operator turns them on: on Kubernetes with Helm, or on Docker. On Kubernetes, secrets can also live in [Vault or OpenBao](vault.md). Running them (keys, the gateway, the fetcher image) is in [operating connections](../operate/connections.md).

## On Kubernetes (Helm)

```yaml
connections:
  enabled: true
  allowed: ["*.db.internal", "10.20.0.0/16", "s3.eu-west-1.amazonaws.com"]
  secretsProvider: kubernetes       # Secrets in the runs namespace
  gateway:
    keySecret: nbsandbox-gateway    # a Secret with key "key": openssl rand -base64 32
    replicas: 2
  fetcherImage: ghcr.io/azbyluthfan/nbsandbox-fetcher:<version>
  defined: []                       # the operator's connections (per-run-credentials.md)
```

- **Secrets:** a connection's secret is a Secret in the runs namespace: one nbsandbox writes (`nbsandbox-conn-<id>`, labelled), or one you manage and reference as `name#key` (GitOps, Sealed Secrets, External Secrets Operator). A reference can't name one of nbsandbox's own Secrets (`nbsandbox-conn-…`, `nbsandbox-fetch-…`, or any labelled `app.kubernetes.io/managed-by: nbsandbox`): it is refused when the connection is saved, and again when a run mounts it. The fetcher Pod **mounts** it: nbsandboxd fetches a referenced Secret only to check that it exists and has the key, and never keeps or uses its value. With the `kubernetes` provider, the API processes get a token and a Role limited to Secrets in the runs namespace; otherwise they still have none.
- **The gateway** is a Deployment and a Service in the release namespace, with a NetworkPolicy that lets only fetchers in. Allow its egress to your sources in whatever egress controls the cluster has (it needs DNS too).
- **Each reading run** gets a fetcher Pod in the runs namespace (its own limits, reserved like a run's: `connections.fetcherMemory` and `fetcherCpus`, and for SQL an emptyDir on the node's disk where DuckDB spills, sized by `fetcherSpill` with an ephemeral-storage request and limit about an eighth above it, or `fetcherHttpMemory` and `fetcherHttpCpus` for a run that reads only HTTP APIs; the run's runtime class; no API credentials, no DNS: the worker resolves the gateway's address), a Secret with its configuration, tokens and per-run credentials (mounted as a directory, so a session's replaced credential reaches the Pod within the kubelet's sync period), and two NetworkPolicies: its runner may reach its fetcher, and nothing else may. A chart policy lets fetchers reach the gateway's port. The workers' Role gains Secrets (updating them too, to replace a session's per-run credentials), NetworkPolicies and listing events (a fetcher that can't mount a referenced Secret fails at once) in the runs namespace.
- The namespace's deny-all and the workers' check that it's enforced are unchanged: the network plugin must enforce NetworkPolicy (Cilium, Calico, Azure's).

## On Docker

1. **Settings** (`settings.yaml`, or the environment):
   ```yaml
   connections:
     enabled: true
     allowed: ["*.db.internal", "10.20.0.0/16", "s3.eu-west-1.amazonaws.com"]   # where connections may point
     secrets:
       provider: builtin
       master_key: …          # NBSANDBOX_CONNECTIONS_MASTER_KEY: openssl rand -base64 32
     gateway:
       address: nbsandbox-gateway:3128
       key: …                 # NBSANDBOX_GATEWAY_KEY: openssl rand -base64 32, the gateway's too
     fetcher_image: ghcr.io/azbyluthfan/nbsandbox-fetcher:<version>
   ```
   The built-in secret store keeps secrets encrypted in nbsandbox's database with the master key: losing the key loses every stored secret. On Kubernetes, use the `kubernetes` provider (Secrets in the runs namespace).
2. **The gateway:** `docker compose --profile connections up -d` in `deploy/` starts it (`nbsandboxd gateway`, the nbsandboxd image) with the same key, alone on its own network. Its container name is the host of `connections.gateway.address`. It must reach your sources; nothing else of nbsandbox's is on its network.
3. **The Docker socket proxy** must allow network calls: `GET /networks`, `POST /networks/create`, `POST /networks/{id}/connect` and `/disconnect`, `DELETE /networks/{id}`. The Compose files in `deploy/` do.
4. **The fetcher image** must be on the Docker host, like the runner image.

**What each reading run costs:** a second container or Pod (the fetcher, with its own limits: `connections.fetcher_memory`, 512 MiB, and `fetcher_cpus`, 1; past three quarters of the memory DuckDB spills to a folder on disk of the fetcher's own, up to `connections.fetcher_spill`, 4 GiB, and fails a query that would spill more. On Docker it is an anonymous volume, removed with the fetcher, whose size only DuckDB bounds: leave the host's disk room for it per reading run. On Kubernetes, nodes need that much allocatable ephemeral storage per fetcher. `0` spills to `/tmp` instead, which is in memory) and a Docker network or two NetworkPolicies and a Secret, all removed when the run ends; leftovers after a crash are removed at the next start. The run starts once the fetcher has attached its sources.

**Audit:** creating, changing and deleting connections and bindings are audited; the gateway logs each tunnel and request it allows or refuses (run, endpoint, bytes, duration).

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · [Write to a source](writes.md) · [Per-run credentials](per-run-credentials.md) · **Turning connections on** · [Vault or OpenBao](vault.md)
