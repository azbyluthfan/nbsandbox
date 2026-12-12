//go:build integration

// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package integration

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"
)

// TestWorkerMemory: a Docker worker starts runs by their sizes' memory
// (runs.worker_memory). make test-worker-memory sets sizes small (512 MiB,
// the default) and large (1.5 GiB), runs.concurrency 4 and worker_memory
// 1.5 GiB. Small, large, small, small: the large run waits for the first
// small one and holds back the two behind it, then they start together.
// Off unless NBSANDBOX_TEST_WORKER_MEMORY is set.
func TestWorkerMemory(t *testing.T) {
	if os.Getenv("NBSANDBOX_TEST_WORKER_MEMORY") == "" {
		t.Skip("NBSANDBOX_TEST_WORKER_MEMORY not set (make test-worker-memory)")
	}
	sizes := []string{"small", "large", "small", "small"}
	spaces, ids := make([]string, len(sizes)), make([]string, len(sizes))
	for i, size := range sizes { // a space runs one notebook at a time: one each
		spaces[i] = space(t, "alice")
		upload(t, "alice", spaces[i], "", map[string]string{"wait.ipynb": codeNotebook("import time\ntime.sleep(12)")})
		r := startRunBody(t, "alice", spaces[i], map[string]any{"notebook": "wait.ipynb", "size": size})
		if r.Code != 201 {
			t.Fatalf("start %s: %d %s", size, r.Code, r.Body)
		}
		var run Run
		r.json(t, &run)
		ids[i] = run.ID
		time.Sleep(300 * time.Millisecond) // queue order: as listed
	}
	statuses := func() string {
		s := make([]string, len(ids))
		for i := range ids {
			s[i] = getRun(t, "alice", spaces[i], ids[i]).Status
		}
		return strings.Join(s, " ")
	}
	// waitFor polls until the statuses are want, and returns what it saw last.
	waitFor := func(want string, d time.Duration) (string, bool) {
		var got string
		for end := time.Now().Add(d); time.Now().Before(end); time.Sleep(500 * time.Millisecond) {
			if got = statuses(); got == want {
				return got, true
			}
		}
		return got, false
	}
	first, ok1 := waitFor("running queued queued queued", 60*time.Second)
	second, ok2 := waitFor("succeeded running queued queued", 90*time.Second)
	third, ok3 := waitFor("succeeded succeeded running running", 90*time.Second)
	var done int
	for i := range ids {
		if waitRun(t, "alice", spaces[i], ids[i], 3*time.Minute).Status == "succeeded" {
			done++
		}
	}
	ok := ok1 && ok2 && ok3 && done == len(ids)
	finding(t, "worker-memory", "runs small, large, small, small at once; the worker's memory fits one large or three small",
		"the large run waits for the first, the two behind it wait for the large one, then start together; all complete",
		fmt.Sprintf("%q, then %q, then %q; %d succeeded", first, second, third, done), ok)
	if !ok {
		t.Fatal("the worker didn't start runs by their memory")
	}
}
