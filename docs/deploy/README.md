[Docs](../README.md) › Deploy

# Deploy

Installing nbsandbox: on one server with Docker Compose, on Kubernetes, or on several machines.

- [One server with Docker](docker.md): from a fresh Linux server to nbsandbox behind HTTPS with Docker Compose, step by step.
- [nbsandbox on Kubernetes](kubernetes.md): runs as Pods: what a run Pod looks like, which clusters work, supported versions, the network probe, what each feature needs.
- [Installing on Kubernetes](kubernetes-install.md): the Helm chart, the Terraform examples (AKS), and trying it locally on kind.
- [Scaling out](scaling.md): API and worker roles on several machines: how they talk, tested failures, requirements.
- [Check your deployment](check-deployment.md): running the isolation, resource and failure checks against your own deployment.
