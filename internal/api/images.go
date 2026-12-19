// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"context"
	"net/http"

	"github.com/azbyluthfan/nbsandbox/internal/images"
)

// ImageInfo is one image of the catalog as GET /v1/images lists it
// (docs/use/images.md).
type ImageInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Default     bool   `json:"default"`
	Ref         string `json:"ref"`
	// Scope is the scope a caller needs to use it ("" none); Usable says
	// whether this caller has it.
	Scope  string `json:"scope,omitempty"`
	Usable bool   `json:"usable"`
	// Status is ready, or unavailable with the reason in Message: not on
	// the workers yet, or its manifest refused.
	Status        string `json:"status"`
	Message       string `json:"message,omitempty"`
	PythonVersion string `json:"python_version,omitempty"`
	Packages      int    `json:"packages"`
}

// ListImages is the catalog as the caller may use it, each image with its
// state on the workers (runtime: GET /v1/runtime for an image).
func ListImages(ctx context.Context, catalog *images.Catalog, runtime func(string) (RuntimeInfo, error)) []ImageInfo {
	out := []ImageInfo{}
	if catalog == nil {
		return out
	}
	for _, e := range catalog.List() {
		info := ImageInfo{Name: e.Name, Description: e.Description, Default: e.Name == images.Default, Ref: e.Ref, Scope: e.Scope,
			Usable: images.Usable(ctx, e) == nil, Status: "ready"}
		rt, err := runtime(e.Name)
		if err != nil {
			info.Status, info.Message = "unavailable", err.Error()
		} else {
			info.PythonVersion, info.Packages = rt.PythonVersion, len(rt.Packages)
		}
		out = append(out, info)
	}
	return out
}

// listImages is GET /v1/images.
func (a *API) listImages(w http.ResponseWriter, r *http.Request) {
	WriteJSON(w, http.StatusOK, map[string]any{"items": ListImages(r.Context(), a.d.Images, a.d.Runtime)})
}
