// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// A package build's Pod (docs/project/plan-v0.6.md, V10): a run's restrictions, no
// API credentials or DNS, and the gateway as its only way to the index.
func TestBuildPackagesPod(t *testing.T) {
	spec := isolation.BuildSpec{ID: "abc", Worker: "w1", Image: "builder:dev", Gateway: "nbsandbox-gateway:3128", GatewayToken: "tok",
		Limits: isolation.Limits{MemoryBytes: 1 << 30, NanoCPUs: 1e9, TmpfsBytes: 256 << 20}}
	p := buildPackagesPod(Config{Namespace: "runs", RuntimeClass: "gvisor"}, spec, "10.96.0.9:3128")
	env := map[string]string{}
	var build, files corev1.Container
	for _, c := range p.Spec.Containers {
		switch c.Name {
		case buildContainer:
			build = c
			for _, e := range c.Env {
				env[e.Name] = e.Value
			}
		case filesContainer:
			files = c
		}
	}
	readOnlyIn := false
	for _, m := range build.VolumeMounts {
		if m.Name == "in" {
			readOnlyIn = m.ReadOnly
		}
	}
	rows := map[string]bool{
		"a build Pod":           p.Labels[LabelRole] == "build" && p.Labels[LabelBuild] == "abc" && p.Labels[LabelBuildWorker] == "w1",
		"no API credentials":    !*p.Spec.AutomountServiceAccountToken && !*p.Spec.EnableServiceLinks,
		"no DNS":                p.Spec.DNSPolicy == corev1.DNSNone,
		"the gateway as proxy":  env["HTTPS_PROXY"] == "http://build:tok@10.96.0.9:3128" && env["HTTP_PROXY"] == env["HTTPS_PROXY"],
		"hardened":              *build.SecurityContext.ReadOnlyRootFilesystem && !*build.SecurityContext.AllowPrivilegeEscalation,
		"the request read-only": readOnlyIn,
		"the files container":   files.Image == "builder:dev" && len(files.VolumeMounts) == 2,
		"the limits":            build.Resources.Limits.Memory().Value() == 1<<30 && build.Resources.Requests.Memory().Value() == 1<<30,
		"the runtime class":     p.Spec.RuntimeClassName != nil && *p.Spec.RuntimeClassName == "gvisor",
		"waits for its request": strings.Contains(strings.Join(build.Command, " "), buildStaged),
	}
	for name, ok := range rows {
		if !ok {
			t.Errorf("%s", name)
		}
	}

	// Without the gateway (connections off), a build can't start.
	b := NewBackend(Config{Namespace: "runs"}, fake.NewClientset(), nil, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, err := b.BuildPackages(context.Background(), isolation.BuildSpec{ID: "x"}, nil); !errors.Is(err, isolation.ErrStart) ||
		!strings.Contains(err.Error(), "connections") {
		t.Fatalf("without the gateway: %v", err)
	}
}

// A run's or session's package set: a volume the files container fills,
// read-only for the notebook.
func TestPodPackages(t *testing.T) {
	spec := testSpec()
	spec.PackagesDir = t.TempDir()
	p := buildPod(Config{Namespace: "runs"}, spec)
	mounts := map[string]corev1.VolumeMount{}
	for _, c := range p.Spec.Containers {
		for _, m := range c.VolumeMounts {
			if m.Name == "packages" {
				mounts[c.Name] = m
			}
		}
	}
	if m := mounts[runnerContainer]; m.MountPath != isolation.PackagesPath || !m.ReadOnly {
		t.Fatalf("the runner's: %+v", m)
	}
	if m := mounts[filesContainer]; m.MountPath != isolation.PackagesPath || m.ReadOnly {
		t.Fatalf("the files container's: %+v", m)
	}
	for _, v := range buildPod(Config{Namespace: "runs"}, testSpec()).Spec.Volumes {
		if v.Name == "packages" {
			t.Fatal("a run without packages got the volume")
		}
	}
}
