[Docs](../README.md) › [Sign-in and access](../auth/README.md) › Scopes

# Scopes

Each endpoint needs one scope (listed per operation in [api/openapi.yaml](../../api/openapi.yaml)). Without it: `403`, code `forbidden`, and `WWW-Authenticate: Bearer error="insufficient_scope", scope="..."`. Basic-auth users hold every scope except `nbsandbox.admin`, which a basic user gets only with `admin: true` in users.yaml.

| Scope | Allows |
|---|---|
| `nbsandbox.read` | list and read spaces and their members, files, runs, results, logs and streams, sessions, functions, schedules and their fires, a space's packages; the runtime and its completions, the workers |
| `nbsandbox.spaces.write` | create, rename and delete spaces; grant, change and revoke members, and hand a space over (transfer) |
| `nbsandbox.files.write` | upload, edit, move and delete files and folders; promote artifacts |
| `nbsandbox.runs` | start, cancel and delete runs; build a space's packages |
| `nbsandbox.sessions` | open, use and end interactive sessions (since 0.6; before, `nbsandbox.runs` allowed them). A token can open sessions without being able to start runs, or the other way round |
| `nbsandbox.size.<name>` | start runs and call functions with the size `<name>`, one of `limits.sizes` other than the default ([operate/capacity.md](../operate/capacity.md#run-sizes)); the default size needs none |
| `nbsandbox.functions.invoke` | call functions |
| `nbsandbox.functions.publish` | publish and delete functions |
| `nbsandbox.schedules` | create, change, pause, resume, delete and fire now schedules, which start runs at set times as their creator ([use/schedules.md](../use/schedules.md)) (since 0.7); reading them and their fires needs `nbsandbox.read`. A schedule's runs need no token at fire time: they are checked against the creator's role and bindings then |
| `nbsandbox.connections` | create, change and delete your connections (data sources), bind them to your spaces, and declare a space's names (owners); reading them, never their secrets, needs `nbsandbox.read` |
| `nbsandbox.admin` | every owner's spaces: list them, give one to another owner, delete one (`/v1/admin/spaces`, gRPC `AdminService`); every owner's runs and sessions, stopping them; pausing any schedule; draining; the audit log. Grant it only to operators: it is never implied by the others |

A backend that only calls functions needs `nbsandbox.functions.invoke nbsandbox.read` (read lets it fetch results and follow status).

Scopes are read from `scp` (Entra ID delegated permissions, space-separated), `scope` (RFC 9068, space-separated) and `roles` (Entra ID app roles, a list). Give scopes exactly these names at your provider.

---

Authentication: [Authentication](../auth/overview.md) · **Scopes** · [Identity providers](../auth/identity-providers.md) · [Groups](../auth/groups.md) · [Revocation, sign-in limits and quotas](../auth/limits.md) · [Administration](../auth/admin.md) · [Web UI sign-in](../auth/web-ui-sign-in.md)
