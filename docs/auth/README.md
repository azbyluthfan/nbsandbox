[Docs](../README.md) › Sign-in and access

# Sign-in and access

Who may call nbsandbox, with which rights, and how people sign in to the web UI.

- [Authentication](overview.md): bearer tokens and basic auth, how a token is checked, and calling on behalf of a user (token exchange).
- [Scopes](../reference/scopes.md): the scopes, and which endpoints each one allows.
- [Identity providers](identity-providers.md): configuring OpenID Connect: settings, Entra ID, Keycloak, and troubleshooting a refused token.
- [Groups](groups.md): granting roles in shared spaces to an identity provider's groups or users.yaml groups: `groups_claim`, Entra ID (object IDs, overage), Keycloak's mapper, and checks without a request (`groups_max_age`).
- [Revocation, sign-in limits and quotas](limits.md): revoked tokens (introspection), locking out failed sign-ins, and quotas per owner.
- [Administration](admin.md): the admin endpoints: every owner's spaces and runs, moving a space, draining, the audit log.
- [Web UI sign-in](web-ui-sign-in.md): serving the web UI with sign-in: the OIDC flow, its settings and sessions, sign-out, serving it, and setting up Keycloak or Entra ID.
