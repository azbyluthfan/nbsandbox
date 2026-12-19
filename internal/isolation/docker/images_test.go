// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package docker

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"slices"
	"strings"
	"sync"
	"testing"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/moby/moby/api/types/container"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// The command is nbsandboxd's whatever the image's ENTRYPOINT: a catalog
// image built FROM the runner image may set its own.
func TestRunSetsTheEntrypoint(t *testing.T) {
	cfg, _ := buildContainerConfig(isolation.RunSpec{Image: "x@sha256:1", Notebook: "nb.ipynb"})
	if !slices.Equal(cfg.Entrypoint, []string{"python", isolation.RunnerScript}) || !slices.Equal(cfg.Cmd, []string{"nb.ipynb"}) ||
		cfg.User != "1000:1000" || cfg.WorkingDir != "/space" {
		t.Fatalf("entrypoint %v cmd %v user %s dir %s", cfg.Entrypoint, cfg.Cmd, cfg.User, cfg.WorkingDir)
	}
}

// imageClient is Docker with one runner image and catalog images that are
// pulled on demand; running an image prints its manifest (or its completion
// index).
type imageClient struct {
	noContainers
	mu       sync.Mutex
	present  map[string]string // ref -> image ID
	manifest map[string]string // image ID -> what export_manifest.py prints
	pullErr  error
	pulls    []string
	runs     []string // images run (one-off containers)
	cmd      []string // the last container's command
	runtime  string
}

func (c *imageClient) Ping(context.Context) error { return nil }
func (c *imageClient) Info(context.Context) (Info, error) {
	return Info{ServerVersion: "29", Runtimes: []string{"runc", "runsc"}}, nil
}
func (c *imageClient) Close() error { return nil }

func (c *imageClient) ImageInspect(_ context.Context, ref string) (Image, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if ref == "nbsandbox-runner:dev" {
		return Image{ID: "sha256:runner", Labels: map[string]string{"io.nbsandbox.manifest": `{"status_schema_version":2}`}}, nil
	}
	id, ok := c.present[ref]
	if !ok {
		return Image{}, cerrdefs.ErrNotFound.WithMessage("No such image: " + ref)
	}
	return Image{ID: id, RepoDigests: []string{ref}}, nil
}

func (c *imageClient) ImagePull(_ context.Context, ref string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pulls = append(c.pulls, ref)
	if c.pullErr != nil {
		return c.pullErr
	}
	c.present[ref] = "sha256:" + ref[strings.LastIndex(ref, ":")+1:]
	return nil
}

func (c *imageClient) ContainerCreate(_ context.Context, _ string, cfg *container.Config, host *container.HostConfig) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.runs = append(c.runs, cfg.Image)
	c.cmd, c.runtime = cfg.Entrypoint, host.Runtime
	if host.NetworkMode != "none" || !host.ReadonlyRootfs || cfg.User != "1000:1000" {
		return "", errors.New("one-off container without a run's restrictions")
	}
	return "c1", nil
}
func (c *imageClient) ContainerStart(context.Context, string) error { return nil }
func (c *imageClient) ContainerWait(context.Context, string) (<-chan container.WaitResponse, <-chan error) {
	ch := make(chan container.WaitResponse, 1)
	ch <- container.WaitResponse{}
	return ch, make(chan error)
}
func (c *imageClient) ContainerInspect(context.Context, string) (ContainerState, error) {
	return ContainerState{}, nil
}
func (c *imageClient) ContainerLogs(context.Context, string) (io.ReadCloser, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	img := c.runs[len(c.runs)-1]
	out := c.manifest[c.present[img]]
	if c.cmd[len(c.cmd)-1] == isolation.CompletionsPath {
		out = base64.StdEncoding.EncodeToString([]byte("index of " + img))
	}
	return io.NopCloser(bytes.NewReader(multiplex(out, ""))), nil
}

const (
	docsRef = "ghcr.io/acme/docs@sha256:d0c5"
	oldRef  = "ghcr.io/acme/old@sha256:01d0"
)

// A missing catalog image is pulled, its manifest read by running it
// (under the configured runtime), its contract checked, its completion
// index read; until then it isn't ready, and the runner image is.
func TestSupervisorPullsAndReadsCatalogImages(t *testing.T) {
	c := &imageClient{present: map[string]string{oldRef: "sha256:01d0"}, manifest: map[string]string{
		"sha256:d0c5": `{"status_schema_version":2,"contract":1,"runner_version":"0.8.0","python_version":"3.13.1","distributions":{"weasyprint":"66"}}`,
		"sha256:01d0": `{"status_schema_version":2,"python_version":"3.13.1"}`, // built before contracts
	}}
	s := NewSupervisor(c, SupervisorConfig{Image: "nbsandbox-runner:dev", Runtime: "runsc", Images: []string{docsRef},
		Logger: quietLogger()})
	ctx := context.Background()
	if err := s.CheckStartup(ctx); err != nil {
		t.Fatal(err)
	}
	if st := s.Status(); st.ImageErr != nil || st.StateOf("").Err != nil || st.StateOf(docsRef).Err == nil {
		t.Fatalf("at start: %+v %v", st, st.StateOf(docsRef).Err)
	}
	if err := isolation.ImagesCheck(s.Status().Images); err == nil || !strings.Contains(err.Error(), "pulled") {
		t.Fatalf("images check: %v", err)
	}
	waitFor(t, "docs ready", func() bool { s.check(ctx); return s.Status().StateOf(docsRef).Err == nil })
	st := s.Status().StateOf(docsRef)
	if st.Manifest == nil || !st.Manifest.Installed("weasyprint") || st.Image.ID != "sha256:d0c5" || string(st.Completions) != "index of "+docsRef {
		t.Fatalf("docs: %+v", st)
	}
	c.mu.Lock()
	if !slices.Equal(c.pulls, []string{docsRef}) || c.runtime != "runsc" {
		t.Errorf("pulls %v runtime %q", c.pulls, c.runtime)
	}
	c.mu.Unlock()
	if err := isolation.ImagesCheck(s.Status().Images); err != nil {
		t.Fatal(err)
	}

	// A published version's older digest, asked for on first use: present,
	// but built before contracts, so refused with the reason.
	s.Want(oldRef)
	waitFor(t, "old read", func() bool {
		s.check(ctx)
		err := s.Status().StateOf(oldRef).Err
		return err != nil && strings.Contains(err.Error(), "contract")
	})
	if st := s.Status().StateOf("ghcr.io/acme/never@sha256:00"); !errors.Is(st.Err, isolation.ErrImageUnknown) {
		t.Fatalf("unknown: %v", st.Err)
	}
}

// A pull that fails is reported and retried later, not in a loop.
func TestSupervisorReportsAFailedPull(t *testing.T) {
	c := &imageClient{present: map[string]string{}, pullErr: errors.New("unauthorized"), manifest: map[string]string{}}
	s := NewSupervisor(c, SupervisorConfig{Image: "nbsandbox-runner:dev", Images: []string{docsRef}, Logger: quietLogger()})
	ctx := context.Background()
	waitFor(t, "pull failed", func() bool {
		s.check(ctx)
		err := s.Status().StateOf(docsRef).Err
		return err != nil && strings.Contains(err.Error(), "unauthorized")
	})
	for range 5 {
		s.check(ctx)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.pulls) != 1 {
		t.Fatalf("pulls %v", c.pulls)
	}
}
