[Docs](../README.md) › [Performance](README.md) › Runs, logs and sessions

# Performance: runs, logs and sessions

Measured numbers behind the capacity guidance in [operate/capacity.md](../operate/capacity.md) and the tolerances of the tests. Most come from the integration suite, so `make report`, `make report-linux` and `make report-k8s` measure them again; the isolation reports have each run's figures. gVisor's costs are in [isolation/gvisor.md](../isolation/gvisor.md#results).

## Starting a run

A small function call, timed from the request to the result (`start-latency` in the reports, 2026-11-15, with 0.1.2's in-process rendering):

| Platform | Request → result |
|---|---|
| Docker Desktop (macOS, Apple silicon) | 2.5 s |
| Linux with Docker Engine, `runc` (GitHub's 4-CPU runner, weekly) | 3.4 s |
| Linux with Docker Engine, gVisor (same runner) | 3.4 s |
| Kubernetes in kind, one node (Cilium) | 5–6 s: the Pod is scheduled and the files are copied in through the Kubernetes API; not representative of a real cluster |

Almost all of it is starting a fresh container and Python kernel; the notebook itself takes milliseconds. The "Fast starts" item on the [roadmap](../../ROADMAP.md) works against this (target: under 1 s).

**Where the time goes.** Every run records its phases (`usage.phases_seconds` in its result, the `nbsandbox_run_phase_seconds` metric). The same small call, median of three (2026-11-15), before and after rendering moved into the runner (it used to start a new Python for `nbconvert`):

| Phase | Docker Desktop, before | Docker Desktop, after | Kubernetes in kind, before |
|---|---|---|---|
| Container start | 0.04 s | 0.04 s | under 0.5 s |
| Runner start (Python, the wrapper's imports; on Kubernetes also the files copied in) | 0.54 s | 0.57 s | 2.0 s |
| Kernel start, to the first cell | 0.77 s | 1.13 s | 0.90 s |
| The notebook's cells | 0.39 s | 0.49 s | 0.62 s |
| Rendering `output.html` | 0.99 s | 0.08 s | 1.17 s |
| Teardown (outputs copied out, container removed) | 0.04 s | 0.04 s | 2.0 s |
| Request → result | 2.9 s | 2.5 s | 5.1–5.8 s |

The renderer now warms up in the background while the kernel starts; a run has one CPU, so the kernel's start takes a little longer, and the call is 0.4 s faster overall. What remains is mostly CPU work on the run's one CPU: the Jupyter client libraries (about 0.6 s) and the kernel's own imports (about 0.6 s). Starting the kernel earlier doesn't help on one CPU (measured: it made calls slower), and dropping papermill would save at most 0.13 s; going well below this takes pre-started containers (the [roadmap](../../ROADMAP.md)'s "fast starts" item). On Kubernetes, copying files through the API adds about 4 s.

## Several runs at once

- **Two calls of one function at once** (`parallel-invocations`): 3.5 s on Docker Desktop, 3.8 s on Linux with `runc`, 6.2 s with gVisor on a 2-CPU VM. The calls overlap; under gVisor on a small host they slow each other more.
- **CPU fairness** (`cpu-fairness`): a run with a fixed CPU workload, alone and while another space's notebook spins every core, both capped at 1 CPU. The test allows 1.5× and gates on Linux. Measured: 0.97× and 1.11× on Linux (`runc`, gVisor), 1.22× on Docker Desktop, 1.12× and 1.37× on kind.

## Live logs

- **Log hub fan-out** (`go test ./internal/logs/ -run '^$' -bench HubFanOut -benchtime 200000x`): one 64-byte line appended and delivered to N viewers reading as fast as they can, without writing log.txt. Apple silicon (8 cores), Go 1.27: 201 ns a line with no viewers (about 5 M lines/s), 283 ns with one, 1.7 µs with 10 (about 590 k lines/s), 16 µs with 100 (about 62 k lines/s). One allocation per line. A notebook printing as fast as Python can is about 5,000 lines/s, orders of magnitude below.
- **Viewers under load** (`slow-viewer`): a 20,000-line burst followed by five viewers, one of which stops reading. The run takes as long as with nobody watching (3.1 s and 3.1 s on Docker Desktop; 3.3 s and 2.8 s on Linux), the four others get every line, and the stalled one isn't disconnected: it gets everything once it reads again.

## Package sets

A space's own packages ([use/packages.md](../use/packages.md)), measured on Docker Desktop (macOS, Apple silicon) on 2026-11-15. Polling every 50 ms, from the request to the result, against PyPI:

| | Time |
|---|---|
| Build `humanize==4.16.0`, `tabulate==0.9.0` (691 KiB set), from "build now" to ready | 5.1 s |
| Build `polars` (polars and its runtime, 167 MiB set) | 10.6 s |
| A run without a set, median of 7 | 3.00 s |
| The same with the 691 KiB set mounted (importing both packages), median of 7 | 3.04 s |
| A run importing polars from its set: the first after the build, then later ones | 5.7 s, then 3.8 s |

- **Steady state:** a mounted set costs nothing measurable. The difference is importing the packages, as from the image; polars takes about 0.8 s to import.
- **The first run after a large set is built** takes longer, probably the file cache warming up through Docker Desktop's shared file system.
- **Builds are cached:** the same `requirements.txt` builds once for every space.
- **Not measured yet:** the first use on another worker downloads the set from object storage and unpacks it; this test stack has one worker.

## Interactive sessions

Measured on Docker Desktop (Apple silicon, 4 CPUs, 3 GB), through the API and the WebSocket (nbsandboxd and the browser's path), a session with the run limits (1 CPU), 2026-11-21:

| | Median | Notes |
|---|---|---|
| Open a session until its kernel is ready | **2.1 s** | 5 sessions, 2.0–2.2 s: a container like a run's, the kernel, the attach. Opening the notebook's existing session is instant |
| Completion `df["` (the DataFrame's columns), the WebSocket's round trip | **4.6 ms** | 30 requests; the slowest 117 ms (the first). The editor waits at most 300 ms for the kernel and shows the static index meanwhile |
| Running `1+1`, until the kernel is idle again | **6 ms** | 30 cells; the slowest 11 ms |

In the kernel alone (the spike), completion takes 2–5 ms without Jedi and 36 ms median with it (323 ms worst), which is why Jedi stays off. A session holds a run slot's worth of memory and CPU for as long as it is open, so size workers for `runs.concurrency` plus `sessions.per_worker` containers.

## A run's footprint

The smoke notebook on Docker Desktop: about 3.7 s of container time, about 300 MB peak memory, 3 s of CPU. The tour's sales report (pandas, 4 months of data): 4.7 s, 124 MB peak, 4.3 s CPU ([start/tour.md](../start/tour.md)).

---

Performance: **Runs, logs and sessions** · [Reading external data](fetchers.md) · [Soak tests](soak-tests.md)
