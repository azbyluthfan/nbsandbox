[Docs](../README.md) › [Sign-in and access](README.md) › Groups

# Groups

A shared space can grant a role to a **group** as well as to a caller, so a team's members get access as they join it at the identity provider ([use/sharing.md](../use/sharing.md#groups)). nbsandbox keeps no group directory: a caller's groups are what their credentials say on each request.

| Where the caller signs in | Their groups | Granted as |
|---|---|---|
| A token from the identity provider (`auth.oidc`) | the string values of the claim `auth.oidc.groups_claim` | `group:<id_prefix>:<value>` |
| `users.yaml` (basic auth, the web UI's basic sign-in) | the user's `groups` | `group:basic:<name>` |

The provider's part keeps groups of different providers apart: `group:kc:/eng` and `group:basic:eng` are different groups. Caller IDs never start with `group:` (`id_prefix` can't be `group`; with `groups_claim` set it can't be `basic` either).

## Settings

```yaml
auth:
  groups_max_age: 24h          # NBSANDBOX_AUTH_GROUPS_MAX_AGE: see "Without a request" below
  oidc:
    # ...issuer, audience, id_prefix, id_claims as in identity-providers.md
    groups_claim: groups       # NBSANDBOX_OIDC_GROUPS_CLAIM; empty (the default): groups are off
```

- **Values are matched exactly** as the provider sends them: case, slashes and all. Grant what the token carries (Keycloak: `/eng` with full group paths; Entra ID: the group's object ID).
- **A value nbsandbox can't use is ignored:** empty, longer than 255 bytes, with control characters or surrounding spaces. So is everything past the first 1000 values.
- **A token without the claim** has no groups: it still works, with the roles its caller has of their own.
- **The web UI** signs people in with the same tokens, so their groups are the same there.

In `users.yaml`:

```yaml
users:
  - username: bob
    password_hash: "$2a$10$..."
    groups: [analysts, eng.data]   # group:basic:analysts, group:basic:eng.data
```

A group's name there is 1 to 64 letters, digits, `.`, `_` or `-`. nbsandboxd reads the file at start: a change takes effect at its next restart.

## Entra ID

1. **Token configuration → Add groups claim** on nbsandbox's app registration, for the access token: *Security groups* (or *Groups assigned to the application*). Entra ID then puts a `groups` claim in access tokens for nbsandbox, with each group's **object ID** (not its name). Set `groups_claim: groups`, and grant `group:entra:<object id>`.
2. **Group overage:** when a user is in more than **200 groups** (JWT tokens), Entra ID leaves the groups out of the token and sends a link to look them up instead (`_claim_names`, `hasgroups`). nbsandbox doesn't follow it: such a user has **no groups** in nbsandbox, only their own grants. Avoid it with *Groups assigned to the application* (assign the groups that matter to nbsandbox's enterprise application) or a group filter, so tokens carry only those.
3. **On behalf of a user** (the On-Behalf-Of flow): the token nbsandbox receives is issued to nbsandbox, so it carries the groups claim nbsandbox's registration asks for.

## Keycloak

1. **A Group Membership mapper:** on a client scope that tokens for nbsandbox carry (one of the nbsandbox scopes, or a dedicated default scope of the calling clients): *Mapper type* Group Membership, *Token Claim Name* `groups`, *Add to access token* on. *Full group path* on gives `/parent/eng`, off gives `eng`; choose once, since grants name the values.
2. **Settings:** `groups_claim: groups`; grant `group:kc:/eng` (with the `id_prefix` you chose).
3. **Token exchange** (a backend on behalf of a user): the exchanged token gets the mapper's claim when its scope is among the token's scopes.

`make test-keycloak` checks this end to end: [deploy/keycloak/realm.json](../../deploy/keycloak/realm.json) has the mapper, and a user's group grant gives them the space.

## Without a request

Some checks of a caller's role have no request, and so no token, to read groups from: a **schedule's fire** runs as its creator, and a **run's writes** through a connection check its starter's role when they happen. For these, nbsandbox records each caller's groups as last seen on an authenticated request (written when they change, and at most once a minute otherwise), and uses them while they are at most `auth.groups_max_age` old (default 24 hours).

- **A caller who hasn't sent a request for longer** loses their roles through groups for such checks: a schedule that needs one is **paused**, its reason saying when their groups were last seen. Their next request records their groups again; the schedule's creator then resumes it.
- **Someone who leaves a group** keeps its roles for checks without a request until their next request, or at most `groups_max_age`. Keep it as short as your schedules allow if that matters, or remove their own grants and pause their schedules ([admin.md](admin.md)).
- **Requests always use the request's own groups,** never the recorded ones.

## What groups don't change

- **A space's creator** is one caller, never a group: its account, whose quotas its files count toward. It can be handed over only to a caller who is an owner by a grant of their own, so every space keeps an owner whom no change of group can remove.
- **Runs record their caller,** not the group that let them in; quotas stay per caller and per space creator, as before.
- **Connections:** a member through a group binds and uses their own connections, as any member does.

---

Authentication: [Authentication](overview.md) · [Scopes](../reference/scopes.md) · [Identity providers](identity-providers.md) · **Groups** · [Revocation, sign-in limits and quotas](limits.md) · [Administration](admin.md) · [Web UI sign-in](web-ui-sign-in.md)
