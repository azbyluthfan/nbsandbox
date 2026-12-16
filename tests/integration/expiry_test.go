// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Expiring spaces end to end (docs/use/spaces-and-files.md#expiry). They
// run with make test-expiry, which allows expiries of seconds
// (NBSANDBOX_SPACES_MIN_EXPIRY, a test-only knob) and cleans up every 10 s
// (runs.cleanup_every's shortest).

func needExpiry(t *testing.T) {
	t.Helper()
	if os.Getenv("NBSANDBOX_TEST_EXPIRY") == "" {
		t.Skip("expiries of seconds: make test-expiry")
	}
}

type expiringJSON struct {
	ID           string     `json:"id"`
	ExpiresAfter *string    `json:"expires_after"`
	ExpiresAt    *time.Time `json:"expires_at"`
}

// expiringSpace creates a space for user that expires after after; when
// the test ends it is deleted unless it has expired already.
func expiringSpace(t *testing.T, user, after string) expiringJSON {
	t.Helper()
	r := jsonCall(t, "POST", "/v1/spaces", user, map[string]string{"name": t.Name(), "expires_after": after}, nil)
	if r.Code != http.StatusCreated {
		t.Fatalf("create space: %d %s", r.Code, r.Body)
	}
	var sp expiringJSON
	r.json(t, &sp)
	if sp.ExpiresAfter == nil || *sp.ExpiresAfter != after || sp.ExpiresAt == nil {
		t.Fatalf("created without its expiry: %s", r.Body)
	}
	t.Cleanup(func() {
		if r := call(t, "DELETE", "/v1/spaces/"+sp.ID, user, nil, nil); r.Code != http.StatusNoContent && r.Code != http.StatusNotFound {
			t.Errorf("delete space: %d %s", r.Code, r.Body)
		}
	})
	return sp
}

// waitGone waits for the cleanup to delete a space.
func waitGone(t *testing.T, user, id string, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if call(t, "GET", "/v1/spaces/"+id, user, nil, nil).Code == http.StatusNotFound {
			return
		}
		time.Sleep(time.Second)
	}
	t.Fatalf("space %s still there after %s", id, timeout)
}

func spaceThere(t *testing.T, user, id string) bool {
	t.Helper()
	return call(t, "GET", "/v1/spaces/"+id, user, nil, nil).Code == http.StatusOK
}

// An unused space past its expiry is deleted, with a log line and an audit
// row; one with an open session, or a schedule that is on, is not. Once its
// session ends, the busy one expires too.
func TestSpaceExpiry(t *testing.T) {
	needExpiry(t)
	idle := expiringSpace(t, "alice", "15s")
	time.Sleep(3 * time.Second) // use moves the expiry by a tenth of it at least
	upload(t, "alice", idle.ID, "", map[string]string{"data.csv": "a,b\n1,2\n"})
	// The upload is use: the expiry moved forward.
	var after expiringJSON
	call(t, "GET", "/v1/spaces/"+idle.ID, "alice", nil, nil).json(t, &after)
	if after.ExpiresAt == nil || !after.ExpiresAt.After(*idle.ExpiresAt) {
		t.Errorf("an upload didn't move the expiry: %v then %v", idle.ExpiresAt, after.ExpiresAt)
	}

	busy := expiringSpace(t, "alice", "15s")
	upload(t, "alice", busy.ID, "", map[string]string{"nb.ipynb": codeNotebook("1")})
	s := openSession(t, "alice", busy.ID, "nb.ipynb", "read-only")

	kept := expiringSpace(t, "alice", "15s")
	upload(t, "alice", kept.ID, "", map[string]string{"nb.ipynb": codeNotebook("1")})
	createSchedule(t, "alice", kept.ID, map[string]any{"name": "nightly", "notebook": "nb.ipynb", "cron": "0 3 * * *"})

	waitGone(t, "alice", idle.ID, 90*time.Second)
	// Two more cleanup passes: the others are past their expiry too, and kept.
	time.Sleep(25 * time.Second)
	if !spaceThere(t, "alice", busy.ID) {
		t.Fatal("a space with an open session expired")
	}
	if !spaceThere(t, "alice", kept.ID) {
		t.Fatal("a space with a schedule that is on expired")
	}
	if !onKubernetes {
		logs, _ := runDocker("compose", "-f", composeFile, "logs", "--no-log-prefix", "--since", "10m")
		var logged, audited bool
		for _, l := range strings.Split(logs, "\n") {
			if !strings.Contains(l, idle.ID) {
				continue
			}
			logged = logged || strings.Contains(l, "deleted an expired space")
			audited = audited || (strings.Contains(l, "audit") && strings.Contains(l, "space.expired") && strings.Contains(l, "nbsandbox"))
		}
		if !logged || !audited {
			t.Errorf("the expiry's log line %v, its audit row %v", logged, audited)
		}
	}

	// The session's end is use: the space expires 15 s after it.
	if r := call(t, "DELETE", "/v1/spaces/"+busy.ID+"/sessions/"+s.ID, "alice", nil, nil); r.Code != http.StatusOK {
		t.Fatalf("end session: %d %s", r.Code, r.Body)
	}
	waitGone(t, "alice", busy.ID, 90*time.Second)
	if !spaceThere(t, "alice", kept.ID) {
		t.Fatal("a space with a schedule that is on expired")
	}
}
