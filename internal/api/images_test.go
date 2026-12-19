// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/images"
)

// A space's image over REST: every view names it (default without one);
// an image the catalog doesn't have is 400; an owner sets it back to
// default.
func TestSpaceImage(t *testing.T) {
	e := newEnv(t)
	rec := e.req("POST", "/v1/spaces", "alice", strings.NewReader(`{"name":"a","image":"default"}`), "application/json")
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"image":"default"`) {
		t.Fatalf("create: %d %s", rec.Code, rec.Body)
	}
	if rec := e.req("POST", "/v1/spaces", "alice", strings.NewReader(`{"name":"b","image":"documents"}`), "application/json"); rec.Code != http.StatusBadRequest ||
		!strings.Contains(rec.Body.String(), "documents") {
		t.Fatalf("unknown image: %d %s", rec.Code, rec.Body)
	}
	rec = e.req("POST", "/v1/spaces", "alice", strings.NewReader(`{"name":"c"}`), "application/json")
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"image":"default"`) {
		t.Fatalf("no image: %d %s", rec.Code, rec.Body)
	}
	id := strings.Split(strings.Split(rec.Body.String(), `"id":"`)[1], `"`)[0]
	if rec := e.req("PATCH", "/v1/spaces/"+id, "alice", strings.NewReader(`{"image":"documents"}`), "application/json"); rec.Code != http.StatusBadRequest {
		t.Fatalf("patch unknown: %d %s", rec.Code, rec.Body)
	}
	if rec := e.req("PATCH", "/v1/spaces/"+id, "alice", strings.NewReader(`{"image":"default"}`), "application/json"); rec.Code != http.StatusOK ||
		!strings.Contains(rec.Body.String(), `"image":"default"`) {
		t.Fatalf("patch: %d %s", rec.Code, rec.Body)
	}
	if rec := e.req("GET", "/v1/runtime?image=default", "alice", nil, ""); rec.Code != http.StatusOK {
		t.Fatalf("runtime: %d %s", rec.Code, rec.Body)
	}
}

// The image errors' statuses: retired 409, scope 403 with the scope in
// WWW-Authenticate, requirements.txt and unknown 400, not ready 503 with
// Retry-After.
func TestImageErrors(t *testing.T) {
	for _, c := range []struct {
		err    error
		status int
		code   string
	}{
		{&images.RetiredError{Name: "old"}, http.StatusConflict, CodeConflict},
		{&images.ScopeError{Name: "gpu", Scope: "nbsandbox.image.gpu"}, http.StatusForbidden, CodeForbidden},
		{&images.RequirementsError{Name: "docs"}, http.StatusBadRequest, CodeBadRequest},
		{&images.UnknownError{Name: "x"}, http.StatusBadRequest, CodeBadRequest},
		{&images.UnavailableError{Name: "docs", Reason: "being pulled"}, http.StatusServiceUnavailable, CodeImageUnavailable},
	} {
		rec := httptest.NewRecorder()
		writeRunError(rec, httptest.NewRequest("POST", "/v1/spaces/x/runs", nil), c.err)
		if rec.Code != c.status || decodeError(t, rec).Code != c.code {
			t.Errorf("%T: %d %s", c.err, rec.Code, rec.Body)
		}
		var se *images.ScopeError
		if errors.As(c.err, &se) && !strings.Contains(rec.Header().Get("WWW-Authenticate"), "nbsandbox.image.gpu") {
			t.Errorf("scope header %q", rec.Header().Get("WWW-Authenticate"))
		}
		var ua *images.UnavailableError
		if errors.As(c.err, &ua) && rec.Header().Get("Retry-After") == "" {
			t.Error("no Retry-After")
		}
	}
}
