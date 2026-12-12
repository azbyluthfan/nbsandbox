[Docs](../README.md) › Isolation

# Isolation

How strongly runs are isolated, and what the isolation tests observed. The reports are written by tooling (`make report`, `make report-k8s`, `scripts/report-linux.sh`, `scripts/render-reports.sh`): don't edit them by hand.

- [gVisor](gvisor.md): running notebooks under gVisor (runsc): installing it, the results, how runs differ, reproducing them.
- [Isolation report: Docker](isolation-report.md): every isolation, resource and failure check on Docker, and what it observed (make report).
- [Isolation report: Linux](isolation-report-linux.md): the same on Linux with Docker Engine, runc and gVisor side by side (the weekly CI run).
- [Isolation report: Kubernetes](isolation-report-kubernetes.md): the same on Kubernetes (kind with Cilium), runc and gVisor, plus connections (the weekly CI run).
