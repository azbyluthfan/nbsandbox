// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/api"
	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/completions"
	"github.com/azbyluthfan/nbsandbox/internal/config"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/obs"
)

// newCatalog is the image catalog of the settings (images.catalog), with
// the runner image (docker.image) as default.
func newCatalog(cfg config.Settings) *images.Catalog {
	var entries []images.Entry
	for _, name := range cfg.ImageNames() {
		c := cfg.Images.Catalog[name]
		entries = append(entries, images.Entry{Name: name, Ref: c.Ref, Description: c.Description, Scope: c.Scope, Trusted: c.Trusted})
	}
	return images.NewCatalog(cfg.Docker.Image, entries...)
}

// imagePublishers store each catalog image's completion index, one
// publisher per image.
type imagePublishers struct {
	ctx   context.Context //nolint:containedctx // the process's: indexes are stored in the background
	blobs blob.Store
	log   *slog.Logger
	def   *completions.Publisher

	mu  sync.Mutex
	per map[string]*completions.Publisher
}

func newImagePublishers(ctx context.Context, blobs blob.Store, def *completions.Publisher, log *slog.Logger) *imagePublishers {
	return &imagePublishers{ctx: ctx, blobs: blobs, def: def, log: log, per: map[string]*completions.Publisher{}}
}

// ref is the stored completion index of the image ref ("" the runner
// image's), or nil.
func (p *imagePublishers) ref(st isolation.Status, ref string) *completions.Ref {
	if p == nil {
		return nil
	}
	if ref == "" || ref == st.Ref {
		return p.def.Ref(st.Completions)
	}
	idx := st.StateOf(ref).Completions
	if len(idx) == 0 {
		return nil
	}
	p.mu.Lock()
	pub, ok := p.per[ref]
	if !ok {
		pub = completions.NewPublisher(p.ctx, p.blobs, p.log)
		p.per[ref] = pub
	}
	p.mu.Unlock()
	return pub.Ref(idx)
}

// workerImage is what a worker publishes about one catalog image (the
// workers table's images column, by reference).
type workerImage struct {
	ID          string           `json:"id,omitempty"`
	RepoDigests []string         `json:"repo_digests,omitempty"`
	Manifest    *deps.Manifest   `json:"manifest,omitempty"`
	Completions *completions.Ref `json:"completions,omitempty"`
	Err         string           `json:"error,omitempty"`
}

// workerImages is a worker's images column: each image it watches besides
// the runner image.
func workerImages(st isolation.Status, pubs *imagePublishers) string {
	out := make(map[string]workerImage, len(st.Images))
	for ref := range st.Images {
		s := st.StateOf(ref)
		w := workerImage{ID: s.Image.ID, RepoDigests: s.Image.RepoDigests, Manifest: s.Manifest, Completions: pubs.ref(st, ref)}
		if s.Err != nil {
			w.Err = s.Err.Error()
		}
		out[ref] = w
	}
	b, _ := json.Marshal(out)
	return string(b)
}

// parseWorkerImages reads a worker's images column back.
func parseWorkerImages(s string) map[string]workerImage {
	var raw map[string]struct {
		workerImage
		Manifest json.RawMessage `json:"manifest,omitempty"`
	}
	if json.Unmarshal([]byte(s), &raw) != nil {
		return nil
	}
	out := make(map[string]workerImage, len(raw))
	for ref, r := range raw {
		w := r.workerImage
		w.Manifest = nil
		if len(r.Manifest) > 0 {
			if m, err := deps.ParseManifest(string(r.Manifest)); err == nil {
				w.Manifest = m
			}
		}
		out[ref] = w
	}
	return out
}

// imageRuntime is GET /v1/runtime?image=<name>: the runner image's view
// (limits, runtime, the backend) with the image's own details.
func imageRuntime(base api.RuntimeInfo, e images.Entry, w workerImage) (api.RuntimeInfo, error) {
	if w.Err != "" {
		return api.RuntimeInfo{}, &images.UnavailableError{Name: e.Name, Reason: w.Err}
	}
	if w.Manifest == nil {
		return api.RuntimeInfo{}, &images.UnavailableError{Name: e.Name, Reason: "its manifest isn't read yet"}
	}
	info := base
	info.Image.Name, info.Image.Ref, info.Image.ID, info.Image.RepoDigests = e.Name, e.Ref, w.ID, w.RepoDigests
	if info.Image.RepoDigests == nil {
		info.Image.RepoDigests = []string{}
	}
	info.PythonVersion = w.Manifest.PythonVersion
	info.Packages = w.Manifest.Distributions
	info.Modules = w.Manifest.Modules()
	info.Completions = w.Completions
	return info, nil
}

// imageState turns what a worker published back into an image state.
func (w workerImage) state() isolation.ImageState {
	st := isolation.ImageState{Image: isolation.Image{ID: w.ID, RepoDigests: w.RepoDigests}, Manifest: w.Manifest}
	if w.Err != "" {
		st.Err = errors.New(w.Err)
	} else if w.Manifest == nil {
		st.Err = errors.New("its manifest isn't read yet")
	}
	return st
}

// runnerImageCheck is the "runner_image" readiness check: not ready when
// the runner image isn't; a catalog image that isn't ready is reported
// without making the process unready (the other images keep working).
func runnerImageCheck(sup backendSupervisor) func(context.Context) error {
	return func(ctx context.Context) error {
		if err := sup.ImageCheck(ctx); err != nil {
			return err
		}
		if err := isolation.ImagesCheck(sup.Status().Images); err != nil {
			return obs.Degraded(err)
		}
		return nil
	}
}

// wantVersionImages keeps the digests that published function versions run
// on watched by this worker's supervisor (pulled and read, as the catalog's
// are), every minute until ctx ends: a call can start on any worker, so
// each has them ready before the first call rather than refusing it.
// Versions whose image name the catalog no longer has are refused anyway.
func wantVersionImages(ctx context.Context, refs func(context.Context) (map[string]string, error), catalog *images.Catalog,
	w isolation.ImageWanter, log *slog.Logger) {
	for {
		byRef, err := refs(ctx)
		if err != nil && ctx.Err() == nil {
			log.Warn("could not list the images of published function versions", "error", err)
		}
		var want []string
		for ref, name := range byRef {
			if _, ok := catalog.Get(name); ok {
				want = append(want, ref)
			}
		}
		w.Want(want...)
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Minute):
		}
	}
}
