// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestSpaceImage(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	if im, err := db.SpaceImage(ctx, "s1"); err != nil || im != "" {
		t.Fatalf("a new space's image = %q, %v; want the default (\"\")", im, err)
	}
	if err := db.SetSpaceImage(ctx, "s1", "reports", time.Now()); err != nil {
		t.Fatal(err)
	}
	if im, err := db.SpaceImage(ctx, "s1"); err != nil || im != "reports" {
		t.Fatalf("image = %q, %v; want reports", im, err)
	}
	if err := db.SetSpaceImage(ctx, "s1", "", time.Now()); err != nil {
		t.Fatal(err)
	}
	if im, _ := db.SpaceImage(ctx, "s1"); im != "" {
		t.Fatalf("image back to the default = %q", im)
	}
	if err := db.SetSpaceImage(ctx, "nope", "reports", time.Now()); !errors.Is(err, ErrNotFound) {
		t.Fatalf("setting a missing space's image: %v", err)
	}
	if _, err := db.SpaceImage(ctx, "nope"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a missing space's image: %v", err)
	}
}

func TestFunctionImageRefs(t *testing.T) {
	ctx := context.Background()
	db := openTest(t)
	seedSpace(t, db, "s1")
	now := time.Now()
	add := func(fn string, v int, image, ref string) {
		t.Helper()
		fv := FunctionVersion{SpaceID: "s1", Function: fn, Version: v, Notebook: "nb.ipynb", FilesJSON: `[]`,
			NotebookSHA256: "abc", CreatedBy: "alice", CreatedAt: now, Image: image, ImageRef: ref}
		if err := db.AddFunctionVersion(ctx, fv); err != nil {
			t.Fatal(err)
		}
	}
	if refs, err := db.FunctionImageRefs(ctx); err != nil || len(refs) != 0 {
		t.Fatalf("no versions: %v %v", refs, err)
	}
	const r1, r2 = "ghcr.io/acme/reports@sha256:aaa", "ghcr.io/acme/reports@sha256:bbb"
	add("f", 1, "", "")        // the default image: no reference kept
	add("f", 2, "reports", r1) // pinned
	add("g", 1, "reports", r1) // the same digest: listed once
	add("g", 2, "reports", r2) // a rebuild, published again
	refs, err := db.FunctionImageRefs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(refs) != 2 || refs[r1] != "reports" || refs[r2] != "reports" {
		t.Fatalf("refs = %v; want %s and %s, each named reports", refs, r1, r2)
	}
	if v, _ := db.GetFunctionVersion(ctx, "s1", "g", 2); v.Image != "reports" || v.ImageRef != r2 {
		t.Fatalf("a version keeps its image: %+v", v)
	}
}
