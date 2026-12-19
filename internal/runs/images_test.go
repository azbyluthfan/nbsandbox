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
	chooser.HasRequirements = func(ctx context.Context, id string) bool {
		return e.sp.HasFile(ctx, id, images.RequirementsFile)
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

// A function version keeps the image it was published with: its calls run
// on that digest after the catalog entry moves to another; republishing
// takes the new one; once the name leaves the catalog, calls are refused
// (409). A version on default records no digest.
func TestFunctionVersionsKeepTheirImage(t *testing.T) {
	const newRef = "ghcr.io/acme/docs@sha256:d0c6"
	var mu sync.Mutex
	var started []string
	var chooser *images.Chooser
	e := newEnvWith(t, func(d *Deps, db *store.DB, _ string) {
		chooser = &images.Chooser{
			Catalog: images.NewCatalog("nbsandbox-runner:test", images.Entry{Name: "docs", Ref: testDocsRef}),
			State: func(ref string) isolation.ImageState {
				return isolation.ImageState{Image: isolation.Image{ID: "id-" + ref}}
			},
			SpaceImage: db.SpaceImage,
		}
		d.Images = chooser
	})
	e.be.behave = func(ctx context.Context, spec isolation.RunSpec, out isolation.LineSink) (isolation.RunResult, error) {
		mu.Lock()
		started = append(started, spec.Image)
		mu.Unlock()
		return succeed(0)(ctx, spec, out)
	}
	ctx := context.Background()
	sid := e.space(t, "alice")
	def, err := e.m.Publish(ctx, "alice", sid, "plain", PublishRequest{Notebook: "nb.ipynb"})
	if err != nil || def.Image.Name != images.Default || def.Image.Ref != "" {
		t.Fatalf("default version %+v %v", def.Image, err)
	}
	if err := e.db.SetSpaceImage(ctx, sid, "docs", e.m.d.Now()); err != nil {
		t.Fatal(err)
	}
	v1, err := e.m.Publish(ctx, "alice", sid, "fn", PublishRequest{Notebook: "nb.ipynb"})
	if err != nil || v1.Image.Name != "docs" || v1.Image.Ref != testDocsRef {
		t.Fatalf("v1 %+v %v", v1.Image, err)
	}

	// The operator updates the image: v1 keeps its digest.
	chooser.Catalog = images.NewCatalog("nbsandbox-runner:test", images.Entry{Name: "docs", Ref: newRef})
	if v := e.call(t, sid, 1); v.Result.Image.Ref != testDocsRef || v.Result.Image.Name != "docs" || v.Result.Image.ID != "id-"+testDocsRef {
		t.Fatalf("v1 call %+v", v.Result.Image)
	}
	v2, err := e.m.Publish(ctx, "alice", sid, "fn", PublishRequest{Notebook: "nb.ipynb"})
	if err != nil || v2.Image.Ref != newRef {
		t.Fatalf("v2 %+v %v", v2.Image, err)
	}
	if v := e.call(t, sid, 2); v.Result.Image.Ref != newRef {
		t.Fatalf("v2 call %+v", v.Result.Image)
	}
	got, err := e.m.FunctionVersion(ctx, "alice", sid, "fn", 1)
	if err != nil || got.Image.Ref != testDocsRef {
		t.Fatalf("v1 read back %+v %v", got.Image, err)
	}

	// The image leaves the catalog: its versions are refused, default's not.
	chooser.Catalog = images.NewCatalog("nbsandbox-runner:test")
	var re *images.RetiredError
	if _, _, err := e.m.Invoke(ctx, "alice", sid, "fn", InvokeRequest{Version: 1}); !errors.As(err, &re) || !strings.Contains(err.Error(), "publish it again") {
		t.Fatalf("retired: %v", err)
	}
	run, _, err := e.m.Invoke(ctx, "alice", sid, "plain", InvokeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if v := e.wait(t, "alice", sid, run.ID, true); v.Result.Image.Name != images.Default || v.Result.Image.Ref != "nbsandbox-runner:test" {
		t.Fatalf("default call %+v", v.Result.Image)
	}
	mu.Lock()
	defer mu.Unlock()
	if strings.Join(started, " ") != testDocsRef+" "+newRef+" nbsandbox-runner:test" {
		t.Fatalf("backend images %v", started)
	}
}

// call calls a version of the function fn and waits for its run.
func (e *env) call(t *testing.T, spaceID string, version int) View {
	t.Helper()
	run, _, err := e.m.Invoke(context.Background(), "alice", spaceID, "fn", InvokeRequest{Version: version})
	if err != nil {
		t.Fatal(err)
	}
	return e.wait(t, "alice", spaceID, run.ID, true)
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
