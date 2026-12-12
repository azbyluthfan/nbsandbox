# Performance

Measured numbers behind the capacity guidance in [operate/monitoring.md](../operate/monitoring.md#capacity) and the tolerances of the tests. Most come from the integration suite, so `make report`, `make report-linux` and `make report-k8s` measure them again; the isolation reports have each run's figures. gVisor's costs are in [isolation/gvisor.md](../isolation/gvisor.md#results).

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

## Reading external data

`make load-connections` (Docker Desktop, 4 CPUs, 5.8 GiB; runs 4 at a time; three runs, 2026-11-25/26):

| | Measured |
|---|---|
| A one-cell run, median of 5: without reading, then with one query (its fetcher started and attached first) | 3.3–3.6 s, then 3.8–4.1 s: a fetcher adds about 0.3–0.5 s |
| 16 reading runs at once, one space each | all done in 25–27 s; request to result p50 11–12 s, p95 13–14 s (queueing included) |
| 32 reading runs at once | all done in 55 s; p50 13.1 s, p95 15.9 s |
| A 59 MiB CSV (2 M rows) read from object storage through the gateway | 73–90 MiB/s for one run; 142–195 MiB/s in all for four at once |

Every run succeeded and no fetcher, fetcher network or policy was left behind. The CSV is aggregated in the fetcher (DuckDB), so the rates are what the gateway and the source carry, not what reaches the notebook.

### A fetcher for HTTP APIs only

A run whose names are all HTTP APIs gets a fetcher that loads neither DuckDB nor Arrow Flight, with limits of its own (`connections.fetcher_http_memory`, `fetcher_http_cpus`). `make perf-fetcher-http` streams 512 MiB from a test API over TLS through it, into the notebook, at three CPU limits (Docker Desktop, 4 CPUs, 5.8 GiB; 2026-11-29):

| `fetcher_http_cpus` | 512 MiB over TLS | Throughput | Fetcher memory, idle / peak |
|---|---|---|---|
| 0.25 | 7.6 s | 67 MiB/s | 25 / 25 MiB |
| 0.5 | 2.7 s | 191 MiB/s | 14 / 15 MiB |
| 1 | 1.3 s | 385 MiB/s | 14 / 15 MiB |

Throughput follows the CPU limit (TLS and the copy are the fetcher's work); memory doesn't grow with the stream. The defaults, 128 MiB and 0.25 CPU, reserve an eighth of the memory and a quarter of the CPU of a fetcher that also serves SQL (1 GiB, 1 CPU). Raise `fetcher_http_cpus` for runs that read large responses.

### A fetcher that serves SQL

`make perf-fetcher-sql` runs five workloads, each in a run of its own, at four `connections.fetcher_memory` limits, and reads each fetcher's peak from its cgroup (`memory.peak`, which counts `/tmp`). The sources: 5 M rows in PostgreSQL (about 400 MB) and a 2 M-row CSV in object storage (Docker Desktop, 4 CPUs, 5.8 GiB; 2026-12-12):

| Workload | 1 GiB | 512 MiB | 384 MiB | 256 MiB |
|---|---|---|---|---|
| Idle, then one small query | 122 MiB | 170 MiB | 135 MiB | 126 MiB |
| Stream 5 M rows from PostgreSQL | 96 MiB | 111 MiB | 141 MiB | 86 MiB |
| 1 M rows into a DataFrame | 126 MiB | 141 MiB | 94 MiB | 104 MiB |
| Join the 5 M rows with the CSV | 282 MiB | 372 MiB | 290 MiB | 247 MiB |
| Group the 5 M rows by a distinct key | 598 MiB, 5.8 s | 512 MiB, 13.8 s | killed | killed |

- **A fetcher starts at about 120 MiB** (Python, DuckDB, Arrow Flight), whatever it then reads.
- **Streaming and joins stay under 400 MiB** at every limit: DuckDB streams them.
- **A large hash table needs the memory:** grouping 5 M distinct keys used 598 MiB at 1 GiB, filled 512 MiB exactly (and took 2.4 times as long), and was killed below that.
- **Spilling doesn't save memory.** DuckDB spills past 3/4 of the limit into `/tmp`, but a fetcher's `/tmp` is a tmpfs, so what it spills still counts toward the same limit. A query that needs more than the limit is killed, not slowed.

The default stays 1 GiB, for queries like the last one. Where notebooks only stream, filter and join, 512 MiB is enough.

## A run's footprint

The smoke notebook on Docker Desktop: about 3.7 s of container time, about 300 MB peak memory, 3 s of CPU. The tour's sales report (pandas, 4 months of data): 4.7 s, 124 MB peak, 4.3 s CPU ([start/tour.md](../start/tour.md)).

## Soak tests

A soak runs a mix of notebooks for a long time (succeeding, failing, crashing the kernel, streaming, cancelled), with interactive sessions one after another beside them (cells, completion, reattaching, interrupting, restarting, files written back), and fails on steady growth of goroutines, open files, memory, disk or leftover run or session containers; cleanup timers are shortened so every cleanup path runs many times. `make soak` (45 minutes, weekly; a 12 h soak before a minor or major release, [project/releasing.md](../project/releasing.md)), `make soak-cluster` and `make soak-k8s` sample every process. `make soak-connections` adds a space that reads (a reading run, a run refused at start, a function call, a reading session, in turn) and fails if a fetcher is left or the gateway's memory grows more than 20 MiB an hour.

| Date | Stack | Duration | Runs | Result |
|---|---|---|---|---|
| 2026-11-06/07 | One process, Docker Desktop | 13 h | 9,413, one at a time | nothing grew: at the end, idle at the first day's values (about 20 goroutines, 18 open files, 35 MiB), no containers left |
| 2026-11-08 | One process, Docker Desktop | 45 min, 4 spaces at once | 1,676 | passed: goroutines −8.0/h, open files −3.0/h, memory +0.8 MiB/h; every cleanup check passed |
| 2026-11-08 | Two API processes and two workers, Docker Compose | 45 min | 1,792 | passed: worst trends goroutines +0.4/h, open files +0.7/h, memory +1.3 MiB/h |
| 2026-11-08 | Kubernetes in kind (Cilium), two API processes and two workers | 45 min | 70 (run Pods reserve their memory, so two at a time) | passed: worst trends goroutines +4.1/h, open files +1.3/h, memory −34.6 MiB/h; few runs for a leak check, so rerun it on a real cluster |
| 2026-11-15/16 (v0.2.0) | One process, Docker Desktop (4 CPUs, 3 GB) | 12 h, 4 spaces at once | 25,060 | passed: worst trends goroutines +0.0/h, open files −0.0/h, memory −2.6 MiB/h; at the end 31 goroutines, 21 open files, 54 MiB, no containers left; stored data flat at 174 MiB (not judged: the test judges data only past the retention plus two cleanups) |
| 2026-11-22 (v0.3.0) | One process, Docker Engine on GitHub's Linux runner, `runc` and gVisor (the weekly) | 45 min each, 4 spaces at once, interactive sessions beside them | in the run's log | passed on both runtimes, cleanup timers shortened |
| 2026-11-22 (v0.3.0) | One process, Docker Desktop (4 CPUs, 3 GB) | stopped by hand at 2 h 32 min of a planned 12 h, 4 spaces at once, sessions beside them | 3,559, and 3,889 sessions | no failure until stopped; trends not judged (the test judges them at the end). At the stop: 49 goroutines, 27 open files, 37 MiB, below their values at 1 h 44 min (54, 29, 43 MiB) |
| 2026-11-25/26 | One process, Docker Desktop (4 CPUs, 5.8 GiB), connections on | 1 h, 4 spaces at once, sessions beside them, and a space that reads | 1,658, 877 sessions, 509 reading cycles (reading runs, runs refused at start, function calls, reading sessions) | passed: worst trends goroutines −5.7/h, open files −2.3/h, memory −0.5 MiB/h; 0 fetchers left; the gateway +3.1 MiB/h, 17 MiB at the end (`make soak-connections`) |
| 2026-11-26/27 (v0.4.0) | One process, Docker Desktop (4 CPUs, 5.8 GiB), connections on | 12 h, 4 spaces at once, sessions beside them, and a space that reads | 17,241, 8,713 sessions, 5,079 reading cycles | passed: no steady growth (worst trends goroutines, open files and memory all 0.0/h); at the end 40 goroutines, 23 open files, 66 MiB, 174 MiB data, 0 run or session containers, 0 fetchers left; the gateway 0.0 MiB/h, 17 MiB at the end; old runs, events and idempotency keys cleaned up (`make soak-connections SOAK_DURATION=12h`) |
| 2026-11-28/29 (v0.5.0) | One process, Docker Desktop (4 CPUs, 5.8 GiB), connections on, SQL Server off | 12 h, 4 spaces at once, sessions beside them, and a shared space that reads (two members alternating, each with their own connections, HTTP APIs included) | 19,691, 10,562 sessions, 5,723 reading cycles | passed: no steady growth (worst trends goroutines −0.1/h, open files and memory 0.0/h); at the end 37 goroutines, 22 open files, 69 MiB, 174 MiB data, 0 run or session containers, 0 fetchers left; the gateway 0.0 MiB/h, 18 MiB at the end; old runs, events and idempotency keys cleaned up (`make soak-connections SOAK_DURATION=12h`) |
| 2026-11-30 (v0.6.0) | One process, Docker Desktop (4 CPUs, 5.8 GiB), connections on, SQL Server and the Keycloak source off | 12 h, 4 spaces at once, sessions beside them, and a shared space that reads (two members alternating, HTTP APIs included) | 16,535, 8,372 sessions, 4,582 reading cycles | passed: no steady growth (worst trends goroutines +0.1/h, open files 0.0/h, memory −0.2 MiB/h); at the end 37 goroutines, 22 open files, 69 MiB, 176 MiB data, 0 run or session containers, 0 fetchers left; the gateway +0.1 MiB/h, 21 MiB at the end; old runs, events and idempotency keys cleaned up. Sessions slowed from about 830 to about 680 an hour after 7 h; requests that touch only the database kept their speed (a session's start 9–11 ms), while those that wait on a container slowed by a fifth (a session's end 361 → 471 ms, a function call 12.0 → 14.4 s), so the slowdown is Docker Desktop's, not nbsandboxd's. Three earlier 12 h soaks failed on a session write-back race, fixed before this one (`make soak-connections SOAK_DURATION=12h`) |
