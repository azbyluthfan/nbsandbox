[Docs](../README.md) › [Performance](README.md) › Reading external data

# Performance: reading external data

What a reading run's fetcher costs, and how fast it reads. How fetchers work is in [connections](../connect/overview.md).

`make load-connections` (Docker Desktop, 4 CPUs, 5.8 GiB; runs 4 at a time; three runs, 2026-11-25/26):

| | Measured |
|---|---|
| A one-cell run, median of 5: without reading, then with one query (its fetcher started and attached first) | 3.3–3.6 s, then 3.8–4.1 s: a fetcher adds about 0.3–0.5 s |
| 16 reading runs at once, one space each | all done in 25–27 s; request to result p50 11–12 s, p95 13–14 s (queueing included) |
| 32 reading runs at once | all done in 55 s; p50 13.1 s, p95 15.9 s |
| A 59 MiB CSV (2 M rows) read from object storage through the gateway | 73–90 MiB/s for one run; 142–195 MiB/s in all for four at once |

Every run succeeded and no fetcher, fetcher network or policy was left behind. The CSV is aggregated in the fetcher (DuckDB), so the rates are what the gateway and the source carry, not what reaches the notebook.

## A fetcher for HTTP APIs only

A run whose names are all HTTP APIs gets a fetcher that loads neither DuckDB nor Arrow Flight, with limits of its own (`connections.fetcher_http_memory`, `fetcher_http_cpus`). `make perf-fetcher-http` streams 512 MiB from a test API over TLS through it, into the notebook, at three CPU limits (Docker Desktop, 4 CPUs, 5.8 GiB; 2026-11-29):

| `fetcher_http_cpus` | 512 MiB over TLS | Throughput | Fetcher memory, idle / peak |
|---|---|---|---|
| 0.25 | 7.6 s | 67 MiB/s | 25 / 25 MiB |
| 0.5 | 2.7 s | 191 MiB/s | 14 / 15 MiB |
| 1 | 1.3 s | 385 MiB/s | 14 / 15 MiB |

Throughput follows the CPU limit (TLS and the copy are the fetcher's work); memory doesn't grow with the stream. The defaults, 128 MiB and 0.25 CPU, reserve an eighth of the memory and a quarter of the CPU of a fetcher that also serves SQL (1 GiB, 1 CPU). Raise `fetcher_http_cpus` for runs that read large responses.

## A fetcher that serves SQL

`make perf-fetcher-sql` runs five workloads, each in a run of its own, at four `connections.fetcher_memory` limits, and reads each fetcher's peak from its cgroup (`memory.peak`, which counts `/tmp` and the page cache of what it writes) and what it spilled to disk (`du /spill`, sampled every 250 ms). The sources: 5 M rows in PostgreSQL (about 400 MB) and a 2 M-row CSV in object storage. Each cell is the fetcher's peak memory and the query's time (Docker Desktop, 4 CPUs, 5.8 GiB, `connections.fetcher_spill` 4 GiB; 2026-12-16):

| Workload | 1 GiB | 512 MiB | 384 MiB | 256 MiB |
|---|---|---|---|---|
| Idle, then one small query | 271 MiB, 3.8 s | 242 MiB, 3.9 s | 187 MiB, 3.8 s | 135 MiB, 3.8 s |
| Stream 5 M rows from PostgreSQL | 126 MiB, 4.7 s | 243 MiB, 5.0 s | 189 MiB, 2.8 s | 61 MiB, 3.1 s |
| 1 M rows into a DataFrame | 162 MiB, 1.9 s | 84 MiB, 2.3 s | 80 MiB, 1.1 s | 132 MiB, 1.2 s |
| Join the 5 M rows with the CSV | 268 MiB, 4.6 s | 304 MiB, 5.5 s | 231 MiB, 4.7 s | 243 MiB, 4.6 s |
| Group the 5 M rows by a distinct key | 638 MiB, 7.3 s | 476 MiB, 5.4 s, 70 MiB spilled | 385 MiB, 5.2 s, 132 MiB spilled | 257 MiB, 10.1 s, 171 MiB spilled |

- **A fetcher starts at about 120 MiB** (Python, DuckDB, Arrow Flight), whatever it then reads. The idle row's higher peaks at the larger limits are start-up allocations the kernel had no reason to reclaim.
- **Streaming and joins stay under about 300 MiB** at every limit: DuckDB streams them.
- **A large hash table now spills instead of being killed.** Grouping 5 M distinct keys used 638 MiB at 1 GiB without spilling; below that DuckDB spilled past three quarters of the limit to the fetcher's disk folder and the query completed at every limit, at 256 MiB in 10.1 s, about 1.4 times as long as at 1 GiB. A peak at the limit is the page cache of the spill, which the kernel reclaims, not memory the fetcher holds.
- **Before (2026-12-12),** the fetcher spilled into its `/tmp`, a tmpfs counted toward the same limit: the same query filled 512 MiB and took 2.4 times as long, and was killed at 384 and 256 MiB.
- **A query that would spill more than `connections.fetcher_spill`** fails with DuckDB's error naming `max_temp_directory_size`, rather than filling the disk.

The default is 512 MiB (it was 1 GiB until 0.7.0): with the spill on disk every workload above completes there, and the large GROUP BY was no slower. 384 MiB serves streams, filters and joins too, a little slower when a query spills; raise it for joins or aggregations over more data than these.

---

Performance: [Runs, logs and sessions](runs-and-sessions.md) · **Reading external data** · [Soak tests](soak-tests.md)
