//go:build integration

// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/blob/s3store"
)

// TestFetcherSQLPerf measures a fetcher that serves SQL (DuckDB, Arrow
// Flight): its peak memory and each query's time, for workloads from idle to
// a large hash table, at the stack's connections.fetcher_memory. Each
// workload is a run of its own, so each peak is one fetcher's. make
// perf-fetcher-sql runs it at several limits for docs/perf/fetchers.md. Off unless
// NBSANDBOX_TEST_FETCHER_PERF is set.
func TestFetcherSQLPerf(t *testing.T) {
	needConnections(t)
	if os.Getenv("NBSANDBOX_TEST_FETCHER_PERF") == "" {
		t.Skip("NBSANDBOX_TEST_FETCHER_PERF not set")
	}
	sp := readerSpace(t, codeNotebook("1"))

	// PostgreSQL: 5 M rows (about 400 MB) the reader may read.
	const bigRows = 5_000_000
	if out, err := runDocker("exec", srcPG, "psql", "-U", "postgres", "-d", "crm", "-v", "ON_ERROR_STOP=1", "-c", fmt.Sprintf(`
		DROP TABLE IF EXISTS big;
		CREATE TABLE big AS SELECT g AS id, g %% 1000 AS region_id, md5(g::text) AS note, (g %% 100)::int AS amount
		  FROM generate_series(1, %d) g;
		GRANT SELECT ON big TO reader;`, bigRows)); err != nil {
		t.Fatalf("big table: %v\n%s", err, out)
	}
	// Object storage: a CSV of 2 M rows (about 50 MiB) whose ids are the table's.
	const csvRows = 2_000_000
	var csv strings.Builder
	csv.Grow(csvRows * 26)
	csv.WriteString("id,region,amount\n")
	for i := 1; i <= csvRows; i++ {
		fmt.Fprintf(&csv, "%d,%s,%d\n", i*2, []string{"eu", "us"}[i%2], i%100)
	}
	port := strings.TrimPrefix(docker(t, "port", srcS3, "9000/tcp"), "127.0.0.1:")
	st, err := s3store.New(context.Background(), s3store.Config{Endpoint: "127.0.0.1:" + port, Bucket: "lake", AccessKey: "reader", SecretKey: s3Secret})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Put(context.Background(), "perf/ids.csv", strings.NewReader(csv.String()), int64(csv.Len())); err != nil {
		t.Fatal(err)
	}

	// Each workload: one query, its result reduced to a number in the run, so
	// the fetcher's work is what's measured. The first sleep shows it idle.
	workloads := []struct{ name, code string }{
		{"idle, then one small query", `time.sleep(3)
r = nbsandbox.sql("SELECT count(*) FROM crm.orders"); n = int(r.iloc[0, 0])`},
		{"stream 5 M rows from PostgreSQL", `n = sum(b.num_rows for b in nbsandbox.stream("SELECT * FROM crm.big"))`},
		{"1 M rows into a DataFrame", `n = len(nbsandbox.sql("SELECT * FROM crm.big LIMIT 1000000"))`},
		{"join 5 M PostgreSQL rows with a 2 M-row CSV", `r = nbsandbox.sql("""SELECT c.region, count(*) AS n FROM crm.big b
  JOIN lake.csv('perf/ids.csv') c ON b.id = c.id GROUP BY 1""")
n = int(r.n.sum())`},
		{"group 5 M rows by a distinct key", `r = nbsandbox.sql("SELECT count(*) AS n FROM (SELECT note, sum(amount) FROM crm.big GROUP BY note)")
n = int(r.iloc[0, 0])`},
	}
	want := []int{1000, bigRows, 1_000_000, csvRows, bigRows}
	for i, w := range workloads {
		nb := fmt.Sprintf("w%d.ipynb", i)
		upload(t, "alice", sp, "", map[string]string{nb: codeNotebook(`import nbsandbox, time
t0 = time.monotonic()
` + w.code + `
nbsandbox.output({"n": n, "seconds": time.monotonic() - t0})`)})
		run := startRun(t, "alice", sp, nb, nil)
		name := "nbsandbox-fetch-" + run.ID
		var mu sync.Mutex
		peak, spill, samples := 0.0, 0.0, 0
		stop := make(chan struct{})
		done := make(chan struct{})
		go func() {
			defer close(done)
			for {
				select {
				case <-stop:
					return
				case <-time.After(250 * time.Millisecond):
				}
				// The cgroup's own high-water mark (tmpfs included): exact,
				// however rarely it is read, while the container lasts.
				out, err := runDocker("exec", name, "cat", "/sys/fs/cgroup/memory.peak")
				if err != nil {
					continue
				}
				if b, err := strconv.ParseFloat(strings.TrimSpace(out), 64); err == nil {
					mu.Lock()
					peak, samples = max(peak, b/(1<<20)), samples+1
					mu.Unlock()
				}
				// What DuckDB spilled to disk (connections.fetcher_spill).
				if out, err := runDocker("exec", name, "du", "-sk", "/spill"); err == nil {
					if f := strings.Fields(out); len(f) > 0 {
						if kb, err := strconv.ParseFloat(f[0], 64); err == nil {
							mu.Lock()
							spill = max(spill, kb/1024)
							mu.Unlock()
						}
					}
				}
			}
		}()
		res := runResult(t, "alice", sp, run.ID)
		close(stop)
		<-done
		var out struct {
			N       int
			Seconds float64
		}
		_ = json.Unmarshal(res.Output, &out)
		got := fmt.Sprintf("%s in %.1f s", res.Status, out.Seconds)
		if res.Status != "succeeded" || out.N != want[i] {
			msg := string(res.Output)
			if res.Error != nil {
				msg = res.Error.Message
			}
			got = fmt.Sprintf("%s (n %d, want %d): %.300s", res.Status, out.N, want[i], msg)
		}
		t.Logf("FETCHER_SQL_PERF: %s → %s; fetcher peak %.0f MiB, spill peak %.0f MiB (%d samples)", w.name, got, peak, spill, samples)
	}
}
