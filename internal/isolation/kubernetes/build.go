// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package kubernetes

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// Package set builds on Kubernetes (docs/project/plan-v0.6.md, V10): a Pod in the
// runs namespace with the builder image and a run's restrictions. Its only
// way out is the egress gateway, with a token for the package index's hosts
// alone (no DNS: the gateway resolves them). The request goes in and the
// set comes out through its files container, as a run's files do.
const (
	LabelBuild       = "nbsandbox.build"
	LabelBuildWorker = "nbsandbox.build-worker"
	buildContainer   = "build"
	buildStaged      = "/in/.nbsandbox-staged"
	builderEntry     = "/opt/nbsandbox/build_packages.py"
)

// BuildPodName names a build's Pod.
func BuildPodName(id string) string { return "nbsandbox-build-" + id }

// buildPackagesPod is a build's Pod: proxy settings that reach the index only
// through the gateway (address resolved, token as the proxy password).
func buildPackagesPod(cfg Config, spec isolation.BuildSpec, gateway string) *corev1.Pod {
	no, yes, uid := false, true, int64(1000)
	proxy := (&url.URL{Scheme: "http", User: url.UserPassword("build", spec.GatewayToken), Host: gateway}).String()
	mem := resource.NewQuantity(spec.Limits.MemoryBytes, resource.BinarySI)
	cpu := resource.NewMilliQuantity(spec.Limits.NanoCPUs/1e6, resource.DecimalSI)
	limits := corev1.ResourceList{corev1.ResourceMemory: *mem, corev1.ResourceCPU: *cpu}
	small := corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi"), corev1.ResourceCPU: resource.MustParse("100m")}
	sec := &corev1.SecurityContext{
		AllowPrivilegeEscalation: &no, ReadOnlyRootFilesystem: &yes, RunAsNonRoot: &yes,
		Capabilities: &corev1.Capabilities{Drop: []corev1.Capability{"ALL"}},
	}
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: BuildPodName(spec.ID), Namespace: cfg.Namespace,
			Labels: map[string]string{LabelBuild: spec.ID, LabelBuildWorker: labelValue(spec.Worker), LabelRole: "build", LabelManaged: "nbsandbox"}},
		Spec: corev1.PodSpec{
			RestartPolicy:                corev1.RestartPolicyNever,
			AutomountServiceAccountToken: &no,
			EnableServiceLinks:           &no,
			ShareProcessNamespace:        &no,
			DNSPolicy:                    corev1.DNSNone,
			DNSConfig:                    &corev1.PodDNSConfig{Nameservers: []string{"127.0.0.1"}},
			SecurityContext: &corev1.PodSecurityContext{
				RunAsNonRoot: &yes, RunAsUser: &uid, RunAsGroup: &uid, FSGroup: &uid,
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeRuntimeDefault},
			},
			NodeSelector: cfg.NodeSelector,
			Tolerations:  cfg.Tolerations,
			Volumes: []corev1.Volume{
				{Name: "in", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				{Name: "out", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}}},
				// pip unpacks into /tmp: in memory, counted toward the build's limit.
				{Name: "tmp", VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium: corev1.StorageMediumMemory, SizeLimit: resource.NewQuantity(spec.Limits.TmpfsBytes, resource.BinarySI)}}},
			},
			Containers: []corev1.Container{
				{
					Name:  buildContainer,
					Image: spec.Image,
					// Wait for the request, then build.
					Command: []string{"sh", "-c", "while [ ! -e " + buildStaged + " ]; do sleep 0.1; done; exec python " + builderEntry},
					Env: []corev1.EnvVar{
						{Name: "HOME", Value: "/tmp"}, {Name: "PYTHONUNBUFFERED", Value: "1"}, {Name: "PIP_NO_CACHE_DIR", Value: "1"},
						{Name: "HTTPS_PROXY", Value: proxy}, {Name: "HTTP_PROXY", Value: proxy},
					},
					SecurityContext: sec,
					Resources:       corev1.ResourceRequirements{Limits: limits, Requests: limits},
					VolumeMounts: []corev1.VolumeMount{{Name: "in", MountPath: "/in", ReadOnly: true},
						{Name: "out", MountPath: "/out"}, {Name: "tmp", MountPath: "/tmp"}},
				},
				{
					Name:            filesContainer,
					Image:           spec.Image,
					Command:         []string{"sleep", "infinity"},
					SecurityContext: sec,
					Resources:       corev1.ResourceRequirements{Limits: small, Requests: small},
					VolumeMounts:    []corev1.VolumeMount{{Name: "in", MountPath: "/in"}, {Name: "out", MountPath: "/out"}},
				},
			},
		},
	}
	if cfg.RuntimeClass != "" {
		pod.Spec.RuntimeClassName = &cfg.RuntimeClass
	}
	return pod
}

