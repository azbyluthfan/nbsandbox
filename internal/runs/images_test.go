// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"sync"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

const testDocsRef = "ghcr.io/acme/docs@sha256:d0c5"

// A space's image: its runs run in it (the backend gets its reference,
// the result names it), the dependency check uses its manifest, and runs
// are refused when the image is retired (409), out of the caller's scope
// (403), not ready (503), or the space has a requirements.txt (400).
func TestRunsUseTheSpaceImage(t *testing.T) {
	docs, err := deps.ParseManifest(`{"status_schema_version":2,"contract":1,"distributions":{"pandas":"3","torch":"2"},` +
		`"import_names":{"pandas":["pandas"],"torch":["torch"]},"stdlib":["os"]}`)
	if err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	state := isolation.ImageState{Image: isolation.Image{ID: "sha256:docs"}, Manifest: docs}
	var chooser *images.Chooser
	e := newEnvWith(t, func(d *Deps, db *store.DB, _ string) {
		chooser = &images.Chooser{
			Catalog: images.NewCatalog("nbsandbox-runner:test",
				images.Entry{Name: "docs", Ref: testDocsRef}, images.Entry{Name: "gpu", Ref: testDocsRef, Scope: "nbsandbox.image.gpu"}),
			State: func(ref string) isolation.ImageState {
				mu.Lock()
				defer mu.Unlock()
				if ref == testDocsRef {
					return state
				}
				return isolation.ImageState{}
			},
			SpaceImage: db.SpaceImage,
		}
		d.Images = chooser
	})
	var started []string
	e.be.behave = func(ctx context.Context, spec isolation.RunSpec, out isolation.LineSink) (isolation.RunResult, error) {
		mu.Lock()
		started = append(started, spec.Image)
		mu.Unlock()
		return succeed(0)(ctx, spec, out)
	}
	ctx := context.Background()
	sid := e.space(t, "alice")
	chooser.HasRequirements = func(_ context.Context, id string) bool {
		return e.sp.SpaceEntryExists(id, images.RequirementsFile)
	}
	if err := e.db.SetSpaceImage(ctx, sid, "docs", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	v := e.submit(t, "alice", sid, `{}`)
	if len(v.DependencyWarnings) != 0 { // torch is in the docs image
		t.Fatalf("warnings %+v", v.DependencyWarnings)
	}
	v = e.wait(t, "alice", sid, v.ID, true)
	if v.Status != StatusSucceeded || v.Result.Image.Name != "docs" || v.Result.Image.Ref != testDocsRef || v.Result.Image.ID != "sha256:docs" {
		t.Fatalf("view %+v %+v", v, v.Result)
	}
	mu.Lock()
	if len(started) != 1 || started[0] != testDocsRef {
		t.Fatalf("backend images %v", started)
	}
	mu.Unlock()

	submit := func(ctx context.Context) error {
		_, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "nb.ipynb", Parameters: json.RawMessage(`{}`)})
		return err
	}
	// Not ready on the workers: 503 with the reason.
	mu.Lock()
	state = isolation.ImageState{Err: errors.New("image is being pulled")}
	mu.Unlock()
	var ua *images.UnavailableError
	if err := submit(ctx); !errors.As(err, &ua) || !strings.Contains(err.Error(), "being pulled") {
		t.Fatalf("unavailable: %v", err)
	}
	mu.Lock()
	state = isolation.ImageState{Image: isolation.Image{ID: "sha256:docs"}, Manifest: docs}
	mu.Unlock()

	// The image's scope.
	if err := e.db.SetSpaceImage(ctx, sid, "gpu", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	var se *images.ScopeError
	tok := auth.WithPrincipal(ctx, auth.TokenPrincipal("alice", auth.ScopeRuns))
	if err := submit(tok); !errors.As(err, &se) {
		t.Fatalf("scope: %v", err)
	}
	if err := submit(auth.WithPrincipal(ctx, auth.TokenPrincipal("alice", auth.ScopeRuns, "nbsandbox.image.gpu"))); err != nil {
		t.Fatalf("with the scope: %v", err)
	}
	e.waitIdle(t, "alice", sid)

	// Retired: removed from the catalog.
	if err := e.db.SetSpaceImage(ctx, sid, "old", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	var re *images.RetiredError
	if err := submit(ctx); !errors.As(err, &re) {
		t.Fatalf("retired: %v", err)
	}

	// requirements.txt: refused, naming the file and the image.
	if err := e.db.SetSpaceImage(ctx, sid, "docs", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	upload(t, e.sp, "alice", sid, "requirements.txt", "requests\n")
	var rq *images.RequirementsError
	if err := submit(ctx); !errors.As(err, &rq) || !strings.Contains(err.Error(), "requirements.txt") || !strings.Contains(err.Error(), `"docs"`) {
		t.Fatalf("requirements: %v", err)
	}
	// The default image takes it.
	if err := e.db.SetSpaceImage(ctx, sid, "", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	if err := submit(ctx); err != nil {
		t.Fatalf("default with requirements: %v", err)
	}
}

// waitIdle waits until the space has no queued or running run.
func (e *env) waitIdle(t *testing.T, owner, spaceID string) {
	t.Helper()
	items, _, err := e.m.List(context.Background(), owner, spaceID, ListFilter{}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range items {
		e.wait(t, owner, spaceID, v.ID, true)
	}
}

func upload(t *testing.T, sp *spaces.Service, owner, spaceID, name, body string) {
	t.Helper()
	done := false
	if _, err := sp.Upload(context.Background(), owner, spaceID, "", func() (*spaces.UploadPart, error) {
		if done {
			return nil, io.EOF
		}
		done = true
		return &spaces.UploadPart{Name: name, Body: strings.NewReader(body)}, nil
	}); err != nil {
		t.Fatal(err)
	}
}
