//go:build integration

// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// TestFetcherHTTPOnlyPerf measures a fetcher whose run reads only an HTTP
// API (docs/project/plan-v0.6.md, V7): its memory, idle and while it proxies a large
// stream over TLS, and the stream's throughput, at the stack's
// connections.fetcher_http_cpus. make perf-fetcher-http runs it at several
// limits for docs/perf/runs-and-sessions.md. Off unless NBSANDBOX_TEST_FETCHER_PERF is set.
func TestFetcherHTTPOnlyPerf(t *testing.T) {
	needConnections(t)
	if os.Getenv("NBSANDBOX_TEST_FETCHER_PERF") == "" {
		t.Skip("NBSANDBOX_TEST_FETCHER_PERF not set")
	}
	mb := 512
	if v, err := strconv.Atoi(os.Getenv("NBSANDBOX_TEST_FETCHER_PERF_MB")); err == nil && v > 0 {
		mb = v
	}
	apiSource(t)
	conn := connection(t, "big-api", "http", map[string]any{"url": "https://" + srcAPI + ":8443/user-api/", "credential": "per_run",
		"ca": apiCA}, "")
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"big.ipynb": codeNotebook(fmt.Sprintf(`import nbsandbox, time
api = nbsandbox.http("big")
time.sleep(5)  # the fetcher idle, for its memory
t0 = time.monotonic()
n = 0
with api.get("big", params={"mb": %d}, stream=True) as r:
    for chunk in r.iter_content(1 << 20):
        n += len(chunk)
nbsandbox.output({"bytes": n, "seconds": time.monotonic() - t0})`, mb))})
	bind(t, sp, "dev", map[string]map[string]string{"dev": {"big": conn}})
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/runs", "alice", map[string]any{"notebook": "big.ipynb",
		"connection_credentials": map[string]any{"big": map[string]any{"value": "user-perf"}}}, nil)
	if r.Code != 201 {
		t.Fatalf("submit: %d %s", r.Code, r.Body)
	}
	var run Run
	r.json(t, &run)

	// The fetcher's memory, every half second, while the run lasts.
	name := "nbsandbox-fetch-" + run.ID
	var mu sync.Mutex
	var samples []float64
	stop := make(chan struct{})
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(500 * time.Millisecond):
			}
			out, err := runDocker("stats", "--no-stream", "--format", "{{.MemUsage}}", name)
			if err != nil {
				continue
			}
			if mib, ok := parseMiB(strings.SplitN(out, "/", 2)[0]); ok {
				mu.Lock()
				samples = append(samples, mib)
				mu.Unlock()
			}
		}
	}()
	res := runResult(t, "alice", sp, run.ID)
	close(stop)
	if res.Status != "succeeded" {
		t.Fatalf("run: %+v", res)
	}
	var out struct {
		Bytes   int64   `json:"bytes"`
		Seconds float64 `json:"seconds"`
	}
	_ = json.Unmarshal(res.Output, &out)
	if out.Bytes != int64(mb)<<20 {
		t.Fatalf("read %d bytes, want %d", out.Bytes, int64(mb)<<20)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(samples) < 4 {
		t.Fatalf("only %d memory samples", len(samples))
	}
	idle, peak := samples[1], 0.0
	for _, s := range samples {
		peak = max(peak, s)
	}
	t.Logf("FETCHER_HTTP_PERF: %d MiB over TLS in %.1f s (%.0f MiB/s); fetcher memory idle %.0f MiB, peak %.0f MiB (%d samples)",
		mb, out.Seconds, float64(mb)/out.Seconds, idle, peak, len(samples))
}

// parseMiB reads docker stats' "12.3MiB" (or KiB, GiB).
func parseMiB(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	for unit, f := range map[string]float64{"GiB": 1024, "MiB": 1, "KiB": 1.0 / 1024, "B": 1.0 / (1 << 20)} {
		if v, ok := strings.CutSuffix(s, unit); ok {
			if n, err := strconv.ParseFloat(v, 64); err == nil {
				return n * f, true
			}
		}
	}
	return 0, false
}
