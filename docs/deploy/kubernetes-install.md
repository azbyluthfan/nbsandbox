[Docs](../README.md) › [Deploy](README.md) › Installing on Kubernetes

# Installing on Kubernetes

With the Helm chart, from Terraform, or locally on kind. What the chart sets up, and how runs work on a cluster, is in [nbsandbox on Kubernetes](kubernetes.md).

## Install with Helm

The chart is in [deploy/helm/nbsandbox](../../deploy/helm/nbsandbox). It doesn't install PostgreSQL or object storage: bring a managed database and storage account, or your own.

```bash
kubectl create namespace nbsandbox
kubectl -n nbsandbox create secret generic nbsandbox-db --from-literal=database-url='postgres://…?sslmode=require'
# For interactive sessions (sessions.secretName: nbsandbox-sessions in my-values.yaml):
kubectl -n nbsandbox create secret generic nbsandbox-sessions --from-literal=secret="$(openssl rand -hex 32)"
helm upgrade --install nbsandbox oci://ghcr.io/azbyluthfan/charts/nbsandbox --version 0.6.0 -n nbsandbox -f my-values.yaml
```

Releases publish the chart signed, on GHCR ([project/releasing.md](../project/releasing.md) shows how to verify it); from a checkout, use `deploy/helm/nbsandbox` instead of the `oci://` address.

What it creates:
- **API Deployment and Service:** no Kubernetes permissions.
- **Worker Deployment:** a Role allowing only Pods, Pod logs, `pods/exec` and `pods/attach` (interactive sessions), and reading the Pods' metrics (`metrics.k8s.io`), only in the runs namespace, plus two cluster-wide, read-only reads: the runs namespace itself and RuntimeClasses (to check `runs.runtimeClass` exists); with connections on, also Secrets (creating, updating and deleting each reading run's fetcher's) and NetworkPolicies, and listing events ([connect/setup.md](../connect/setup.md#on-kubernetes-helm)). Workers serve their sessions to API Pods on port 8091, at their Pod IP, with the shared `sessions.secret`.
- **The runs namespace:** the `restricted` Pod Security Standard and the deny-all NetworkPolicy.
- **PodDisruptionBudgets**, and an optional Ingress (only `/v1/` and the gRPC services; health and metrics stay internal).

The values file documents its options: images, replicas, worker concurrency, run limits and sizes, storage (S3 or Azure with Workload Identity: [Object storage](object-storage.md)), and auth (OIDC, token introspection, the failed sign-in limit). Some settings of [config/settings.yaml](../../config/settings.yaml) it can't set, and they keep their defaults: `quotas`; `limits.pids`, `tmp_size`, `shm_size` and `log_cap` (a size can set the first three); `runs.stop_grace`, `max_parameters`, `max_output` and `dependency_check`; `sessions.write_back`, `max_message` and `retention`; `packages.build_timeout` and `retention`; `auth.oidc.jwks_url`, `leeway`, `max_lifetime` and `keys_refresh`. Those with an environment variable (the file's header lists them) can go in `extraEnv`. Set `auth.trustedProxies` to your ingress controller's Pod CIDR, so the sign-in limit sees the real client address ([auth/limits.md](../auth/limits.md#failed-sign-ins)). With `ui.enabled`, the API Deployment also serves the web UI with sign-in (`ui.auth`, `ui.publicUrl`, `ui.oidc.clientId`, and a Secret named in `ui.oidc.secretName` with key `client-secret`), and the Ingress sends `/` to it ([auth/web-ui-sign-in.md](../auth/web-ui-sign-in.md)). gRPC clients need HTTP/2 through your ingress: terminate TLS there and forward h2c.

## Terraform examples

- **[deploy/terraform/aks](../../deploy/terraform/aks):** AKS with Azure CNI powered by Cilium and Workload Identity, a tainted, autoscaled node pool only for runs (with `pod_max_pid`), PostgreSQL Flexible Server on a private network, a storage account with shared keys disabled (nbsandbox uses its managed identity), and the Helm release.
  - `pod_sandboxing = true` runs each notebook in its own Kata VM (AKS Pod Sandboxing). Check the current AKS documentation for the workload runtime and RuntimeClass names and the supported VM sizes in your region: they have changed while the feature matured.
- **[deploy/terraform/existing-cluster](../../deploy/terraform/existing-cluster):** any cluster you already run, on premises or elsewhere, with an existing PostgreSQL and S3-compatible store (RustFS, Ceph RGW, ...). Its network plugin must enforce NetworkPolicy; the probe will tell you if it doesn't.

Both are starting points, validated with OpenTofu (`tofu validate`) but not applied by our tests: review the sizes, regions and network ranges before use.

## Trying it locally

kind runs a Kubernetes cluster inside Docker. `make k8s-up` creates one, fetching kind and Helm through `go run`, with nothing to install. It then:
1. loads the locally built images;
2. starts PostgreSQL and RustFS;
3. installs the chart with [deploy/kubernetes/kind/values.yaml](../../deploy/kubernetes/kind/values.yaml).

The API is on http://127.0.0.1:8080 (the demo users, as with `make up`).

| | |
|---|---|
| `make k8s-up` / `make k8s-down` | start the stack (stopping the other two, which use the same port) / delete the cluster. `K8S_CNI=calico` uses Calico instead of Cilium, in its own cluster; `K8S_VERSION=1.34` the oldest supported Kubernetes (default 1.37), also in its own cluster. `K8S_RUNTIME_CLASS=gvisor` installs gVisor in the node (the release in `deploy/gvisor.version`, from gVisor's release bucket, checked against its SHA-512), adds a `gvisor` RuntimeClass and runs notebooks with it |
| `make test-k8s-cni-refuses` | on kind's own plugin (kindnet), which doesn't enforce NetworkPolicy: checks that the workers refuse to run notebooks |
| `make k8s-logs` | follow the API processes' and workers' logs |
| `make test-k8s-conformance` | the backend conformance suite (lifecycle, live output, cancel, OOM, orphans) against real Pods |
| `make test-k8s` | the integration suite through the Kubernetes stack |
| `make report-k8s` | the same, writing [isolation/isolation-report-kubernetes.md](../isolation/isolation-report-kubernetes.md): every isolation, resource and failure check, observed on run Pods. With `K8S_RUNTIME_CLASS=gvisor` it adds gVisor's results beside the default runtime's |

On kind, runs get 1 GiB (run Pods reserve their whole limit, and the node has what Docker Desktop gives it; with Docker under 4 GB, `K8S_RUN_MEMORY=512MiB` lets two runs fit at once). Starting a run takes longer than with Docker (5–6 s on a laptop, [perf/runs-and-sessions.md](../perf/runs-and-sessions.md#starting-a-run)): the Pod is scheduled, and the files are copied in through the API. Cancelling takes a second or two longer for the same reason.

---

Kubernetes: [nbsandbox on Kubernetes](kubernetes.md) · **Installing on Kubernetes**
