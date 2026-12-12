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

---

Performance: [Runs, logs and sessions](runs-and-sessions.md) · **Reading external data** · [Soak tests](soak-tests.md)
