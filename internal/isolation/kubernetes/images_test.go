// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// A catalog image runs in a run Pod and a session Pod as given, with the
// runner command nbsandboxd sets, and the imagePullSecrets on each.
func TestPodsCarryTheImageAndPullSecrets(t *testing.T) {
	const ref = "ghcr.io/acme/docs@sha256:d0c5"
	cfg := Config{Namespace: "runs", WorkerID: "w1", SpaceBytes: 1 << 30, ImagePullSecrets: []string{"acme-registry", "other"}}
	spec := testSpec()
	spec.Image = ref
	sspec := isolation.SessionSpec{SessionID: "33333333-3333-4333-8333-333333333333", SpaceID: spec.SpaceID, Image: ref, Limits: spec.Limits}
	for _, pod := range []*corev1.Pod{buildPod(cfg, spec), buildSessionPod(cfg, sspec)} {
		if len(pod.Spec.ImagePullSecrets) != 2 || pod.Spec.ImagePullSecrets[0].Name != "acme-registry" || pod.Spec.ImagePullSecrets[1].Name != "other" {
			t.Errorf("%s: pull secrets %+v", pod.Name, pod.Spec.ImagePullSecrets)
		}
		for _, c := range pod.Spec.Containers {
			if c.Image != ref {
				t.Errorf("%s/%s: image %q", pod.Name, c.Name, c.Image)
			}
		}
	}
	run := buildPod(cfg, spec).Spec.Containers[0]
	if strings.Join(run.Args[:2], " ") != "python "+isolation.RunnerScript {
		t.Errorf("runner command %v %v", run.Command, run.Args)
	}
	if p := buildPod(Config{Namespace: "runs"}, spec); p.Spec.ImagePullSecrets != nil {
		t.Errorf("no secrets configured: %+v", p.Spec.ImagePullSecrets)
	}
}

// The supervisor reads each catalog image's manifest and completions in a
// one-off Pod of that image, checks its contract, and retries a failure
// later; the runner image and the other images aren't held up.
func TestSupervisorReadsCatalogImages(t *testing.T) {
	const good, old, gone = "ghcr.io/acme/docs@sha256:aa", "ghcr.io/acme/old@sha256:bb", "ghcr.io/acme/gone@sha256:cc"
	client := fake.NewClientset(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "runs"}})
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := NewSupervisor(NewBackend(Config{Namespace: "runs", WorkerID: "w1"}, client, nil, log),
		SupervisorConfig{Image: "runner:1", Images: []string{good, old}, Logger: log})
	withContract := strings.Replace(manifest, `{`, `{"contract":1,"runner_version":"0.8.0",`, 1)
	var mu sync.Mutex
	var podImages []string
	s.runPod = func(_ context.Context, role, image string, cmd []string) (string, string, error) {
		mu.Lock()
		podImages = append(podImages, image)
		mu.Unlock()
		switch {
		case role == "probe":
			return "PROBE DONE\n", "", nil
		case image == gone:
			return "", "", errors.New("ErrImagePull: not found")
		case cmd[1] == "-c": // the completion index
			return base64.StdEncoding.EncodeToString([]byte("index of " + image)), "", nil
		case image == old: // built from an older runner: no contract
			return manifest, "ghcr.io/acme/old@sha256:bb", nil
		case image == good:
			return withContract, "ghcr.io/acme/docs@sha256:aa", nil
		}
		return manifest, "docker.io/library/runner@sha256:abc", nil
	}
	ctx := context.Background()
	s.apply(s.check(ctx), true)
	s.Want(gone)
	waitFor := func(what string, ok func(isolation.Status) bool) isolation.Status {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for {
			s.apply(s.check(ctx), false)
			st := s.Status()
			if ok(st) {
				return st
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: %+v", what, st.Images)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	st := waitFor("all read", func(st isolation.Status) bool {
		return st.Images[good].Manifest != nil && st.Images[old].Err != nil && strings.Contains(st.Images[gone].Err.Error(), "ErrImagePull")
	})
	if !st.Up || st.Manifest == nil {
		t.Fatalf("the runner image held up: %+v", st)
	}
	g := st.StateOf(good)
	if g.Err != nil || g.Image.ID != good || string(g.Completions) != "index of "+good || g.Manifest.RunnerVersion != "0.8.0" {
		t.Fatalf("good %+v", g)
	}
	if err := st.StateOf(old).Err; err == nil || !strings.Contains(err.Error(), "rebuild it FROM the runner image") {
		t.Fatalf("old: %v", err)
	}
	if err := st.StateOf(gone).Err; !strings.Contains(err.Error(), "imagePullSecrets") {
		t.Fatalf("gone: %v", err)
	}
	if err := isolation.ImagesCheck(st.Images); err == nil || !strings.Contains(err.Error(), old) {
		t.Fatalf("check: %v", err)
	}
	// Read once per reference: the next checks start no Pod for good.
	mu.Lock()
	n := 0
	for _, im := range podImages {
		if im == good {
			n++
		}
	}
	mu.Unlock()
	s.apply(s.check(ctx), false)
	mu.Lock()
	m := 0
	for _, im := range podImages {
		if im == good {
			m++
		}
	}
	mu.Unlock()
	if n != 2 || m != 2 { // the manifest and the completion index
		t.Fatalf("pods of the good image: %d then %d", n, m)
	}
}
