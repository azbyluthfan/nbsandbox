[Docs](../README.md) › [Sign-in and access](README.md) › Revocation, sign-in limits and quotas

# Revoked tokens, failed sign-ins and quotas

Settings that limit what a credential, or its caller, can do. The identity provider itself is configured as in [Configuring an identity provider](identity-providers.md).

## Revoked tokens

A token is normally good until it expires. With introspection (RFC 7662), nbsandboxd also asks the provider whether the token is still active, so a token revoked there (a user signed out, an account disabled, a session ended by an administrator) stops working within the cache time:

```yaml
auth:
  oidc:
    # ...
    introspection:
      client_id: nbsandbox      # a confidential client allowed to introspect
      client_secret: ""         # better: NBSANDBOX_OIDC_INTROSPECTION_CLIENT_SECRET
      # url: ""                 # default: introspection_endpoint from the discovery document
      # cache: 30s              # how long an "active" answer is trusted; at most 5m
```

- Only tokens that pass every local check are sent to the provider: a forged or expired token never leaves nbsandboxd.
- An "active" answer is cached for `cache`; an "inactive" one until the token would have expired, so a revoked token costs one call.
- **It fails closed:** if the provider can't be reached or refuses nbsandboxd's client, tokens are refused (`401`, logged as `introspection failed`). The provider's availability becomes nbsandbox's.
- Environment variables: `NBSANDBOX_OIDC_INTROSPECTION_CLIENT_ID`, `NBSANDBOX_OIDC_INTROSPECTION_CLIENT_SECRET`, `NBSANDBOX_OIDC_INTROSPECTION_CACHE`.
- **Keycloak:** give nbsandbox's client *Client authentication* on, no flows, and use its secret (tested by `make test-keycloak`: a token stops working right after the user signs out). **Entra ID** has no introspection endpoint; keep its tokens short-lived instead.

## Failed sign-ins

Password guessing against basic auth is slowed down. Each username may fail 5 times, then gets `429 Too Many Requests` with `Retry-After` (gRPC: `RESOURCE_EXHAUSTED`, with `retry-after` in the metadata) until the allowance refills, one failure per minute. While limited, the password isn't checked at all. A successful sign-in restores the username's whole allowance.

```yaml
auth:
  login_limit:
    failures: 5        # NBSANDBOX_LOGIN_LIMIT_FAILURES; 0 turns the limit off
    refill: 1m
    # per_address: true   # default: on when trusted_proxies is set
  trusted_proxies: [caddy]  # NBSANDBOX_TRUSTED_PROXIES (comma-separated)
```

**Per client address** too, against one address trying many usernames: but only when nbsandboxd knows the real address. Behind a proxy every request comes from the proxy, and limiting it would lock everyone out at once, so the address limit is on only when `trusted_proxies` names the proxies (addresses, CIDRs, or host names such as a Compose service, looked up every 30 s). nbsandboxd then takes the client from `X-Forwarded-For`: the nearest address that isn't a trusted proxy; anything a client writes further back is ignored. The Compose stack sets `caddy`; with Kubernetes, set your ingress controller's Pod CIDR. Set `per_address: true` only when clients reach nbsandboxd directly.

Bearer tokens aren't limited: a guessed token would have to be signed by the provider.

## Quotas per owner

Without user records, limits are set per caller ID in `settings.yaml`:

```yaml
uploads:
  max_space: 500MiB          # every space's quota
quotas:
  max_spaces: 20             # spaces per owner (0: no limit)
  max_runs: 4                # runs queued or running in the spaces one creator owns (0: no limit)
  max_calls: 20              # function calls queued or running that one caller started (0: no limit)
  owners:                    # exceptions, by caller ID
    - owner: entra:<tid>:<oid>
      max_spaces: 100
      max_space: 5GiB
      max_runs: 8
```

Creating a space past the cap is `413` with code `payload_too_large` and a message naming the cap. The cap holds even when one owner creates many spaces at once.

**Run limits** stop a retry loop or an agent calling repeatedly from filling the queue that every other run waits in:

- **`max_runs`** counts the runs queued or running in the spaces one creator owns, **whoever started them**: a backend that starts every run with one identity, in spaces its users created, is limited per user, not as a whole.
- **`max_calls`** counts the function calls queued or running that one **caller** started, across every function. A call doesn't count toward `max_runs`, so callers of a popular function don't use up its publisher's limit.
- **Over a limit,** a run or call is refused, not queued: `429`, code `quota_exceeded`, with `Retry-After` and a message naming the limit. A retry with the same `Idempotency-Key` still returns the original run. The limit holds when many are submitted at once.
- Sessions have their own limit, `sessions.per_user`.

In a shared space ([use/sharing.md](../use/sharing.md)), the owner here is the space's creator: its files count toward their `max_space`, and it counts toward their `max_spaces`. Runs count toward its `max_runs`, whoever starts them; function calls toward their caller's `max_calls`; sessions toward whoever opens them (`sessions.per_user`). A token's scopes still apply in spaces shared with its caller: a role allows what the scopes do, within the space.

---

Authentication: [Authentication](overview.md) · [Scopes](../reference/scopes.md) · [Identity providers](identity-providers.md) · [Groups](groups.md) · **Revocation, sign-in limits and quotas** · [Administration](admin.md) · [Web UI sign-in](web-ui-sign-in.md)
