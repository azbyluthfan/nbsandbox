// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// The catalog's images on Kubernetes (docs/project/plan-images.md, I4 and
// I6): the kubelet pulls each by digest when a Pod needs it (with the
// configured imagePullSecrets). The supervisor reads each one's manifest
// by running it in a one-off Pod (export_manifest.py, no network, the run
// Pod's restrictions), checks its contract, and reads its completion
// index, once per reference (they are pinned by digest). Until then the
// image isn't ready; the runner image and the other images keep working.

// imageEntry is the supervisor's knowledge of one catalog image.
type imageEntry struct {
	state  isolation.ImageState
	read   bool      // its manifest was read (or failed to be)
	readAt time.Time // when; a failure is retried after imageRetry
	wait   time.Duration
	busy   bool
}

// imageRetry is the first wait after a failed read (a Pod that couldn't
// pull its image, a manifest refused), doubling up to an hour.
const imageRetry = time.Minute

// Want adds images to watch besides the catalog's (published function
// versions' digests).
func (s *Supervisor) Want(refs ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, ref := range refs {
		if ref == "" || ref == s.cfg.Image {
			continue
		}
		if _, ok := s.images[ref]; !ok {
			s.images[ref] = &imageEntry{state: isolation.ImageState{Err: errors.New("not checked yet")}}
		}
	}
}

// checkImages starts reading the images not read yet (or whose read
// failed a while ago) in the background, while the API answers, and
// returns their states.
func (s *Supervisor) checkImages(ctx context.Context, apiUp bool) map[string]isolation.ImageState {
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.images) == 0 {
		return nil
	}
	out := make(map[string]isolation.ImageState, len(s.images))
	for _, ref := range slices.Sorted(maps.Keys(s.images)) {
		e := s.images[ref]
		due := !e.read || (e.state.Err != nil && time.Since(e.readAt) > e.wait)
		if apiUp && due && !e.busy {
			e.busy = true
			if !e.read {
				e.state.Err = fmt.Errorf("image %s: reading its manifest", ref)
			}
			go s.readImage(context.WithoutCancel(ctx), ref)
		}
		out[ref] = e.state
	}
	return out
}

// readImage reads an image's manifest and completion index through
// one-off Pods.
func (s *Supervisor) readImage(ctx context.Context, ref string) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	st := isolation.ImageState{}
	out, imageID, err := s.runPod(ctx, "manifest", ref, []string{"python", isolation.ManifestScript})
	if err != nil {
		err = fmt.Errorf("its manifest (python %s): %w; can the cluster pull it (imagePullSecrets), and is it built FROM the runner image?",
			isolation.ManifestScript, err)
	}
	var m *deps.Manifest
	if err == nil {
		m, err = deps.ParseManifest(strings.TrimSpace(out))
	}
	if err == nil {
		err = m.CheckContract()
	}
	if err == nil {
		st.Manifest, st.Image = m, isolation.Image{ID: imageID, RepoDigests: digests(imageID)}
		cmd := []string{"python", "-c", "import base64, sys; sys.stdout.write(base64.b64encode(open(sys.argv[1], 'rb').read()).decode())",
			isolation.CompletionsPath}
		if out, _, cerr := s.runPod(ctx, "manifest", ref, cmd); cerr == nil {
			if b, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(out)); derr == nil && len(b) <= isolation.MaxCompletions {
				st.Completions = b
			}
		}
		if st.Completions == nil {
			s.cfg.Logger.Info("a catalog image has no completion index for editors", "image", ref)
		}
	} else {
		st.Err = fmt.Errorf("image %s: %w", ref, err)
	}
	s.mu.Lock()
	e := s.images[ref]
	e.busy, e.read, e.readAt, e.state = false, true, time.Now(), st
	if err != nil {
		e.wait = min(max(2*e.wait, imageRetry), time.Hour)
	} else {
		e.wait = 0
	}
	images := maps.Clone(s.status.Images) // seen at once, not at the next check
	if images == nil {
		images = map[string]isolation.ImageState{}
	}
	images[ref] = st
	s.status.Images = images
	s.mu.Unlock()
	if err != nil {
		s.cfg.Logger.Warn("a catalog image can't be used", "image", ref, "error", err)
	} else {
		s.cfg.Logger.Info("a catalog image is ready", "image", ref, "python", st.Manifest.PythonVersion,
			"packages", len(st.Manifest.Distributions), "runner", st.Manifest.RunnerVersion, "contract", st.Manifest.Contract)
	}
}
