// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package images

import (
	"context"
	"errors"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

const docsRef = "ghcr.io/acme/docs@sha256:4f00000000000000000000000000000000000000000000000000000000000000"

func testCatalog() *Catalog {
	return NewCatalog("nbsandbox-runner:dev",
		Entry{Name: "docs", Ref: docsRef, Description: "LibreOffice"},
		Entry{Name: "gpu", Ref: "ghcr.io/acme/gpu@sha256:aa00000000000000000000000000000000000000000000000000000000000000", Scope: "nbsandbox.image.gpu"},
		Entry{Name: Default, Ref: "ignored"})
}

func TestCatalog(t *testing.T) {
	c := testCatalog()
	list := c.List()
	if len(list) != 3 || list[0].Name != Default || list[0].Ref != "nbsandbox-runner:dev" || list[1].Name != "docs" || list[2].Name != "gpu" {
		t.Fatalf("list %+v", list)
	}
	if e, ok := c.Get(""); !ok || e.Name != Default {
		t.Fatalf("empty name: %+v %v", e, ok)
	}
	if refs := c.Refs(); len(refs) != 2 || refs[0] != docsRef {
		t.Fatalf("refs %v", refs)
	}
	ctx := context.Background()
	for in, want := range map[string]string{"": "", "default": "", "docs": "docs"} {
		if got, err := c.CheckChoice(ctx, in); err != nil || got != want {
			t.Errorf("choice %q: %q %v", in, got, err)
		}
	}
	var ue *UnknownError
	if _, err := c.CheckChoice(ctx, "nope"); !errors.As(err, &ue) {
		t.Fatalf("unknown: %v", err)
	}
	// The scope: a token without it can't choose the image; basic auth (all
	// scopes) and a token with it can.
	var se *ScopeError
	tok := auth.WithPrincipal(ctx, auth.TokenPrincipal("alice", auth.ScopeSpacesWrite))
	if _, err := c.CheckChoice(tok, "gpu"); !errors.As(err, &se) || se.Scope != "nbsandbox.image.gpu" {
		t.Fatalf("scope: %v", err)
	}
	if _, err := c.CheckChoice(auth.WithPrincipal(ctx, auth.TokenPrincipal("alice", "nbsandbox.image.gpu")), "gpu"); err != nil {
		t.Fatal(err)
	}
	if _, err := c.CheckChoice(auth.WithPrincipal(ctx, auth.BasicPrincipal("alice")), "gpu"); err != nil {
		t.Fatal(err)
	}
}

func TestChooser(t *testing.T) {
	man, _ := deps.ParseManifest(`{"status_schema_version":2,"contract":1}`)
	spaceImage := map[string]string{"s-default": "", "s-docs": "docs", "s-retired": "old", "s-req": "docs", "s-gpu": "gpu", "s-req-default": ""}
	states := map[string]isolation.ImageState{docsRef: {Image: isolation.Image{ID: "sha256:docs"}, Manifest: man}}
	var wanted []string
	c := &Chooser{
		Catalog: testCatalog(),
		State: func(ref string) isolation.ImageState {
			if st, ok := states[ref]; ok {
				return st
			}
			return isolation.ImageState{Err: isolation.ErrImageUnknown}
		},
		Want:            func(refs ...string) { wanted = append(wanted, refs...) },
		SpaceImage:      func(_ context.Context, id string) (string, error) { return spaceImage[id], nil },
		HasRequirements: func(_ context.Context, id string) bool { return id == "s-req" || id == "s-req-default" },
	}
	ctx := auth.WithPrincipal(context.Background(), auth.TokenPrincipal("alice", auth.ScopeRuns))
	for _, id := range []string{"s-default", "s-req-default"} { // requirements.txt is the default image's business
		if ch, err := c.ForSpace(ctx, id); err != nil || !ch.Default() || ch.Ref != "nbsandbox-runner:dev" {
			t.Fatalf("%s: %+v %v", id, ch, err)
		}
	}
	if ch, err := c.ForSpace(ctx, "s-docs"); err != nil || ch.Name != "docs" || ch.Ref != docsRef || ch.ID != "sha256:docs" || ch.Manifest != man {
		t.Fatalf("docs: %+v %v", ch, err)
	}
	var re *RetiredError
	if _, err := c.ForSpace(ctx, "s-retired"); !errors.As(err, &re) || re.Name != "old" {
		t.Fatalf("retired: %v", err)
	}
	var rq *RequirementsError
	if _, err := c.ForSpace(ctx, "s-req"); !errors.As(err, &rq) {
		t.Fatalf("requirements: %v", err)
	}
	var se *ScopeError
	if _, err := c.ForSpace(ctx, "s-gpu"); !errors.As(err, &se) {
		t.Fatalf("scope: %v", err)
	}
	// Without a caller (a worker starting a queued run) the scope isn't
	// asked for; the image isn't ready yet.
	var ua *UnavailableError
	if _, err := c.ForSpace(context.Background(), "s-gpu"); !errors.As(err, &ua) {
		t.Fatalf("unavailable: %v", err)
	}

	// A version keeps its digest while the catalog keeps its name; the
	// backend is asked for the digest.
	old := "ghcr.io/acme/docs@sha256:0100000000000000000000000000000000000000000000000000000000000000"
	states[old] = isolation.ImageState{Image: isolation.Image{ID: "sha256:old"}, Manifest: man}
	if ch, err := c.ForVersion(ctx, "docs", old); err != nil || ch.Ref != old || ch.ID != "sha256:old" {
		t.Fatalf("version: %+v %v", ch, err)
	}
	if len(wanted) != 1 || wanted[0] != old {
		t.Fatalf("wanted %v", wanted)
	}
	if _, err := c.ForVersion(ctx, "old", old); !errors.As(err, &re) || !re.Version {
		t.Fatalf("retired version: %v", err)
	}
	if ch, err := c.ForVersion(ctx, "", ""); err != nil || !ch.Default() {
		t.Fatalf("default version: %+v %v", ch, err)
	}
}
