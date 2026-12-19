// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package docker

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	cerrdefs "github.com/containerd/errdefs"

	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// The catalog's images (docs/project/plan-images.md, I4 and I6): each is
// pulled by digest if missing, then its manifest is read by running it
// (export_manifest.py, in a one-off container with no network) and its
// completion index read out of it, once per image ID. Until all that is
// done the image isn't ready; the runner image and the other images keep
// working meanwhile.

// imageEntry is the supervisor's knowledge of one catalog image.
type imageEntry struct {
	state     isolation.ImageState
	readOf    string    // the image ID whose manifest was read (or failed to read)
	readAt    time.Time // when; a failure is retried after imageRetry
	busy      bool      // a pull or a read is going on
	pullAfter time.Time // the next pull, after one failed
	pullWait  time.Duration
}

// imageRetry is how long a failed manifest read waits before it is tried
// again, and the first wait after a failed pull (doubling up to an hour).
const imageRetry = time.Minute

// Want adds images to watch besides the catalog's (a published function
// version's digest, on first use), and checks them soon.
func (s *Supervisor) Want(refs ...string) {
	added := false
	s.mu.Lock()
	for _, ref := range refs {
		if ref == "" || ref == s.cfg.Image {
			continue
		}
		if _, ok := s.images[ref]; !ok {
			s.images[ref] = &imageEntry{state: isolation.ImageState{Err: errors.New("not checked yet")}}
			added = true
		}
	}
	s.mu.Unlock()
	if added {
		s.Recheck()
	}
}

// checkImages inspects each catalog image and starts what it still needs
// (a pull, reading its manifest) in the background. It returns their
// states.
func (s *Supervisor) checkImages(ctx context.Context, call func(func(context.Context) error) error) map[string]isolation.ImageState {
	s.mu.RLock()
	refs := slices.Sorted(maps.Keys(s.images))
	s.mu.RUnlock()
	if len(refs) == 0 {
		return nil
	}
	out := make(map[string]isolation.ImageState, len(refs))
	for _, ref := range refs {
		var img Image
		inspectErr := call(func(c context.Context) (err error) { img, err = s.client.ImageInspect(c, ref); return err })
		s.mu.Lock()
		e := s.images[ref]
		switch {
		case inspectErr != nil && !cerrdefs.IsNotFound(inspectErr):
			e.state = isolation.ImageState{Err: fmt.Errorf("image %s: %w", ref, inspectErr)}
		case inspectErr != nil: // missing: pull it
			if e.busy {
				e.state = isolation.ImageState{Err: fmt.Errorf("image %s is being pulled", ref)}
			} else if time.Now().After(e.pullAfter) {
				e.busy = true
				e.state = isolation.ImageState{Err: fmt.Errorf("image %s is being pulled", ref)}
				go s.pull(context.WithoutCancel(ctx), ref)
			}
		case img.ID != e.readOf || (e.state.Err != nil && !e.busy && time.Since(e.readAt) > imageRetry):
			e.state.Image = img
			if !e.busy {
				e.busy = true
				e.state.Manifest, e.state.Completions = nil, nil
				e.state.Err = fmt.Errorf("image %s: reading its manifest", ref)
				go s.readImage(context.WithoutCancel(ctx), ref, img)
			}
		default:
			e.state.Image = img
		}
		out[ref] = e.state
		s.mu.Unlock()
	}
	return out
}

// pull pulls a missing image; a failure is retried later, waiting longer
// each time.
func (s *Supervisor) pull(ctx context.Context, ref string) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	s.cfg.Logger.Info("pulling a catalog image", "image", ref)
	err := s.client.ImagePull(ctx, ref)
	s.mu.Lock()
	e := s.images[ref]
	e.busy = false
	if err != nil {
		e.pullWait = min(max(2*e.pullWait, imageRetry), time.Hour)
		e.pullAfter = time.Now().Add(e.pullWait)
		e.state = isolation.ImageState{Err: fmt.Errorf("image %s could not be pulled (retried in %s): %w", ref, e.pullWait, err)}
	} else {
		e.pullWait, e.pullAfter = 0, time.Time{}
	}
	s.mu.Unlock()
	if err != nil {
		s.cfg.Logger.Warn("could not pull a catalog image", "image", ref, "error", err)
	} else {
		s.cfg.Logger.Info("pulled a catalog image", "image", ref)
	}
	s.Recheck()
}

// readImage reads an image's manifest by running it, checks its contract,
// and reads its completion index.
func (s *Supervisor) readImage(ctx context.Context, ref string, img Image) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Minute)
	defer cancel()
	m, err := ReadManifest(ctx, s.client, ref, s.cfg.Runtime)
	var comp []byte
	if err == nil {
		var cerr error
		if comp, cerr = ReadImageFile(ctx, s.client, ref, s.cfg.Runtime, isolation.CompletionsPath, isolation.MaxCompletions); cerr != nil {
			s.cfg.Logger.Info("a catalog image has no completion index for editors", "image", ref, "error", cerr)
		}
	}
	s.mu.Lock()
	e := s.images[ref]
	e.busy, e.readOf, e.readAt = false, img.ID, time.Now()
	e.state = isolation.ImageState{Image: img, Manifest: m, Completions: comp}
	if err != nil {
		e.state.Manifest, e.state.Err = nil, fmt.Errorf("image %s: %w", ref, err)
	}
	s.mu.Unlock()
	if err != nil {
		s.cfg.Logger.Warn("a catalog image can't be used", "image", ref, "error", err)
	} else {
		s.cfg.Logger.Info("a catalog image is ready", "image", ref, "python", m.PythonVersion, "packages", len(m.Distributions),
			"runner", m.RunnerVersion, "contract", m.Contract)
	}
	s.Recheck()
}

// ReadManifest reads an image's manifest by running export_manifest.py in
// it, and checks it speaks a contract this nbsandboxd supports.
func ReadManifest(ctx context.Context, c Client, ref, runtime string) (*deps.Manifest, error) {
	out, err := RunInImage(ctx, c, ref, runtime, []string{"python", isolation.ManifestScript}, 4<<20)
	if err != nil {
		return nil, fmt.Errorf("its manifest (python %s): %w; is it built FROM the runner image?", isolation.ManifestScript, err)
	}
	m, err := deps.ParseManifest(strings.TrimSpace(string(out)))
	if err != nil {
		return nil, err
	}
	if err := m.CheckContract(); err != nil {
		return nil, err
	}
	return m, nil
}
