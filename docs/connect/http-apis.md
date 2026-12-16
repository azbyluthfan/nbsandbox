[Docs](../README.md) › [Connect data](README.md) › Call an HTTP API

# Call an HTTP API

The notebook's own code makes the requests, with any HTTP client, through its fetcher: the fetcher checks them, adds the connection's credential, and forwards them through the egress gateway. The credential never enters the run.

```python
import nbsandbox

api = nbsandbox.http("events")                       # a requests.Session for the name
orders = api.get("orders", params={"since": "2026-11-01"}).json()
api.post("imports", json={"rows": 120})
for line in api.get("stream", stream=True).iter_lines():   # server-sent events, as they arrive
    ...

c = nbsandbox.connection("events")                   # for other clients and SDKs
c.url        # the fetcher's address for the name: call paths under it
c.headers    # the header with the run's token: send it with each request
c.token      # or give the token to an SDK as its API key
client = SomeSDK(base_url=c.url, api_key=c.token)
```

- **Paths** are relative to the connection's `url`: with `https://api.example.com/v1/`, `api.get("orders")` calls `https://api.example.com/v1/orders`. A path outside it (`../admin`) is refused. Any method works.
- **The run's token stands in for the credential:** in `X-Nbsandbox-Token`, or in the connection's own auth header (`Authorization: Bearer <token>`, or the `auth_header` you set), so an SDK that takes a base URL and an API key works unchanged. The fetcher replaces it with the real credential.
- **The credential's own permissions in the API are what limits a notebook,** as a database's role does: give nbsandbox a key that can do only what notebooks need.
- **`oauth2`** is the client credentials grant: the fetcher gets an access token from `token_url` (sending `client_id`, the secret, and `scope` and `audience` if set), keeps it until a minute before it expires, and gets a new one once if the API answers `401`. The operator must allow the token URL's host too.
- **HTTPS** certificates are checked against the system's authorities, and `ca` if you give it. Plain `http://` works, but anyone on the network can read it.
- **Redirects** aren't followed: one under the connection's URL comes back with the fetcher's address, which requests follows; one elsewhere can't be reached from the run. WebSocket upgrades aren't supported.
- **Errors** from the fetcher itself (a name the run doesn't have, a path outside the URL, an API it can't reach) raise `nbsandbox.APIError` in `nbsandbox.http()`; other clients see the status, with an `X-Nbsandbox-Error: fetcher` header. The API's own answers, errors included, come back as they are.
- **In the fetcher's log:** each request's name, method, path, status, bytes and time; never query strings, bodies or credentials. These lines are in the fetcher container's own log only, removed with it, not in the run's log (which gets only the fetcher's start-up lines, `[fetcher]`).
- **A run that reads only HTTP APIs** gets a lighter fetcher: no DuckDB and no Arrow Flight (so `nbsandbox.sql()` has nothing to query), with limits of its own (`connections.fetcher_http_memory`, `fetcher_http_cpus`; [perf/fetchers.md](../perf/fetchers.md#a-fetcher-for-http-apis-only)).

---

Connections: [Overview](overview.md) · [Create a connection](create.md) · [Use a connection](use.md) · **Call an HTTP API** · [Write to a source](writes.md) · [Per-run credentials](per-run-credentials.md) · [Turning connections on](setup.md) · [Vault or OpenBao](vault.md)
