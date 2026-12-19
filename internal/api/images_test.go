// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/images"
)

const testImageRef = "ghcr.io/acme/docs@sha256:d0c5"

// GET /v1/images: the catalog, default first, each with whether the
// caller may use it and its state on the workers.
func TestListImages(t *testing.T) {
	e := newEnv(t)
	rec := e.req("GET", "/v1/images", "alice", nil, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	var list struct{ Items []ImageInfo }
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Items) != 2 || !list.Items[0].Default || list.Items[0].Name != "default" || list.Items[1].Name != "docs" ||
		list.Items[1].Ref != testImageRef || list.Items[1].Scope != "nbsandbox.image.docs" || !list.Items[1].Usable ||
		list.Items[1].Status != "ready" || list.Items[1].Packages != 1 || list.Items[1].Description != "Documents" {
		t.Fatalf("%+v", list.Items)
	}
	// A token without the image's scope: listed, not usable.
	items := ListImages(auth.WithPrincipal(context.Background(), auth.TokenPrincipal("alice", auth.ScopeRead)), e.deps.Images,
		func(string) (RuntimeInfo, error) { return RuntimeInfo{}, errors.New("being pulled") })
	if items[1].Usable || items[1].Status != "unavailable" || items[1].Message != "being pulled" || !items[0].Usable {
		t.Fatalf("%+v", items)
	}
}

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
