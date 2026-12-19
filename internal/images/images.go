// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

// Package images is the catalog of runner images a space may choose
// (docs/project/plan-images.md): the operator lists them by name in the
// settings, each pinned by digest; a space names one, and its runs and
// sessions run in it. The runner image itself is always there, as
// "default".
package images

import (
	"context"
	"fmt"
	"sort"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/deps"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
)

// Default is the runner image's name in the catalog.
const Default = "default"

// RequirementsFile is the file a space with another image may not have at
// its top level (I5): its packages come from its image.
const RequirementsFile = "requirements.txt"

// Entry is one image of the catalog.
type Entry struct {
	Name        string
	Ref         string // the runner image's for default; repo@sha256:… for the others
	Description string
	Scope       string // a scope a caller needs to use it ("" none)
	Trusted     bool
}

// Catalog is the images by name, the default one included.
type Catalog struct {
	byName map[string]Entry
}

// NewCatalog makes the catalog: the runner image as default, and entries.
func NewCatalog(defaultRef string, entries ...Entry) *Catalog {
	c := &Catalog{byName: map[string]Entry{Default: {Name: Default, Ref: defaultRef,
		Description: "the runner image: Python and nbsandbox's packages"}}}
	for _, e := range entries {
		if e.Name != Default {
			c.byName[e.Name] = e
		}
	}
	return c
}

// Name is a space's image as the catalog names it: "" is default.
func Name(n string) string {
	if n == "" {
		return Default
	}
	return n
}

// Get returns the named image ("" is default).
func (c *Catalog) Get(name string) (Entry, bool) {
	e, ok := c.byName[Name(name)]
	return e, ok
}

// Default is the runner image's entry.
func (c *Catalog) Default() Entry { return c.byName[Default] }

