[Docs](../README.md) › [Sign-in and access](README.md) › Authentication

# Authentication

nbsandbox accepts two kinds of credentials on every `/v1` endpoint:

- **Bearer access tokens** from your identity provider (OpenID Connect). nbsandbox is an OAuth 2.0 *resource server*: it checks tokens, it never issues them, and it keeps no user accounts.
- **Basic auth** against `users.yaml`, for development and single-host use. On by default; turn it off in production once tokens work.

## How a token is checked

```
your app ──(user signs in)──► identity provider ──► access token for nbsandbox
your app ── Authorization: Bearer <token> ──► nbsandboxd
   1. signature: a key from the provider's published key set (RS256/384/512, PS256/384/512, ES256 or ES384 only; never "none" or HMAC)
   2. iss is exactly the configured issuer; aud includes nbsandbox's audience
   3. exp / nbf / iat within 60 s of clock leeway; lifetime at most max_lifetime (24 h)
   4. caller ID = <id_prefix>:<id claims>   e.g. entra:<tid>:<oid>
   5. scopes from scp, scope and roles → what the caller may do
   6. with introspection on: the provider says the token is still active (cached 30 s)
```

The provider's keys are fetched from its discovery document (or `jwks_url`), cached, refreshed hourly, and refetched when a token names an unknown key (at most once a minute). If the provider is unreachable, keys already loaded keep working. Tokens are never logged; refused tokens are logged with the reason, and the caller only gets `401` with `WWW-Authenticate: Bearer error="invalid_token"`.

**Spaces belong to the caller ID.** There is no user table: a caller who presents a valid token can create spaces and use their own. Removing someone at the provider ends their access as soon as their tokens expire, so keep access tokens short-lived (5–15 minutes), or turn on [revocation](limits.md#revoked-tokens) to end it within seconds. Basic-auth users are their username (`alice`); a token caller is always `<prefix>:...`, so the two can never collide.

## Calling on behalf of a user

Your backend holds its users' access tokens, but those tokens were issued **for your backend** (their `aud` is your backend), and nbsandbox refuses them: otherwise any API that receives a user's token could replay it against nbsandbox. The backend exchanges the user's token for one issued to nbsandbox, then calls nbsandbox with it. nbsandbox sees the end user's ID (their spaces), and records the calling app (`azp`).

- **Entra ID:** the On-Behalf-Of flow: `POST https://login.microsoftonline.com/<tenant>/oauth2/v2.0/token` with `grant_type=urn:ietf:params:oauth:grant-type:jwt-bearer`, `requested_token_use=on_behalf_of`, `assertion=<the user's token>`, `scope=api://<nbsandbox client id>/nbsandbox.runs ...`, and your backend's client credentials.
- **Keycloak, Okta, Auth0 and others:** OAuth 2.0 Token Exchange (RFC 8693): `grant_type=urn:ietf:params:oauth:grant-type:token-exchange`, `subject_token=<the user's token>`, `audience=<nbsandbox's audience>`.

Cache the exchanged token until shortly before it expires; don't exchange on every call. See [examples/](../../examples/) for a complete client.

## Sharing

A space's owners grant other callers a role in it, by caller ID: [use/sharing.md](../use/sharing.md).

---

Authentication: **Authentication** · [Scopes](../reference/scopes.md) · [Identity providers](identity-providers.md) · [Groups](groups.md) · [Revocation, sign-in limits and quotas](limits.md) · [Administration](admin.md) · [Web UI sign-in](web-ui-sign-in.md)
