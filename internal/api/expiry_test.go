// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// A space's expiry over REST: set at creation, shown in every view,
// changed and removed by owners, validated as 400 bad_request.
func TestSpaceExpiry(t *testing.T) {
	e := newEnv(t)
	create := func(body string) (int, spaceJSON, string) {
		rec := e.req("POST", "/v1/spaces", "alice", strings.NewReader(body), "application/json")
		var sp spaceJSON
		_ = json.Unmarshal(rec.Body.Bytes(), &sp)
		return rec.Code, sp, rec.Body.String()
	}
	before := time.Now()
	code, sp, body := create(`{"name":"chat","expires_after":"24h"}`)
	if code != http.StatusCreated || sp.ExpiresAfter == nil || *sp.ExpiresAfter != "24h" || sp.ExpiresAt == nil ||
		sp.ExpiresAt.Before(before.Add(24*time.Hour-time.Second)) {
		t.Fatalf("create: %d %s", code, body)
	}
	if code, sp, body := create(`{"name":"plain"}`); code != http.StatusCreated || sp.ExpiresAfter != nil || sp.ExpiresAt != nil ||
		!strings.Contains(body, `"expires_after":null`) || !strings.Contains(body, `"expires_at":null`) {
		t.Fatalf("no expiry: %d %s", code, body)
	}
	if code, sp, body := create(`{"expires_after":7200}`); code != http.StatusCreated || sp.ExpiresAfter == nil || *sp.ExpiresAfter != "2h" {
		t.Fatalf("seconds: %d %s", code, body)
	}
	if code, sp, body := create(`{"expires_after":null}`); code != http.StatusCreated || sp.ExpiresAfter != nil {
		t.Fatalf("null: %d %s", code, body)
	}
	for _, bad := range []string{`"30m"`, `"8761h"`, `"soon"`, `-5`, `1.5`, `true`, `""`} {
		if code, _, body := create(`{"expires_after":` + bad + `}`); code != http.StatusBadRequest || !strings.Contains(body, `"bad_request"`) ||
			!strings.Contains(body, "expires_after") {
			t.Errorf("expires_after %s: %d %s", bad, code, body)
		}
	}

	rec := e.req("GET", "/v1/spaces/"+sp.ID, "alice", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"expires_after":"24h"`) {
		t.Fatalf("get: %d %s", rec.Code, rec.Body)
	}
	rec = e.req("GET", "/v1/spaces", "alice", nil, "")
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"expires_after":"24h"`) {
		t.Fatalf("list: %d %s", rec.Code, rec.Body)
	}

	patch := func(user, body string) (int, string) {
		rec := e.req("PATCH", "/v1/spaces/"+sp.ID, user, strings.NewReader(body), "application/json")
		return rec.Code, rec.Body.String()
	}
	if code, body := patch("alice", `{"expires_after":"72h"}`); code != http.StatusOK || !strings.Contains(body, `"expires_after":"72h"`) ||
		!strings.Contains(body, `"name":"chat"`) {
		t.Fatalf("change: %d %s", code, body)
	}
	if code, body := patch("alice", `{"expires_after":"1m"}`); code != http.StatusBadRequest {
		t.Fatalf("too short: %d %s", code, body)
	}
	// A writer can't change it; someone without a role doesn't see the space.
	if rec := e.req("PUT", "/v1/spaces/"+sp.ID+"/members/bob", "alice", strings.NewReader(`{"role":"write"}`), "application/json"); rec.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", rec.Code, rec.Body)
	}
	if code, body := patch("bob", `{"expires_after":null}`); code != http.StatusForbidden {
		t.Fatalf("writer: %d %s", code, body)
	}
	if code, body := patch("root", `{"expires_after":null}`); code != http.StatusNotFound {
		t.Fatalf("no role: %d %s", code, body)
	}
	if code, body := patch("alice", `{"name":"done","expires_after":null}`); code != http.StatusOK ||
		!strings.Contains(body, `"expires_after":null`) || !strings.Contains(body, `"name":"done"`) {
		t.Fatalf("remove: %d %s", code, body)
	}
	if code, body := patch("alice", `{"expires_after":0}`); code != http.StatusOK || !strings.Contains(body, `"expires_after":null`) {
		t.Fatalf("remove with 0: %d %s", code, body)
	}
}
