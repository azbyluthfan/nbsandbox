// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package docker

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// LabelExport marks the one-off containers that read a file out of the
// runner image.
const LabelExport = "io.nbsandbox.export"

// ReadImageFile returns a file of image, at most max bytes. A one-off
// container prints it as base64 (RunInImage). Only the calls the socket
// proxy already allows are used (no archive download).
func ReadImageFile(ctx context.Context, c Client, image, runtime, path string, max int64) ([]byte, error) {
	out, err := RunInImage(ctx, c, image, runtime, []string{"python", "-c",
		"import base64, sys; sys.stdout.write(base64.b64encode(open(sys.argv[1], 'rb').read()).decode())", path}, 4*max/3+4)
	if err != nil {
		return nil, err
	}
	b, err := base64.StdEncoding.DecodeString(string(bytes.TrimSpace(out)))
	if err != nil {
		return nil, fmt.Errorf("decode: %w", err)
	}
	if int64(len(b)) > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return b, nil
}

// RunInImage runs cmd in a one-off container of image and returns what it
// printed (at most max bytes): no network, no mounts, no capabilities, a
// read-only root and little memory, like a run but shorter. A catalog
// image's manifest is read this way (export_manifest.py).
func RunInImage(ctx context.Context, c Client, image, runtime string, cmd []string, max int64) ([]byte, error) {
	limits := isolation.Limits{MemoryBytes: 256 << 20, NanoCPUs: 1e9, PIDs: 64, TmpfsBytes: 16 << 20, ShmBytes: 1 << 20,
		LogBytes: max + 64<<10}
	cfg, host := buildContainerConfig(isolation.RunSpec{Image: image, Runtime: runtime, Limits: limits})
	cfg.Entrypoint = cmd
	cfg.Cmd = nil
	cfg.Labels = map[string]string{LabelExport: cmd[len(cmd)-1]}
	host.Binds = nil
	var id [6]byte
	_, _ = rand.Read(id[:])
	cid, err := c.ContainerCreate(ctx, "nbsandbox-export-"+hex.EncodeToString(id[:]), cfg, host)
	if err != nil {
		return nil, fmt.Errorf("create: %w", err)
	}
	defer func() {
		rctx, cancel := freshContext(ctx)
		defer cancel()
		_ = c.ContainerRemove(rctx, cid)
	}()
	if err := c.ContainerStart(ctx, cid); err != nil {
		return nil, fmt.Errorf("start: %w", err)
	}
	waitRes, waitErr := c.ContainerWait(ctx, cid)
	select {
	case <-waitRes:
	case err := <-waitErr:
		return nil, fmt.Errorf("wait: %w", err)
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	st, err := c.ContainerInspect(ctx, cid)
	if err != nil {
		return nil, fmt.Errorf("inspect: %w", err)
	}
	rc, err := c.ContainerLogs(ctx, cid)
	if err != nil {
		return nil, fmt.Errorf("logs: %w", err)
	}
	defer func() { _ = rc.Close() }()
	var out, errOut bytes.Buffer
	if _, err := stdcopy.StdCopy(&limitedWriter{w: &out, n: max}, &limitedWriter{w: &errOut, n: 4 << 10}, rc); err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("read: %w", err)
	}
	if st.ExitCode != 0 {
		return nil, fmt.Errorf("exit %d: %s", st.ExitCode, bytes.TrimSpace(errOut.Bytes()))
	}
	return out.Bytes(), nil
}

// exportLeftoverAge is how old a stopped export container must be before
// it counts as left behind: a read takes seconds, and another nbsandboxd on
// the same Docker host may be between creating and starting one.
const exportLeftoverAge = 10 * time.Minute

// removeExportLeftovers removes the export containers (RunInImage,
// ReadImageFile) that an nbsandboxd stopped mid-read left behind: stopped
// and older than exportLeftoverAge. Their images can't be removed while
// they exist.
func (s *Supervisor) removeExportLeftovers(ctx context.Context) {
	cctx, cancel := context.WithTimeout(ctx, s.cfg.CallTimeout)
	defer cancel()
	list, err := s.client.ContainerList(cctx, LabelExport)
	if err != nil {
		s.cfg.Logger.Warn("list leftover export containers", "error", err)
		return
	}
	for _, c := range list {
		if c.Running || time.Since(c.Created) < exportLeftoverAge {
			continue
		}
		if err := s.client.ContainerRemove(cctx, c.ID); err != nil && !IsNotFound(err) {
			s.cfg.Logger.Warn("remove leftover export container", "container", c.ID, "error", err)
		}
	}
}

// limitedWriter keeps at most n bytes and reports an error past them.
type limitedWriter struct {
	w io.Writer
	n int64
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.n {
		return 0, errors.New("output too large")
	}
	l.n -= int64(len(p))
	return l.w.Write(p)
}