// BuildPackages implements isolation.PackageBuilder.
func (b *Backend) BuildPackages(ctx context.Context, spec isolation.BuildSpec, out isolation.LineSink) (isolation.RunResult, error) {
	var res isolation.RunResult
	if spec.Gateway == "" || spec.GatewayToken == "" {
		return res, fmt.Errorf("%w: builds on Kubernetes reach the package index through the egress gateway: turn connections on", isolation.ErrStart)
	}
	gw, err := b.resolveGateway(ctx, spec.Gateway)
	if err != nil {
		return res, fmt.Errorf("%w: %w", isolation.ErrStart, err)
	}
	pods := b.client.CoreV1().Pods(b.cfg.Namespace)
	name := BuildPodName(spec.ID)
	cctx, cancel := freshContext(ctx)
	_, err = pods.Create(cctx, buildPackagesPod(b.cfg, spec, gw), metav1.CreateOptions{})
	cancel()
	if err != nil {
		return res, fmt.Errorf("%w: create the build pod: %w", isolation.ErrStart, err)
	}
	defer func() {
		cctx, cancel := freshContext(ctx)
		defer cancel()
		zero := int64(0)
		if err := pods.Delete(cctx, name, metav1.DeleteOptions{GracePeriodSeconds: &zero}); err != nil && !apierrors.IsNotFound(err) {
			b.log.Warn("delete build pod", "build", spec.ID, "error", err)
		}
	}()
	stopped := func() (isolation.RunResult, error) { res.Stopped = true; return res, nil }

	// The request in, once the files container runs (the build waits).
	if err := b.waitFor(ctx, name, func(p *corev1.Pod) (bool, error) { return running(p, filesContainer, false), podFailed(p) }); err != nil {
		if ctx.Err() != nil {
			return stopped()
		}
		return res, fmt.Errorf("%w: the build pod didn't start: %w", isolation.ErrStart, err)
	}
	pr, pw := io.Pipe()
	go func() { pw.CloseWithError(writeTar(pw, spec.InDir, "")) }()
	err = b.exec(ctx, name, filesContainer, []string{"tar", "-x", "-m", "--no-same-owner", "-C", "/in", "-f", "-"}, pr, nil)
	_ = pr.Close()
	if err == nil {
		err = b.exec(ctx, name, filesContainer, []string{"touch", buildStaged}, nil, nil)
	}
	if err != nil {
		if ctx.Err() != nil {
			return stopped()
		}
		return res, fmt.Errorf("%w: copy the request in: %w", isolation.ErrStart, err)
	}

	// Its output, until it ends.
	logsCtx, stopLogs := context.WithCancel(context.WithoutCancel(ctx))
	followDone := make(chan struct{})
	go func() {
		defer close(followDone)
		if b.waitFor(logsCtx, name, func(p *corev1.Pod) (bool, error) { return started(p, buildContainer), podFailed(p) }) == nil {
			b.followContainer(logsCtx, name, buildContainer, out)
		}
	}()
	defer func() { stopLogs(); <-followDone }()
	if err := b.waitFor(ctx, name, func(p *corev1.Pod) (bool, error) { return terminated(p, buildContainer) != nil, podFailed(p) }); err != nil {
		if ctx.Err() != nil {
			return stopped()
		}
		return res, fmt.Errorf("%w: %w", isolation.ErrDockerLost, err)
	}
	select {
	case <-followDone:
	case <-time.After(10 * time.Second):
	}
	cctx, cancel = freshContext(ctx)
	p, err := pods.Get(cctx, name, metav1.GetOptions{})
	cancel()
	if err != nil {
		return res, fmt.Errorf("%w: %w", isolation.ErrDockerLost, err)
	}
	st := terminated(p, buildContainer)
	if st == nil {
		return res, fmt.Errorf("%w: the build's state is unknown", isolation.ErrDockerLost)
	}
	res.ExitCode, res.OOMKilled = int(st.ExitCode), oomKilled(st, false)
	res.Started, res.Finished = st.StartedAt.Time, st.FinishedAt.Time

	// The set out (bounded by what a set may take, and a little more).
	pr, pw = io.Pipe()
	errc := make(chan error, 1)
	go func() {
		_, err := readTar(pr, spec.OutDir, b.MaxCopyOut)
		if err != nil {
			_ = pr.CloseWithError(err)
		} else {
			_, _ = io.Copy(io.Discard, pr)
		}
		errc <- err
	}()
	cctx, cancel = context.WithTimeout(context.WithoutCancel(ctx), 10*time.Minute)
	err = b.exec(cctx, name, filesContainer, []string{"tar", "-c", "-C", "/out", "."}, nil, pw)
	cancel()
	_ = pw.CloseWithError(err)
	if rerr := <-errc; rerr != nil && !errors.Is(rerr, io.ErrClosedPipe) {
		return res, fmt.Errorf("copy the build's output out: %w", rerr)
	}
	if err != nil {
		return res, fmt.Errorf("copy the build's output out: %w", err)
	}
	return res, nil
}

// RemoveBuildOrphans implements isolation.PackageBuilder: build Pods an
// earlier life of worker left are deleted (their builds' leases run out,
// and another build takes over).
func (b *Backend) RemoveBuildOrphans(ctx context.Context, worker string) error {
	pods := b.client.CoreV1().Pods(b.cfg.Namespace)
	list, err := pods.List(ctx, metav1.ListOptions{LabelSelector: LabelBuildWorker + "=" + labelValue(worker)})
	if err != nil {
		return err
	}
	zero := int64(0)
	for _, p := range list.Items {
		if err := pods.Delete(ctx, p.Name, metav1.DeleteOptions{GracePeriodSeconds: &zero}); err != nil && !apierrors.IsNotFound(err) {
			b.log.Warn("delete leftover build pod", "pod", p.Name, "error", err)
		}
	}
	return nil
}

var _ isolation.PackageBuilder = (*Backend)(nil)
