[Docs](../README.md) › [Use](README.md) › Sharing a space

# Sharing a space

A space can be shared: its creator grants other callers a **role** in it, and they work in it beside them, each reading data with **their own connections**. The design is in [project/plan-shared-spaces.md](../project/plan-shared-spaces.md).

## Roles

A role goes to a **caller ID**, exactly as nbsandbox records callers: a username from `users.yaml` (`bob`), or `<prefix>:<claims>` for an identity provider's token (`kc:3f2a…`, for a user or an app; [auth/overview.md](../auth/overview.md)). Nothing checks that the caller exists: the grant waits for their first request. A role can also go to a [group](#groups).

| | read | write | owner |
|---|---|---|---|
| See the space, its files, members and names; download files | ✓ | ✓ | ✓ |
| See every run in the space (who started it, its log, output, artifacts and usage); follow its events | ✓ | ✓ | ✓ |
| Call its published functions, with their own connections | ✓ | ✓ | ✓ |
| Bind their own connections to the space's names | ✓ | ✓ | ✓ |
| Upload, edit, move and delete files; create folders | | ✓ | ✓ |
| Start runs; cancel, delete or copy files from their own | | ✓ | ✓ |
| Open interactive sessions (theirs alone) | | ✓ | ✓ |
| Publish and delete functions; build the space's packages | | ✓ | ✓ |
| Declare the space's names, their types and its environments | | | ✓ |
| Grant, change and revoke roles; rename and delete the space | | | ✓ |
| Cancel or delete anyone's run; end anyone's session (without seeing into it) | | | ✓ |

- **The creator** is always an owner and the space's **account**: its files count toward the creator's quota. They can **hand the space over** to another owner, who becomes its creator; they stay an owner. An administrator can hand over any space (`PATCH /v1/admin/spaces/{id}`).
- **Runs count toward the space's creator** (`quotas.max_runs`), whoever starts them; **function calls toward their caller** (`quotas.max_calls`); **sessions toward whoever opens them** (`sessions.per_user`) ([auth/limits.md](../auth/limits.md#quotas-per-owner)).
- **Without a role,** the space doesn't exist for you: `404`, as for a missing one. **With a role too low,** `403`, saying which role is needed.
- **A token's scopes still apply:** a reader with `nbsandbox.runs` still can't start runs in a space where they only read, and a writer whose token lacks it can't either.
- **Sessions stay private** to whoever opened them: two members opening the same notebook each get their own (still one read-write session per space at a time). Owners see who has one open and can end it.
- **Files** are saved with the version the editor read (`If-Match`), so two members can't overwrite each other's changes unnoticed.
- **Leaving** or being removed doesn't stop runs already started. Your bindings in the space go with you.

## Groups

A role can go to a **group** of the identity provider, or of `users.yaml`: everyone in the group has it, as they join, and loses it as they leave. A group is granted as the principal `group:<provider>:<name>`:

- `group:kc:/eng`: the group `/eng` in the `groups` claim of tokens from the provider whose `id_prefix` is `kc`; the name exactly as the token carries it (Entra ID: the group's object ID, `group:entra:3f2a…`);
- `group:basic:analysts`: the `users.yaml` group `analysts`.

The operator turns groups on per provider (`auth.oidc.groups_claim`) and lists `users.yaml` groups ([auth/groups.md](../auth/groups.md)).

- **A member's role is the highest** of their own grant and their groups' grants: `read` of their own and `write` through a group is `write`.
- **Spaces reached through a group are listed** with your spaces (`GET /v1/spaces`), with the role you have there.
- **Members lists show groups as groups** (the principal starts with `group:`; the web UI marks them), never their members: nbsandbox doesn't know who is in a group until they call.
- **The space keeps an owner of its own:** the creator, always a caller, is never removed, and a space is handed over only to a caller who is an owner by a grant of their own, not through a group. An owner through a group can do everything else an owner can.
- **Revoking a group's role** removes it from everyone who had it only through that group. A member who leaves the group loses it as soon as their credentials say so: their next token (keep access tokens short-lived), or for `users.yaml` nbsandboxd's next restart.
- **Schedules and a run's writes** check their caller's role without a request: they use the caller's groups as last seen, for up to `auth.groups_max_age` (default 24 hours). A schedule whose creator reaches the space only through a group, and hasn't sent a request for longer, is **paused**, its reason saying so; their next request counts again, and they resume it ([auth/groups.md](../auth/groups.md#without-a-request)).
- **Runs record who started them,** not the group; quotas are per caller and per space creator, as without groups. A member through a group binds and uses their own connections, like any member.
- Granting, changing and revoking a group's role are in the audit log, like a caller's.

## What sharing trusts

- **Every member sees every run's output,** including what a run read with its starter's own connections. Share a space only with people who may see the data its members' runs read, or keep sensitive work in a space of your own.
- **`write` lets a member change the notebooks others run** with their own connections: a changed notebook could send what your run reads to its output. Grant `write` only to people you'd trust with the data your runs in that space read; `read` can't change anything.
- Published function versions can't change once published, so calling one runs exactly what was published, whoever publishes next.

## Through the API

```sh
# alice creates a space already shared with bob (one call: it never exists without his role):
curl -u alice:… -X POST https://nbsandbox.example/v1/spaces -H 'Content-Type: application/json' -H 'Idempotency-Key: 7d3e…' \
  -d '{"name": "forecast", "members": [{"principal": "bob", "role": "write"}]}'

# alice grants bob write, and carol (signed in with Keycloak) read:
curl -u alice:… -X PUT https://nbsandbox.example/v1/spaces/$SPACE/members/bob -H 'Content-Type: application/json' -d '{"role": "write"}'
curl -u alice:… -X PUT "https://nbsandbox.example/v1/spaces/$SPACE/members/kc:$CAROL_SUB" -H 'Content-Type: application/json' -d '{"role": "read"}'

# and the Keycloak group /eng read (the principal URL-encoded: "/" is %2F):
curl -u alice:… -X PUT "https://nbsandbox.example/v1/spaces/$SPACE/members/group:kc:%2Feng" -H 'Content-Type: application/json' -d '{"role": "read"}'

curl -u bob:… https://nbsandbox.example/v1/spaces                      # alice's space, with "role": "write" and "owner": "alice"
curl -u bob:… https://nbsandbox.example/v1/spaces/$SPACE/members       # who has which role
curl -u bob:… "https://nbsandbox.example/v1/spaces/$SPACE/runs?owner=bob"   # every run, or only bob's

curl -u bob:… -X DELETE https://nbsandbox.example/v1/spaces/$SPACE/members/bob     # bob leaves
curl -u alice:… -X POST https://nbsandbox.example/v1/spaces/$SPACE/transfer -H 'Content-Type: application/json' -d '{"to": "dave"}'  # dave, an owner, becomes its creator
```

gRPC has the same (`SpaceService`: `ListMembers`, `PutMember`, `DeleteMember`, `TransferSpace`), and MCP's `list_spaces` shows each space's role. Grants, changes, revocations and hand-overs are in the audit log.

## Data: each member's own connections

A space's **owners declare its names**: what notebooks call (`crm`, `events`), each with a connection type, in each environment (`dev`, `prod`). **Each member binds their own connections** to them. A run uses the bindings of whoever starts it, a session its opener's, a function call its caller's: nobody reads with someone else's credentials.

```sh
# alice (an owner) declares the names, without binding anything:
curl -u alice:… -X PUT https://nbsandbox.example/v1/spaces/$SPACE/names -H 'Content-Type: application/json' -d '{
  "default_environment": "dev", "environments": ["dev", "prod"],
  "names": {"crm": "postgresql", "events": "http"}}'

# bob binds his own connections (by name or ID), of those types:
curl -u bob:… -X PUT https://nbsandbox.example/v1/spaces/$SPACE/connections -H 'Content-Type: application/json' -d '{
  "environments": {"dev": {"crm": "bobs-crm-dev", "events": "bobs-events"}}}'
# {"default_environment": "dev", "environments": {"dev": {…}, "prod": {}}, "missing": {"prod": ["crm", "events"]}}
```

- **A run needs every declared name bound** by its caller in the environment it uses; otherwise it is refused when submitted (`400`), naming the names to bind. A function call needs only the names its version reads.
- **Members see which names others have bound,** never which connection (`GET /v1/spaces/{id}/names`, `bound`).
- **Changing a declaration** (an environment or a name removed, a name's type changed) drops the bindings it no longer fits.
- **As before shared spaces,** an owner's `PUT …/connections` with `default_environment` declares the names from their bindings and binds them in one call.

## In the web UI

- **Spaces** shows spaces shared with you, who shares them and what you can do.
- A space's **Members** section lists who has which role, groups marked as such; owners grant, change and revoke roles there, to a caller or a group, and anyone can leave.
- The **Connections** section: owners add names, their types and environments; everyone picks their own connection for each name, and sees what their runs still need.
- **Runs** show who started them. What your role doesn't allow isn't offered.