// List returns every image, default first, then by name.
func (c *Catalog) List() []Entry {
	out := make([]Entry, 0, len(c.byName))
	for _, e := range c.byName {
		if e.Name != Default {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return append([]Entry{c.Default()}, out...)
}

// Refs are the references of the images other than default.
func (c *Catalog) Refs() []string {
	var out []string
	for _, e := range c.List()[1:] {
		out = append(out, e.Ref)
	}
	return out
}

// Usable reports whether the caller in ctx may use the image: it has the
// image's scope, if the image has one. Without a caller (a worker starting
// a queued run) it may.
func Usable(ctx context.Context, e Entry) error {
	if e.Scope == "" {
		return nil
	}
	if p, ok := auth.From(ctx); ok && !p.Has(e.Scope) {
		return &ScopeError{Name: e.Name, Scope: e.Scope}
	}
	return nil
}

// CheckChoice checks name as a space's new image: in the catalog, and
// usable by the caller in ctx. It returns the name to store ("" for
// default).
func (c *Catalog) CheckChoice(ctx context.Context, name string) (string, error) {
	e, ok := c.Get(name)
	if !ok {
		return "", &UnknownError{Name: name, Known: c.names()}
	}
	if err := Usable(ctx, e); err != nil {
		return "", err
	}
	if e.Name == Default {
		return "", nil
	}
	return e.Name, nil
}

func (c *Catalog) names() []string {
	out := make([]string, 0, len(c.byName))
	for _, e := range c.List() {
		out = append(out, e.Name)
	}
	return out
}

// Chosen is the image a run or session gets.
type Chosen struct {
	Name     string
	Ref      string
	ID       string         // the image ID, as the backend reports it ("" unknown)
	Manifest *deps.Manifest // nil when unknown (the dependency check is skipped)
}

// Default reports whether it is the runner image.
func (c Chosen) Default() bool { return c.Name == Default }

// Chooser picks the image for a run, a session or a function call.
type Chooser struct {
	Catalog *Catalog
	// State is what the backend (or the workers, on an API node) knows
	// about an image; nil: nothing is known (every image counts as ready,
	// without a manifest).
	State func(ref string) isolation.ImageState
	// Want asks the backend to fetch an image it doesn't watch yet (a
	// published version's digest); nil: nothing to ask.
	Want func(refs ...string)
	// SpaceImage is a space's image name ("" default).
	SpaceImage func(ctx context.Context, spaceID string) (string, error)
	// HasRequirements reports whether a space has requirements.txt at its
	// top level.
	HasRequirements func(ctx context.Context, spaceID string) bool
}

// ForSpace is the image a run or session in the space gets now: the
// space's, if the catalog still has it (RetiredError), the caller may use
// it (ScopeError), the space has no requirements.txt unless it is default
// (RequirementsError), and the backend has it ready (UnavailableError; for
// default, availability is the run manager's own check).
func (c *Chooser) ForSpace(ctx context.Context, spaceID string) (Chosen, error) {
	ch, err := c.Pin(ctx, spaceID)
	if err != nil {
		return Chosen{}, err
	}
	return c.ready(ch.Name, ch.Ref)
}

// Pin is the space's image as a function version records it at publish:
// checked as ForSpace does, but not whether the workers have it ready. A
// version on default records no reference: its calls follow the runner
// image, which a release updates.
func (c *Chooser) Pin(ctx context.Context, spaceID string) (Chosen, error) {
	name := Default
	if c.SpaceImage != nil {
		n, err := c.SpaceImage(ctx, spaceID)
		if err != nil {
			return Chosen{}, err
		}
		name = Name(n)
	}
	e, ok := c.Catalog.Get(name)
	if !ok {
		return Chosen{}, &RetiredError{Name: name}
	}
	if err := Usable(ctx, e); err != nil {
		return Chosen{}, err
	}
	if name != Default && c.HasRequirements != nil && c.HasRequirements(ctx, spaceID) {
		return Chosen{}, &RequirementsError{Name: name}
	}
	return Chosen{Name: name, Ref: e.Ref}, nil
}

// ForVersion is the image a published function version's call gets: the
// digest it was published with, as long as the catalog still has its name.
func (c *Chooser) ForVersion(ctx context.Context, name, ref string) (Chosen, error) {
	name = Name(name)
	e, ok := c.Catalog.Get(name)
	if !ok {
		return Chosen{}, &RetiredError{Name: name, Version: true}
	}
	if err := Usable(ctx, e); err != nil {
		return Chosen{}, err
	}
	if name == Default || ref == "" {
		ref = e.Ref
	}
	if ref != c.Catalog.Default().Ref && c.Want != nil {
		c.Want(ref)
	}
	return c.ready(name, ref)
}

func (c *Chooser) ready(name, ref string) (Chosen, error) {
	ch := Chosen{Name: name, Ref: ref}
	if c.State == nil {
		return ch, nil
	}
	st := c.State(ref)
	ch.ID, ch.Manifest = st.Image.ID, st.Manifest
	if st.Err != nil && ref != c.Catalog.Default().Ref {
		return Chosen{}, &UnavailableError{Name: name, Reason: st.Err.Error()}
	}
	return ch, nil
}

// UnknownError: a space's new image isn't in the catalog (400).
type UnknownError struct {
	Name  string
	Known []string
}

func (e *UnknownError) Error() string {
	return fmt.Sprintf("image %q is not in this nbsandbox's catalog (GET /v1/images lists them: %v)", e.Name, e.Known)
}

// RetiredError: the space's image (or a version's) was removed from the
// catalog (409): an owner picks another, or the function is republished.
type RetiredError struct {
	Name    string
	Version bool
}

func (e *RetiredError) Error() string {
	if e.Version {
		return fmt.Sprintf("this version was published with the image %q, which this nbsandbox no longer offers: publish it again", e.Name)
	}
	return fmt.Sprintf("the space's image %q is no longer offered: an owner of the space picks another (PATCH the space's image)", e.Name)
}

// ScopeError: the caller's token lacks the image's scope (403).
type ScopeError struct{ Name, Scope string }

func (e *ScopeError) Error() string {
	return fmt.Sprintf("image %q needs the scope %s", e.Name, e.Scope)
}

// RequirementsError: a space with an image other than default has a
// requirements.txt (400): its packages come from its image.
type RequirementsError struct{ Name string }

func (e *RequirementsError) Error() string {
	return fmt.Sprintf("the space has a %s, but its image %q takes its packages from the image itself: remove the file, "+
		"or use the default image", RequirementsFile, e.Name)
}

// UnavailableError: the image isn't ready on the workers yet (503: being
// pulled, its manifest being read) or can't be used (a contract this
// nbsandboxd doesn't speak).
type UnavailableError struct{ Name, Reason string }

func (e *UnavailableError) Error() string {
	return fmt.Sprintf("image %q is not available: %s", e.Name, e.Reason)
}

// RetryAfter is the Retry-After an UnavailableError is answered with.
const RetryAfter = 30
