[Docs](../README.md) › [Operate](README.md) › Operating sessions

# Operating sessions

What [interactive sessions](../use/sessions.md) need from a deployment, and how they behave in it.

- **On by default** (`sessions.enabled`). A session runs in a container (or a Pod) from the runner image, with exactly a run's isolation: no network, a non-root user without capabilities, a read-only system, its own `/tmp`, the run limits, the configured runtime (gVisor or a sandbox RuntimeClass). Its main process is the **session bridge**, which nbsandboxd talks to over the container's standard input and output: Jupyter messages, filtered both ways to the ones above. Nothing listens in the container.
- **Docker:** the socket proxy must allow `POST /containers/{id}/attach` (the Compose files in `deploy/` do, from 0.3.0). Session containers are labelled `nbsandbox.session`; they log nothing (their output is the protocol).
- **Kubernetes:** session Pods are in the runs namespace, under the same deny-all NetworkPolicy, labelled `nbsandbox.session`. The workers' Role needs `pods/attach` (the Helm chart has it). A read-write session's files are copied out of the Pod before each write-back.
- **Several API and worker processes** ([deploy/scaling.md](../deploy/scaling.md)): a worker takes a session and holds it; API nodes relay a client's WebSocket to it. Set `sessions.secret`, the same long random value on every process; without it, sessions stay off on such processes. With Helm, create a Secret with the key `secret` and set `sessions.secretName`.
- **Restarts:** sessions outlive nbsandboxd. A restarted worker re-attaches to its sessions' containers (their kernels kept running) and clients reconnect by themselves. When a worker is gone for good (a Kubernetes rolling upgrade replaces worker Pods with new ones; a Pod crashes or its node drains), another worker that can reach its sessions takes them over within seconds: on Kubernetes any worker, on Docker a worker on the same host. Only a session no worker can take over ends as interrupted after two minutes, and one whose container is gone ends at once; either way its files are written back.
- **Drain** ([operate/upgrade.md](upgrade.md)): while the workers are drained, no session starts (`503`). Open sessions go on until they end or an administrator ends them. An upgrade doesn't end them: the new nbsandboxd re-attaches. A runner image upgrade applies to sessions started afterwards.
- **Administration:** `GET /v1/admin/sessions` lists every open session (owner, worker, notebook, mode); `POST /v1/admin/sessions/{session_id}/end` ends one. Deleting a space ends its sessions.
- **Audit log:** opening, ending, interrupting, restarting and saving a session's files are recorded, never the code a cell runs.
- **Metrics:** sessions are counted with runs in the containers on a worker; size workers for their runs' memory (`runs.worker_memory`, [run sizes](capacity.md#run-sizes)) plus `sessions.per_worker` sessions at the default size's limits.

---

Operating nbsandbox: [Monitoring](monitoring.md) · [The audit log](audit-log.md) · [Backup and restore](backup.md) · [Upgrading](upgrade.md) · [Capacity and run sizes](capacity.md) · [Images](images.md) · [Operating connections](connections.md) · **Operating sessions** · [Operating schedules](schedules.md) · [Runbooks](runbooks.md)
