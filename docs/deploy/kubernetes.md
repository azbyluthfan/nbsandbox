[Docs](../README.md) › [Deploy](README.md) › nbsandbox on Kubernetes

# nbsandbox on Kubernetes

Workers can start each run as a **Pod** instead of a Docker container (`backend: kubernetes`). Everything else is the same as in [cluster mode](scaling.md): API processes behind a Service, workers claiming runs from PostgreSQL, file contents in object storage. Docker stays the default backend; local development and Docker Compose deployments don't change.

This page is how runs work on a cluster; installing the chart is in [Installing on Kubernetes](kubernetes-install.md).

## What a run Pod looks like

| | |
|---|---|
| **Files** | Its own `emptyDir` volumes for `/space` and `/run`. The worker copies the run's files in before it starts, and back out after it ends, through the Kubernetes API (`pods/exec`); while it works, the worker copies new events (items, progress, cells) out twice a second, so callers get them live. No shared storage, no host paths, no storage credentials in the Pod. Links and special files the notebook creates are never copied back. |
| **Identity** | No service-account token, no service environment variables, no host namespaces, no DNS. |
| **Privileges** | uid 1000 (non-root), all capabilities dropped, no privilege escalation, read-only root filesystem, seccomp `RuntimeDefault`. It meets the `restricted` Pod Security Standard, which the chart enforces on the runs namespace. |
| **Network** | None: a deny-all NetworkPolicy covers the whole runs namespace. |
| **Resources** | Memory and CPU requests equal the limits (Guaranteed), so a node holds only as many runs as its memory allows: size the runs node pool for `worker.replicas × worker.concurrency` runs at `runs.memory` each (plus 32 MiB and a quarter of a CPU per run for the container that copies its files), and as many sessions, `worker.replicas × sessions.perWorker`, at the default size; with connections on, also one fetcher per reading run or session (`connections.fetcherMemory` and `fetcherCpus`, less for one that reads only HTTP APIs). An out-of-memory run ends as `oom` (with cgroup v2 the whole container is killed, so its peak memory isn't reported). `/tmp` and `/dev/shm` are size-limited and in memory. `/space` and `/run` have an ephemeral-storage limit; a run that goes over is evicted and ends as `failed` / `resource_disk`. |
| **Processes** | Limited **per node** in Kubernetes (kubelet `podPidsLimit`, e.g. 300), not per run. Set it on the nodes that run notebooks: the AKS example does. With a sandbox RuntimeClass, see below. |
| **Optional sandbox** | `runs.runtimeClass` (gVisor; Kata through AKS Pod Sandboxing). It must exist and is never silently replaced by the default. |

### With a sandbox RuntimeClass (gVisor, Kata)

A sandbox with its own kernel changes two things:
- **The process limit:** the node's `podPidsLimit` counts the sandbox's own threads too (gVisor uses more than one host thread per process inside, and dies if it is refused one). So with a RuntimeClass the run's limit is `RLIMIT_NPROC` (`limits.pids`, 256 by default), which the runner sets inside the sandbox, and `podPidsLimit` on those nodes is only a backstop: set it to about 4 × `limits.pids` + 256 (1,280).
- **Peak memory** is sampled inside gVisor (it emulates the cgroup files without a peak counter).

Everything else is the same; the whole suite passes under a gVisor RuntimeClass ([report](../isolation/isolation-report-kubernetes.md)). The costs are those measured on Docker ([isolation/gvisor.md](../isolation/gvisor.md)). On GKE, a GKE Sandbox node pool provides the `gvisor` RuntimeClass; elsewhere, install gVisor's containerd shim on the nodes (as `scripts/kind-gvisor.sh` does for kind).

A run Pod has two containers:
- **`runner`**: waits until the worker has copied the files in, then runs the notebook;
- **`files`**: idles so the worker can copy files in before, and the outputs out after the runner ends.

Cancelling or a timeout stops the runner (`SIGTERM`; if it hasn't ended after `runs.stop_grace`, the Pod is deleted), and the partial outputs are still copied out. The worker also checks `/space` and `/run` every 5 seconds and stops a run that goes over the space quota (`resource_disk`), before the node's eviction would.

## Which clusters: any network plugin that enforces NetworkPolicy

nbsandbox doesn't depend on a particular network plugin (CNI). The chart creates a standard `NetworkPolicy`, and any plugin that enforces NetworkPolicy, including egress, works. It's usually a choice made when the cluster is created:

| Platform | Enforcing options | Note |
|---|---|---|
| AKS | Azure CNI powered by Cilium, Calico, Azure Network Policy Manager | choose one at cluster creation (the Terraform example's `network_policy`) |
| GKE | Dataplane V2; legacy Calico network policy enforcement | Dataplane V2 is the default on Autopilot |
| EKS | the VPC CNI's network policy support, Calico, Cilium | the VPC CNI's is off until enabled |
| OpenShift | OVN-Kubernetes | enforces by default |
| On premises | Cilium, Calico, Antrea, k3s's built-in policy controller | Flannel alone doesn't enforce (Canal does) |

Plugins differ in how they treat traffic to host-network endpoints (the API server, nodes, the cloud metadata service). That's why the workers check the result for themselves, whichever plugin it is.

**Tested on kind:**

| Plugin | Result |
|---|---|
| Cilium 1.20 (Kubernetes 1.37 and 1.34) | every week in CI: the full integration suite and its isolation report pass, with runc and under gVisor; nothing is reachable from a run Pod |
| Calico 3.29 (Kubernetes 1.37) | every week in CI: the full integration suite, reading external data included (the fetchers' and gateway's policies); nothing is reachable from a run Pod or a fetcher |
| kindnet (kind's own; 2026-11-08) | doesn't enforce the policy: the probe Pod reached the internet, the node's kubelet, the worker and the API server. Both workers said so, stayed not ready and took no runs; submitting a run got 503 and no run Pod was created |

So a cluster whose plugin doesn't enforce NetworkPolicy fails closed: nbsandbox stops running notebooks instead of running them with network access.

## Supported versions

**Kubernetes 1.34 to 1.37.** The weekly CI run checks both ends on kind (with Cilium), and 1.37 with Calico: the isolation report on 1.37 with the default runtime and with gVisor, and on 1.34 with the default runtime. A version in between, or a newer one, very likely works too: nbsandbox uses only stable APIs (Pods, `pods/exec` and logs, NetworkPolicy, RuntimeClass); run [`nbsandbox-report check`](check-deployment.md) on it to be sure.

The range moves with upstream support: when a new Kubernetes minor is released, the newest tested version moves up, and the oldest follows within a release or two. `K8S_VERSION=1.34 make k8s-up` runs the local cluster at the oldest supported version.

## The network probe

The deny-all policy only works if it's really enforced: some plugins accept policies and silently ignore them, or skip some destinations (kind's default plugin lets Pods reach the API server; the local cluster uses Cilium instead).

So at startup, and every 10 minutes, each worker starts a **probe Pod** labelled like a run. It tries to reach:
- the Kubernetes API server;
- the cloud metadata service (169.254.169.254: on every cloud it hands out credentials);
- the internet (1.1.1.1, 8.8.8.8);
- the worker itself and its node's kubelet.

If anything answers, the worker refuses runs and reports it on `/readyz` (`runtime`), so a misconfigured cluster never runs a notebook with network access.

The probe checks the network only. To check the whole isolation of your cluster (filesystem, processes, memory, privileges, limits) and get a report for it, run [`nbsandbox-report check`](check-deployment.md) against the deployment.

## Interactive sessions

A session ([use/sessions.md](../use/sessions.md)) is a Pod like a run's, in the runs namespace under the same deny-all policy, labelled `nbsandbox.session`, with the session bridge as its main process. The worker reaches it through `pods/attach` (its standard input and output), copies the space's files in when it starts, and copies `/space` back out before each write-back of a read-write session. Sessions need `sessions.secretName` (a Secret with key `secret`), since API and worker Pods are separate processes; without it they stay off.

## Reading external data

A run whose space binds connections ([connect/overview.md](../connect/overview.md)) gets a **fetcher Pod** beside its run Pod, labelled `nbsandbox.fetcher` and `nbsandbox.role: fetcher`: the run Pod's hardening, the connections' Secrets mounted, no DNS. Two NetworkPolicies of the run's own let its runner reach its fetcher's ports (8815 for queries, 8816 for HTTP APIs) and nothing else in; a chart policy lets fetchers reach the egress gateway (a Deployment in the release namespace), the only way out. The worker creates the fetcher first, then the run Pod with the fetcher's address. Turn it on with `connections.enabled` and `connections.gateway.keySecret`. A run that reads only HTTP APIs gets a lighter fetcher, with port 8816 alone and limits of its own (`connections.fetcherHttpMemory`, `fetcherHttpCpus`); a session's per-run credentials are a key of its fetcher's Secret, which the worker updates to replace one.

## Custom packages

With `packages.enabled` (and connections on: builds use the egress gateway), a space's `requirements.txt` is built by a **build Pod** in the runs namespace (`nbsandbox.role: build`): the builder image, a run's hardening, no DNS, and a chart NetworkPolicy that lets it reach only the gateway's port, with a token for the package index's hosts. Each run's and session's Pod gets its space's set copied in by its worker through its `files` container, mounted read-only for the notebook; the Pod never has network for it ([use/packages.md](../use/packages.md#on-kubernetes)).

## Usage while runs run

The web UI's run page charts a run's memory and CPU as it runs, and its **Compute** page sums them by worker ([scaling.md](scaling.md)). On Kubernetes the workers read them from the metrics API, every 15 seconds: the cluster needs **metrics-server** (GKE and AKS have it; on EKS, add it). Without it, runs keep their usage at the end (peak memory, CPU seconds) and the charts stay empty. Disk writes aren't in the metrics API, so they're charted on Docker only.

---

Kubernetes: **nbsandbox on Kubernetes** · [Installing on Kubernetes](kubernetes-install.md)
