[Docs](../README.md) › Connect data

# Connect data

Notebooks read databases, object storage and HTTP APIs where the data lives, by names a space gives them, without seeing a host or a password. Read the overview first, then the page for your task.

- [Overview](overview.md): what a connection is, where its credential goes, what a run can and can't reach, and what a notebook sees when something fails.
- [Create a connection](create.md): every type and its settings (PostgreSQL, MySQL, SQL Server, S3-compatible, Azure Blob Storage, HTTP), and encryption.
- [Use a connection](use.md): names in a space and environments, querying from a notebook, and reading in runs, sessions and function calls.
- [Call an HTTP API](http-apis.md): calling an API from notebook code through the fetcher, which adds the credential: paths, auth, OAuth 2.0, errors.
- [Write to a source](writes.md): making a connection writable, the grants to give the source, appending rows (once, on a key), upserting, creating tables and writing files from a notebook, retries and what is recorded.
- [Per-run credentials](per-run-credentials.md): passing a user's own token with each run, and connections the operator defines for every space.
- [Turning connections on](setup.md): for operators: settings, the egress gateway and the fetchers, on Kubernetes (Helm) and on Docker.
- [Vault or OpenBao](vault.md): for operators: keeping connections' secrets in Vault or OpenBao, and its roles and policies.
