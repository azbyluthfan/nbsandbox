[Docs](../README.md) › [Connect data](README.md) › Per-run credentials

# A user's own credential, per run

Some APIs must see the user a run acts for, to apply that user's own rights: a backend that runs notebooks for its users passes each user's (short-lived) token with each run. An `http` connection with `auth: header` can take its credential **per run** instead of storing one:

```sh
curl -u app:… -X POST https://nbsandbox.example/v1/connections -H 'Content-Type: application/json' -d '{
  "name": "people", "type": "http", "settings": {"url": "https://api.internal/v1/", "credential": "per_run"}}'

curl -u app:… -X POST https://nbsandbox.example/v1/spaces/$SPACE/runs -H 'Content-Type: application/json' -d '{
  "notebook": "analysis.ipynb",
  "connection_credentials": {"people": {"value": "<the user token>", "expires_at": "2026-11-29T15:00:00Z"}}}'
```

- **The connection keeps no secret.** Every run, session and function call that reads the name supplies its own credential in `connection_credentials`; one without it is refused (`400`), and so is a credential for a name whose connection keeps its own.
- **It never enters the run**, as a stored one doesn't: the fetcher sends it in `auth_header`, after `auth_prefix` (`Authorization: Bearer <token>`).
- **Kept only until the run ends:** sealed (AES-GCM, under a key derived from `connections.gateway.key`) for that run and name, in nbsandbox's database; given to the run's fetcher when it starts; deleted when it ends. Never returned or logged.
- **`expires_at`** (optional): a run whose credential would expire before its time limit ends **fails before any notebook code runs** (status `failed`, error kind `credential_expired`, fault `caller`), so it never fails halfway on the API's `401`. Start a new run with a fresh credential. Without `expires_at`, an expired credential reaches the notebook as the API's own `401`.
- **An `Idempotency-Key`** compares the notebook, parameters and environment, not the credentials: a retry with a refreshed token returns the original run.
- **In a session:** open it with `connection_credentials` too, and replace a credential while it is open with `PUT /v1/spaces/{id}/sessions/{session_id}/credentials/{name}` (`{"value": "…", "expires_at": "…"}`; its opener only). The fetcher uses the new one within about a minute, so replace it at least 2 minutes before the old one expires; the kernel keeps its state. **Kubernetes only:** on Docker a session keeps the credentials it was opened with (`409`): open a new session with fresh ones.

## The operator's connections

An operator can define connections once for every space, in settings: `http`, with `credential: per_run`, their URL pinned there.

```yaml
connections:
  defined:
    - name: people
      type: http
      settings: {url: "https://api.internal/v1/", credential: per_run}
```

- **A space's owner declares a name as one** with the type `defined:<name>` (`PUT /v1/spaces/{id}/names` with `"names": {"people": "defined:people"}`, or the web UI's Connections section). `GET /v1/connections/defined` lists them.
- **Nobody binds it:** every member's runs, sessions and calls use it, each with their own credential (`connection_credentials`). Binding one is refused.
- **They hold no secret,** so nobody reads with someone else's credential, or the operator's; and their URL can't be changed by an owner, so members' credentials go only where the operator set. nbsandboxd refuses to start with one that isn't `per_run`, has a secret, or points where `connections.allowed` doesn't allow.

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · [Use a connection](use.md) · [Call an HTTP API](http-apis.md) · [Write to a source](writes.md) · **Per-run credentials** · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
