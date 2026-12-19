[Docs](../README.md) › Design

# Design documents

The plans each feature was built from: the problem, the design, research on other tools, the decisions taken and their status. Each starts with what was built and where the build differs from the plan. The decisions are summarised in one place in the [decision log](../architecture/decisions.md); how things work today is in [architecture/](../architecture/README.md) and the user documentation.

- [Interactive mode](sessions.md): sessions (v0.3.0): the design, the spike, research on other tools, decisions.
- [Custom packages per space](space-packages.md): package sets built from a space's requirements.txt: the build, when it runs, security.
- [Signing in to the web UI](web-login.md): the web UI's OIDC sign-in: modes, the flow, sessions, CSRF, serving it.
- [Audit log and admin operations](audit-admin.md): what the audit log records, and the administrators' operations.
- [Data outside nbsandbox](data-access.md): connections, secrets, fetchers and the egress gateway: the design, the spike, research, decisions.
- [Shared spaces](shared-spaces.md): roles, names per member, groups, the API and the web UI for sharing a space.
- [The compute view](compute-view.md): workers and usage samples, and how users see them.
- [v0.6](v0.6.md): session scopes, spaces for automation, run limits, per-run credentials, the operator's connections, run sizes, packages on Kubernetes.
- [Scheduled runs](scheduled-runs.md): running a notebook or function on a cron schedule, as the user who made it: firing once, skipping, missed fires, access checks.
- [Writes to external sources](writes.md): writing results back through connections: writable connections and their targets, who can write, the calls, retries, audit and limits; keyed appends and upserts; creating tables.
- [Bring your own image](images.md): images an operator offers beside the runner image, built `FROM` it: the catalog, choosing one per space, runtimes and trust, the contract.
