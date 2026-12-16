[Docs](../README.md) › [Connect data](README.md) › Vault or OpenBao

# Secrets in Vault or OpenBao

Secrets can live in Vault or OpenBao (KV version 2) instead of Kubernetes Secrets, on the Kubernetes backend. nbsandboxd writes the secrets users enter under its own path and checks that references exist; it never reads a value. Each fetcher logs in itself and reads only its run's paths.

```yaml
connections:
  secretsProvider: vault
  vault:
    address: https://vault.vault.svc:8200
    mount: secret                     # the KV v2 mount
    prefix: nbsandbox/connections     # managed secrets; nothing else writes here
    authMount: kubernetes
    role: nbsandbox                   # the API processes' role
    fetcherRole: nbsandbox-fetcher    # the fetchers' role
    references: [teams/data]          # prefixes connections may reference (path#key)
    caConfigMap: ""                   # a ConfigMap with ca.crt, for a private CA
```

In Vault, enable the Kubernetes auth method and create two roles and policies:

| Role | Bound to | Policy |
|---|---|---|
| `nbsandbox` | service account `nbsandbox-api` in the release namespace | `create`, `update` on `secret/data/nbsandbox/connections/*`; `read`, `delete` on `secret/metadata/nbsandbox/connections/*`; `read` on `secret/metadata/<each reference prefix>/*` |
| `nbsandbox-fetcher` | service account `nbsandbox-fetcher` in the runs namespace, audience `vault` | `read` on `secret/data/nbsandbox/connections/*` and `secret/data/<each reference prefix>/*` |

- **What a fetcher may read** is that role's policy, the same for every fetcher of the installation; what it does read is its own run's paths. It logs in with a token of its service account made for Vault's audience only (the Kubernetes API refuses it), and revokes its Vault token once it has read them.
- **Fetchers reach Vault through the gateway,** like their sources: the gateway must be able to reach Vault's address. Vault's address needn't be in `connections.allowed`.
- **A connection references** a secret as `path#key` under the KV mount (`teams/data/crm#password`), under one of `references`.
- `deploy/kubernetes/kind/openbao-setup.sh` sets up OpenBao this way for the tests (`make test-k8s-vault`).

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · [Write to a source](writes.md) · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · **Vault or OpenBao**
