// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"fmt"
	"sort"
	"strings"
)

// DefinedPrefix marks a connection the operator defines (docs/project/plan-v0.6.md,
// V5): a space declares a name with the type "defined:<name>", and a run's
// names map it to the ID "defined:<name>".
const DefinedPrefix = "defined:"

// Defined is a connection the operator defines in settings.
type Defined struct {
	Name     string
	Type     string
	Settings map[string]any
}

// DefinedView is how an operator's connection is listed: never anything
// but its name, type and URL.
type DefinedView struct {
	Name string `json:"name"`
	Type string `json:"type"`
	URL  string `json:"url"`
}

// SetDefined checks the operator's connections and makes them available:
// each is an http connection with credential per_run (it holds no secret:
// every member supplies their own), pointing where connections.allowed
// allows. Called once, when nbsandboxd starts.
func (s *Service) SetDefined(defs []Defined) error {
	out := map[string]map[string]any{}
	for _, d := range defs {
		if _, dup := out[d.Name]; dup {
			return fmt.Errorf("connections.defined: %q is defined twice", d.Name)
		}
		if d.Type != TypeHTTP {
			return fmt.Errorf("connections.defined: %q: type must be http, got %q", d.Name, d.Type)
		}
		if _, ok := d.Settings["secret"]; ok {
			return fmt.Errorf("connections.defined: %q: an operator's connection holds no secret", d.Name)
		}
		norm, err := s.check(d.Name, d.Type, d.Settings)
		if err != nil {
			return fmt.Errorf("connections.defined: %q: %w", d.Name, err)
		}
		if !PerRun(d.Type, norm) {
			return fmt.Errorf("connections.defined: %q: needs credential: per_run (an operator's connection holds no secret: each run supplies its own)", d.Name)
		}
		out[d.Name] = norm
	}
	s.defined = out
	return nil
}

// ListDefined lists the operator's connections, by name.
func (s *Service) ListDefined() []DefinedView {
	out := make([]DefinedView, 0, len(s.defined))
	for n, st := range s.defined {
		out = append(out, DefinedView{Name: n, Type: TypeHTTP, URL: str(st, "url")})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// definedName is the operator's connection a declared type or a resolved
// ID names ("" if it names none).
func definedName(s string) string {
	n, ok := strings.CutPrefix(s, DefinedPrefix)
	if !ok {
		return ""
	}
	return n
}

// definedSettings are an operator's connection's settings, if it exists.
func (s *Service) definedSettings(typeOrID string) (map[string]any, bool) {
	n := definedName(typeOrID)
	if n == "" {
		return nil, false
	}
	st, ok := s.defined[n]
	return st, ok
}
