// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
)

// Limits are the runner's limits (GET /v1/runtime's limits: the default
// size's), stated in the run tools' own descriptions so an agent knows
// them before it writes code.
type Limits struct {
	MemoryBytes    int64   `json:"memory_bytes"`
	CPUs           float64 `json:"cpus"`
	TmpBytes       int64   `json:"tmp_bytes"`
	TimeoutSeconds float64 `json:"timeout_seconds"`
}

// FetchLimits reads the limits from GET /v1/runtime as who.
func FetchLimits(ctx context.Context, c *apiclient.Client, who *apiclient.Identity) (*Limits, error) {
	r, err := c.Do(ctx, who, "GET", "/v1/runtime", nil, nil)
	if err != nil {
		return nil, err
	}
	if r.Code != http.StatusOK {
		return nil, apiError(r)
	}
	var v struct {
		Limits Limits `json:"limits"`
	}
	if err := r.JSON(&v); err != nil {
		return nil, err
	}
	if v.Limits.MemoryBytes <= 0 && v.Limits.TimeoutSeconds <= 0 {
		return nil, fmt.Errorf("GET /v1/runtime: no limits")
	}
	return &v.Limits, nil
}

// learnLimits fetches the limits once, as the first caller with
// credentials (over HTTP the server has none of its own), and describes
// the run tools again with them. A failure is retried a minute later.
func (t *tools) learnLimits(ctx context.Context, who *apiclient.Identity) {
	t.mu.Lock()
	if t.limits != nil || t.server == nil || time.Since(t.triedLimits) < time.Minute {
		t.mu.Unlock()
		return
	}
	t.triedLimits = time.Now()
	t.mu.Unlock()
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	l, err := FetchLimits(ctx, t.o.Client, who)
	if err != nil {
		return
	}
	t.mu.Lock()
	t.limits = l
	t.mu.Unlock()
	t.registerLimited(t.server)
}

func (t *tools) currentLimits() *Limits {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.limits
}

// limitsText says a run's or a session's limits, for a tool's description.
func (t *tools) limitsText(session bool) string {
	l := t.currentLimits()
	if l == nil {
		return "Limits: the memory, CPUs, /tmp space and time nbsandbox_runtime reports; no network (nothing can be downloaded or installed)."
	}
	var parts []string
	if l.MemoryBytes > 0 {
		parts = append(parts, bytesText(l.MemoryBytes)+" memory")
	}
	if l.CPUs > 0 {
		parts = append(parts, fmt.Sprintf("%g CPU", l.CPUs))
	}
	if l.TmpBytes > 0 {
		parts = append(parts, bytesText(l.TmpBytes)+" in /tmp")
	}
	if session {
		return "Limits of a session (a run's): " + strings.Join(parts, ", ") +
			"; no network (nothing can be downloaded or installed). A cell has no time limit of its own; the session ends when left idle (30 minutes by default) or at its maximum length."
	}
	if l.TimeoutSeconds > 0 {
		parts = append(parts, "stopped after "+durationText(time.Duration(l.TimeoutSeconds*float64(time.Second))))
	}
	return "Limits of a run: " + strings.Join(parts, ", ") + "; no network (nothing can be downloaded or installed)."
}

// durationText is a time limit for people: 10 minutes, 1 hour, 90 seconds.
func durationText(d time.Duration) string {
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute")
	}
	return plural(int(d.Round(time.Second)/time.Second), "second")
}

func plural(n int, unit string) string {
	if n == 1 {
		return "1 " + unit
	}
	return fmt.Sprintf("%d %ss", n, unit)
}
