// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package docker

import (
	"bufio"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/moby/moby/api/pkg/stdcopy"
	"github.com/moby/moby/api/types/container"
	"github.com/moby/moby/api/types/mount"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// Labels on a run's fetcher and its network. Neither carries LabelRun: the
// run container alone is the run.
const (
	LabelFetcher = "nbsandbox.fetcher"
	LabelNetwork = "nbsandbox.network"
	LabelGateway = "nbsandbox.gateway" // on a run network: the gateway container joined to it
)

// Labels on an interactive session's fetcher and network: apart from runs',
// so the run reconciler never takes a live session's fetcher for an orphan.
const (
	LabelSessionFetcher = "nbsandbox.session.fetcher"
	LabelSessionNetwork = "nbsandbox.session.network"
)

// fetcherKind says whose fetcher it is: a run's or a session's labels.
type fetcherKind struct{ fetcher, network string }

var (
	runFetcher     = fetcherKind{LabelFetcher, LabelNetwork}
	sessionFetcher = fetcherKind{LabelSessionFetcher, LabelSessionNetwork}
)

// FetcherName is a run's fetcher container; NetworkName its network.
func FetcherName(runID string) string { return "nbsandbox-fetch-" + runID }

// NetworkName is a run's private network.
func NetworkName(runID string) string { return "nbsandbox-run-" + runID }

// fetcherReady is the line the fetcher prints once it serves.
const fetcherReady = "fetcher: serving"

// fetcherStartFailed starts the one line the fetcher prints when it can't
// start: which source, where, and why (fetcher.py's START_FAILED).
const fetcherStartFailed = "fetcher: can't start: "

// fetcherStartTimeout bounds the fetcher's start: attaching every source.
const fetcherStartTimeout = 90 * time.Second

// buildFetcherConfig is the fetcher's container: a run's hardening, on the
// run's network only, with its configuration (credentials included) in
// its environment.
func buildFetcherConfig(spec isolation.RunSpec, kind fetcherKind) (*container.Config, *container.HostConfig) {
	init := true
	pids := spec.Limits.PIDs
	cfg := &container.Config{
		Image: spec.Fetcher.Image,
		User:  "1000:1000",
		Env: []string{
			"HOME=/tmp",
			"PYTHONUNBUFFERED=1",
			"NBSANDBOX_FETCHER_LISTEN=grpc://0.0.0.0:" + strconv.Itoa(isolation.FetcherPort),
			"NBSANDBOX_FETCHER_HTTP_LISTEN=0.0.0.0:" + strconv.Itoa(isolation.FetcherHTTPPort),
			"NBSANDBOX_FETCHER_CONFIG_JSON=" + string(spec.Fetcher.Config),
			"NBSANDBOX_FETCHER_MEMORY=" + strconv.FormatInt(fetcherMemory(spec), 10),
		},
		Labels: map[string]string{kind.fetcher: spec.RunID, LabelSpace: spec.SpaceID},
	}
	if len(spec.Fetcher.Credentials) > 0 {
		b, _ := json.Marshal(spec.Fetcher.Credentials)
		cfg.Env = append(cfg.Env, "NBSANDBOX_FETCHER_CREDENTIALS_JSON="+string(b))
	}
	host := &container.HostConfig{
		NetworkMode:    container.NetworkMode(NetworkName(spec.RunID)),
		IpcMode:        "private",
		Init:           &init,
		Privileged:     false,
		CapDrop:        []string{"ALL"},
		SecurityOpt:    []string{"no-new-privileges"},
		ReadonlyRootfs: true,
		Tmpfs:          map[string]string{"/tmp": "rw,nosuid,nodev,size=" + strconv.FormatInt(spec.Limits.TmpfsBytes, 10)},
		LogConfig: container.LogConfig{Type: "local", Config: map[string]string{
			"max-size": "1048576", "max-file": "1", "compress": "false",
		}},
		Runtime:    spec.Runtime,
		AutoRemove: false,
		Resources: container.Resources{
			Memory:     fetcherMemory(spec),
			MemorySwap: fetcherMemory(spec),
			NanoCPUs:   fetcherCPUs(spec),
			PidsLimit:  &pids,
		},
	}
	if spec.Fetcher.SpillBytes > 0 {
		// DuckDB's spill, on disk rather than in the container's memory:
		// an anonymous volume of this fetcher's alone, removed with it
		// (ContainerRemove removes its volumes), never mounted into the
		// runner. Docker can't bound a volume's size portably (a storage
		// quota needs overlay2 on xfs with pquota), so the bound is
		// DuckDB's own max_temp_directory_size (NBSANDBOX_FETCHER_SPILL).
		// Docker copies the image's empty folder in, owned by the
		// fetcher's user.
		host.Mounts = append(host.Mounts, mount.Mount{Type: mount.TypeVolume, Target: isolation.FetcherSpillDir,
			VolumeOptions: &mount.VolumeOptions{Labels: map[string]string{kind.fetcher: spec.RunID}}})
		cfg.Env = append(cfg.Env,
			"NBSANDBOX_FETCHER_SPILL_DIR="+isolation.FetcherSpillDir,
			"NBSANDBOX_FETCHER_SPILL="+strconv.FormatInt(spec.Fetcher.SpillBytes, 10))
	}
	for _, name := range slices.Sorted(maps.Keys(spec.Fetcher.Hosts)) {
		host.ExtraHosts = append(host.ExtraHosts, name+":"+spec.Fetcher.Hosts[name])
	}
	if spec.Runtime == "runsc" {
		gvisorPIDs(host, spec.Limits.PIDs)
	}
	return cfg, host
}

// startFetcher gives a run its network, joins the gateway to it, and
// starts the fetcher, returning once it serves, with the fetcher's address
// on that network. The cleanup it returns removes all of it; call it
// whatever the error.
//
// Names are written into /etc/hosts (the gateway's in the fetcher's, the
// fetcher's in the runner's: hostsEntry) rather than left to Docker's DNS:
// under gVisor a container can't reach Docker's embedded resolver on a
// user-defined network.
func (b *Backend) startFetcher(ctx context.Context, spec isolation.RunSpec, kind fetcherKind, out isolation.LineSink) (func(), string, error) {
	f := spec.Fetcher
	netName := NetworkName(spec.RunID)
	var fetcherID string
	joined := false
	stopFollowing := func() {}
	cleanup := func() {
		cctx, cancel := freshContext(ctx)
		defer cancel()
		if fetcherID != "" {
			if err := b.client.ContainerRemove(cctx, fetcherID); err != nil && !IsNotFound(err) {
				b.log.Warn("remove fetcher", "run_id", spec.RunID, "error", err)
			}
		}
		stopFollowing() // its output ends with it: the last records are read first
		if joined {
			if err := b.client.NetworkDisconnect(cctx, netName, f.Gateway); err != nil && !IsNotFound(err) {
				b.log.Warn("disconnect the gateway from a run network", "run_id", spec.RunID, "error", err)
			}
		}
		if err := b.client.NetworkRemove(cctx, netName); err != nil && !IsNotFound(err) {
			b.log.Warn("remove run network", "run_id", spec.RunID, "error", err)
		}
	}
	cctx, cancel := freshContext(ctx)
	defer cancel()
	labels := map[string]string{kind.network: spec.RunID, LabelSpace: spec.SpaceID, LabelGateway: f.Gateway}
	if _, err := b.client.NetworkCreate(cctx, netName, labels); err != nil {
		return cleanup, "", fmt.Errorf("%w: create the run's network: %w", isolation.ErrStart, err)
	}
	cfg, host := buildFetcherConfig(spec, kind)
	if f.Gateway != "" {
		if err := b.client.NetworkConnect(cctx, netName, f.Gateway); err != nil {
			return cleanup, "", fmt.Errorf("%w: join the gateway (container %q) to the run's network: %w", isolation.ErrStart, f.Gateway, err)
		}
		joined = true
		ip, err := b.client.ContainerIP(cctx, f.Gateway, netName)
		if err != nil || ip == "" {
			return cleanup, "", fmt.Errorf("%w: the gateway's address on the run's network: %w", isolation.ErrStart, cmp.Or(err, errors.New("none")))
		}
		host.ExtraHosts = append(host.ExtraHosts, f.Gateway+":"+ip)
	}
	id, err := b.client.ContainerCreate(cctx, FetcherName(spec.RunID), cfg, host)
	if err != nil {
		return cleanup, "", fmt.Errorf("%w: create the fetcher: %w", isolation.ErrStart, err)
	}
	fetcherID = id
	if err := b.client.ContainerStart(cctx, id); err != nil {
		return cleanup, "", fmt.Errorf("%w: start the fetcher: %w", isolation.ErrStart, err)
	}
	stop, err := b.fetcherReady(ctx, id, out, f.Records)
	if err != nil {
		return cleanup, "", fmt.Errorf("%w: %w", isolation.ErrStart, err)
	}
	stopFollowing = stop
	ip, err := b.client.ContainerIP(cctx, id, netName)
	if err != nil || ip == "" {
		return cleanup, "", fmt.Errorf("%w: the fetcher's address on the run's network: %w", isolation.ErrStart, cmp.Or(err, errors.New("none")))
	}
	return cleanup, ip, nil
}

// hostsEntry is the /etc/hosts line that lets a runner find its fetcher.
func hostsEntry(id, ip string) string { return FetcherName(id) + ":" + ip }

// fetcherReady follows the fetcher's output into the run's log until it
// says it serves. If it ends first, its last lines say why (a source it
// couldn't attach, say). With records, it then keeps following the output
// for the fetcher's write records (isolation.Fetcher.Records) until the
// fetcher is gone: the stop it returns waits a little for that, then ends
// it.
func (b *Backend) fetcherReady(ctx context.Context, id string, out isolation.LineSink, records func(string)) (func(), error) {
	// The stream outlives a cancelled run (its last records), but not the
	// wait for the start: until then the run's ctx and the start timeout
	// end it.
	lctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	var timedOut atomic.Bool
	timer := time.AfterFunc(fetcherStartTimeout, func() { timedOut.Store(true); cancel() })
	unhook := context.AfterFunc(ctx, cancel)
	starting := func() { timer.Stop(); unhook() }
	rc, err := b.client.ContainerLogs(lctx, id)
	if err != nil {
		starting()
		cancel()
		return nil, fmt.Errorf("follow the fetcher: %w", err)
	}
	pr, pw := io.Pipe()
	go func() {
		_, err := stdcopy.StdCopy(pw, pw, rc)
		_ = pw.CloseWithError(err)
		_ = rc.Close()
	}()
	var last []string
	var failed string
	sc := bufio.NewScanner(pr)
	sc.Buffer(make([]byte, 0, 64<<10), MaxLineBytes)
	sc.Split(isolation.CappedLines(MaxLineBytes))
	for sc.Scan() {
		line := sc.Text()
		out.Line("[fetcher] " + line)
		if strings.HasPrefix(line, fetcherReady) {
			starting()
			if records == nil {
				_ = pr.Close()
				cancel()
				return func() {}, nil
			}
			return followRecords(sc, records, func() { _ = pr.Close(); cancel() }), nil
		}
		if r, ok := strings.CutPrefix(line, fetcherStartFailed); ok {
			failed = r
		}
		if last = append(last, line); len(last) > 3 {
			last = last[1:]
		}
	}
	starting()
	cancel()
	_ = pr.Close()
	if timedOut.Load() && ctx.Err() == nil {
		return nil, errors.New("the fetcher didn't start in time")
	}
	if failed != "" {
		return nil, fmt.Errorf("the fetcher couldn't start: %s", failed)
	}
	if len(last) == 0 {
		return nil, errors.New("the fetcher stopped before it served")
	}
	return nil, fmt.Errorf("the fetcher stopped before it served: %s", strings.Join(last, " | "))
}

// followRecords gives records each write record the rest of sc holds, in a
// goroutine. The stop it returns waits for the output's end (the fetcher
// removed) for up to recordsDrain, then ends it with end.
func followRecords(sc *bufio.Scanner, records func(string), end func()) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for sc.Scan() {
			if line := sc.Text(); strings.HasPrefix(line, isolation.FetcherRecordPrefix) {
				records(line)
			}
		}
	}()
	return func() {
		select {
		case <-done:
		case <-time.After(recordsDrain):
		}
		end()
		<-done
	}
}

