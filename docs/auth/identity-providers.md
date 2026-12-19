[Docs](../README.md) › [Sign-in and access](README.md) › Identity providers

# Configuring an identity provider

In `settings.yaml`:

```yaml
auth:
  basic: true                 # users.yaml; set false in production once tokens work
  oidc:
    issuer: https://login.microsoftonline.com/<tenant id>/v2.0
    audience: <nbsandbox's client id>
    id_prefix: entra          # stored in every space's owner: never change it
    id_claims: [tid, oid]     # stable, never reused; never email or upn
    # jwks_url: ""            # default: from <issuer>/.well-known/openid-configuration
    # leeway: 60s             # at most 5m
    # max_lifetime: 24h
    # keys_refresh: 1h
    # groups_claim: groups    # the caller's groups, for roles granted to groups (groups.md)
```

Or with environment variables: `NBSANDBOX_AUTH_BASIC=false`, `NBSANDBOX_OIDC_ISSUER`, `NBSANDBOX_OIDC_AUDIENCE`, `NBSANDBOX_OIDC_JWKS_URL`, `NBSANDBOX_OIDC_ID_PREFIX`, `NBSANDBOX_OIDC_ID_CLAIMS` (comma-separated), `NBSANDBOX_OIDC_GROUPS_CLAIM`. Setting the issuer turns tokens on. The issuer and key URLs must be `https` (plain `http` only on loopback, for a local provider). Startup refuses settings with problems and lists them all.

`id_prefix` and `id_claims` decide who owns which space. Choose them once: changing them later orphans every existing space, until an administrator gives each space to its owner's new ID ([Administration](admin.md)).

## The calling application

Runs record the token's client (`azp`, `appid` or `client_id`) as `client`, shown in `GET .../runs/{id}`: with the On-Behalf-Of flow, the space is the end user's and `client` says which of your backends started the run. Basic-auth runs have none.

## Entra ID

1. **Register nbsandbox** (App registrations → New registration). Note its *Application (client) ID* and your *Directory (tenant) ID*.
2. **Token version 2:** in the app's *Manifest*, set `"requestedAccessTokenVersion": 2` (older manifests: `accessTokenAcceptedVersion`). Then the issuer is `https://login.microsoftonline.com/<tenant id>/v2.0` and `aud` is the client ID. (Version 1 tokens have issuer `https://sts.windows.net/<tenant id>/` and `aud` = the Application ID URI; that works too, if `issuer` and `audience` match.)
3. **Expose an API:** set the Application ID URI (`api://<client id>`) and add the delegated scopes from [the table of scopes](../reference/scopes.md) (`nbsandbox.read`, ...). They arrive in `scp`.
4. **App roles** (optional): for an app calling as itself (client credentials, no user), add app roles with the same names (allowed member type: Applications) and grant them to that app. They arrive in `roles`; the caller ID is then the app's own `oid`.
5. **Your backend's registration:** add API permissions for nbsandbox's scopes, grant admin consent, and use the [On-Behalf-Of flow](overview.md#calling-on-behalf-of-a-user).
6. **Settings:** `issuer: https://login.microsoftonline.com/<tenant id>/v2.0`, `audience: <client id>`, `id_prefix: entra`, `id_claims: [tid, oid]`.
7. **Groups** (optional): add a groups claim to the access token and set `groups_claim: groups`; Entra ID sends group object IDs, and none for a user in more than 200 groups ([Groups](groups.md#entra-id)).

## Keycloak

Tested end to end with Keycloak 26.8 (`make test-keycloak`): a user's token runs a notebook, scopes and audience are enforced, and a backend calls on behalf of its user with token exchange. The test realm, [deploy/keycloak/realm.json](../../deploy/keycloak/realm.json), is a complete example of the setup below (its passwords and secrets are public test values).

1. **A client for nbsandbox** in your realm, with no flows enabled: it only names the audience. Its client ID is nbsandbox's audience.
2. **Client scopes** named `nbsandbox.read`, `nbsandbox.runs`, ... (*Include in token scope* on), assigned as optional or default scopes to the client apps that call nbsandbox. They arrive in `scope`.
3. **Audience:** Keycloak's access tokens don't name nbsandbox by default. Give each nbsandbox client scope an *Audience* mapper (included client audience: nbsandbox), so tokens carrying them get `aud` = nbsandbox.
4. **The subject:** keep the realm's `basic` client scope (it puts `sub` in access tokens) as a default scope of every client.
5. **On behalf of users** (Keycloak's standard token exchange, on by default since 26.2):
   - your backend is a confidential client with *Standard token exchange* enabled (`standard.token.exchange.enabled`);
   - the user's token must be issued for the backend (its `aud` includes the backend: an audience mapper on a scope the user's app requests);
   - the nbsandbox scopes are optional scopes of the backend's client, so it may ask for them;
   - the backend posts `grant_type=urn:ietf:params:oauth:grant-type:token-exchange`, `subject_token=<the user's token>`, `subject_token_type=urn:ietf:params:oauth:token-type:access_token`, `audience=nbsandbox` and the scopes it needs, with its client credentials. The new token's `sub` is the user's, and runs record the backend as `client`.
6. **A service calling as itself:** a confidential client with service accounts enabled and the nbsandbox scopes it needs as default scopes (client credentials grant). The caller ID is the service account's `sub`.
7. **Settings:** `issuer: https://<host>/realms/<realm>`, `audience: <nbsandbox client id>`, `id_prefix: kc` (or your realm's name), `id_claims: [sub]`.
8. **Groups** (optional): a Group Membership mapper putting `groups` in access tokens, and `groups_claim: groups` ([Groups](groups.md#keycloak)).

## Troubleshooting

nbsandboxd logs each refused token with the reason (`bearer token refused`); the caller sees only `invalid_token`.

| Log reason | Likely cause |
|---|---|
| `issuer "..." is not "..."` | Token version or tenant differs from `issuer` (Entra: v1 vs v2) |
| `audience is not "..."` | A token issued for another API, e.g. your backend's own token: exchange it first |
| `expired at ...` | Clock skew over 60 s, or a cached token used too long |
| `unknown signing key` | The key set can't be fetched, or the token comes from another provider |
| `claim oid is missing` | `id_claims` names a claim this token type doesn't carry |
| `valid for ..., longer than ...` | Raise `max_lifetime`, or shorten token lifetime at the provider |
| `revoked (introspection says inactive)` | Revoked at the provider (signed out, disabled): expected |
| `introspection failed` | The provider is unreachable, or rejects nbsandboxd's client ID or secret |

`403 forbidden` names the missing scope in `WWW-Authenticate`: add it to the token's scopes or app roles.

---

Authentication: [Authentication](overview.md) · [Scopes](../reference/scopes.md) · **Identity providers** · [Groups](groups.md) · [Revocation, sign-in limits and quotas](limits.md) · [Administration](admin.md) · [Web UI sign-in](web-ui-sign-in.md)
