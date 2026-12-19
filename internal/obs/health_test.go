// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package obs

import (
	"context"
	"errors"
	"testing"
	"time"
)

// A degraded check is reported without making the process unready.
func TestDegradedCheckStaysReady(t *testing.T) {
	h := NewHealth(time.Second,
		CheckFunc{CheckName: "runner_image", Fn: func(context.Context) error { return Degraded(errors.New("image docs is being pulled")) }})
	rep := h.Ready(context.Background())
	if rep.Status != "ready" || rep.Checks["runner_image"] != "image docs is being pulled" {
		t.Fatalf("%+v", rep)
	}
	h = NewHealth(time.Second, CheckFunc{CheckName: "runner_image", Fn: func(context.Context) error { return errors.New("missing") }})
	if rep := h.Ready(context.Background()); rep.Status != "not_ready" {
		t.Fatalf("%+v", rep)
	}
}