// recordsDrain is how long a fetcher's removal waits for its last write
// records to be read.
const recordsDrain = 5 * time.Second

// killFetcher removes what a run left on the network side: its fetcher,
// and its network once the gateway has left it.
func (b *Backend) killFetcher(ctx context.Context, runID string, kind fetcherKind) error {
	var errs []error
	if err := b.client.ContainerRemove(ctx, FetcherName(runID)); err != nil && !IsNotFound(err) {
		errs = append(errs, err)
	}
	nets, err := b.client.NetworkList(ctx, kind.network+"="+runID)
	if err != nil {
		return errors.Join(append(errs, err)...)
	}
	for _, n := range nets {
		if g := n.Labels[LabelGateway]; g != "" {
			if err := b.client.NetworkDisconnect(ctx, n.ID, g); err != nil && !IsNotFound(err) {
				b.log.Debug("disconnect the gateway from a leftover run network", "run_id", runID, "error", err)
			}
		}
		if err := b.client.NetworkRemove(ctx, n.ID); err != nil && !IsNotFound(err) {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// fetcherMemory and fetcherCPUs are the fetcher's own limits (the run's
// when not set).
func fetcherMemory(spec isolation.RunSpec) int64 {
	if spec.Fetcher.MemoryBytes > 0 {
		return spec.Fetcher.MemoryBytes
	}
	return spec.Limits.MemoryBytes
}

func fetcherCPUs(spec isolation.RunSpec) int64 {
	if spec.Fetcher.NanoCPUs > 0 {
		return spec.Fetcher.NanoCPUs
	}
	return spec.Limits.NanoCPUs
}
