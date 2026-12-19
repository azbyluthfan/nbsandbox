[Docs](../README.md) › Project

# Project and design history

How nbsandbox is released, and why it is built the way it is. The design histories are the plans each feature was built from, with the decisions taken and their status; the user documentation is elsewhere in [the docs](../README.md). See also [CHANGELOG.md](../../CHANGELOG.md), [ROADMAP.md](../../ROADMAP.md) and [CONTRIBUTING.md](../../CONTRIBUTING.md).

- [Releasing](releasing.md): versions, the release checklist, and security fixes.
- [Design: interactive mode](../design/sessions.md): sessions (v0.3.0): the design, the spike, research on other tools, decisions.
- [Design: custom packages per space](../design/space-packages.md): package sets built from a space's requirements.txt: the build, when it runs, security.
- [Design: signing in to the web UI](../design/web-login.md): the web UI's OIDC sign-in: modes, the flow, sessions, CSRF, serving it.
- [Design: audit log and admin operations](../design/audit-admin.md): what the audit log records, and the administrators' operations.
- [Design: data outside nbsandbox](../design/data-access.md): connections, secrets, fetchers and the egress gateway: the design, the spike, research, decisions.
- [Design: shared spaces](../design/shared-spaces.md): roles, names per member, the API and the web UI for sharing a space.
- [Design: the compute view](../design/compute-view.md): workers and usage samples, and how users see them.
- [Design: v0.6](../design/v0.6.md): session scopes, spaces for automation, run limits, per-run credentials, the operator's connections, run sizes, packages on Kubernetes.
- [Design: scheduled runs](../design/scheduled-runs.md): running a notebook or function on a cron schedule, as the user who made it: firing once, skipping, missed fires, access checks.
- [Design: writes to external sources](../design/writes.md): writing results back to databases and object storage through connections: writable connections and their targets, who can write, the notebook calls, retries, audit and limits.
- [Design: bring your own image](../design/images.md): images an operator offers beside the runner image, built `FROM` it: the catalog, choosing one per space, runtimes and trust, the contract.
