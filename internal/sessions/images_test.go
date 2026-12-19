// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package sessions

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// A session runs in its space's image, chosen when a worker starts it; one
// in a space whose image can't be used is refused when it is opened.
func TestSessionUsesTheSpaceImage(t *testing.T) {
	const docsRef = "ghcr.io/acme/docs@sha256:d0c5"
	var spaceImage atomic.Value
	spaceImage.Store("docs")
	var requirements atomic.Bool
	e := newEnvWith(t, nil, func(d *Deps) {
		d.Images = &images.Chooser{
			Catalog: images.NewCatalog("runner:test", images.Entry{Name: "docs", Ref: docsRef}),
			State: func(ref string) isolation.ImageState {
				return isolation.ImageState{Image: isolation.Image{ID: "sha256:" + ref}}
			},
			SpaceImage: func(context.Context, string) (string, error) {
				name, _ := spaceImage.Load().(string)
				return name, nil
			},
			HasRequirements: func(context.Context, string) bool { return requirements.Load() },
		}
	})
	s := e.open(t, "a.ipynb", "")
	e.attach(t, s.ID)
	if spec := e.backend.spec(s.ID); spec.Image != docsRef {
		t.Fatalf("image %q", spec.Image)
	}

	ctx := context.Background()
	requirements.Store(true)
	var rq *images.RequirementsError
	if _, _, err := e.m.Open(ctx, "alice", e.space, "b.ipynb", "", ""); !errors.As(err, &rq) {
		t.Fatalf("requirements.txt: %v", err)
	}
	requirements.Store(false)
	spaceImage.Store("gone")
	var re *images.RetiredError
	if _, _, err := e.m.Open(ctx, "alice", e.space, "b.ipynb", "", ""); !errors.As(err, &re) {
		t.Fatalf("retired: %v", err)
	}
	spaceImage.Store("")
	s = e.open(t, "c.ipynb", "")
	e.attach(t, s.ID)
	if spec := e.backend.spec(s.ID); spec.Image != "runner:test" {
		t.Fatalf("default image %q", spec.Image)
	}
}
