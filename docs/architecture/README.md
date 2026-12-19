[Docs](../README.md) › Architecture

# Architecture

How nbsandbox is built and why: for engineers who run or change it, and for agents that need to reason about it. Start with the overview; the other pages go deeper into one part each. The decisions behind them are in the [decision log](decisions.md), and the plans they came from in [design/](../design/README.md).

- [Overview](overview.md): the parts (nbsandboxd, PostgreSQL, object storage, runner, fetcher, egress gateway), a run from start to end, a reading and writing run, and how a credential is used.
- [Runs and workers](runs.md): roles, run states, the queue, leases and fencing tokens, capacity, a run's files, time limits, restarts, cleanup, function calls and schedules.
- [Interactive sessions](sessions.md): how a session's kernel is started and bridged, clients and the relay, the write lock, timers, write-back, takeover after restarts, completion.
- [Where data lives](storage.md): what PostgreSQL and object storage hold, file versions and If-Match, quotas, how a run's files reach it, backups.
- [How a run is isolated](isolation.md): the backend interface, Docker and Kubernetes hardening, runner images and the catalog, how isolation is tested.
- [Design decisions](decisions.md): every decision that shapes nbsandbox, one line each: what, why, instead of what, and where it is argued.
