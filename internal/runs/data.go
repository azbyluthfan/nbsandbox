// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/connections"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// DataAccess gives runs their external data (docs/project/plan-data-access.md):
// it settles which connection each of a space's names means when a run is
// submitted, and makes the run's fetcher when it starts
// (internal/connections).
type DataAccess interface {
	// Resolve settles the caller's own bindings (docs/project/plan-shared-spaces.md):
	// every declared name, or only those in only, must be bound.
	Resolve(ctx context.Context, caller, spaceID, environment string, only []string) (string, map[string]string, error)
	// Declared is the space's declared names and their types.
	Declared(ctx context.Context, spaceID string) (map[string]string, error)
	Types(ctx context.Context, owner string, names map[string]string) (map[string]string, error)
	// Fetcher makes a run's fetcher; scope decides whether it may write
	// through writable connections (docs/project/plan-writes.md).
	Fetcher(ctx context.Context, runID, owner string, names map[string]string, expires time.Time, scope connections.Scope) (*isolation.Fetcher, error)
	// SealCredentials checks the credentials a run supplies for its names
	// (docs/project/plan-v0.6.md, V4) and seals them for the run.
	SealCredentials(ctx context.Context, subject, owner string, names map[string]string,
		given map[string]connections.Credential, now time.Time) ([]store.RunCredential, error)
	// PerRunNames are the names (resolved for owner) whose connection takes
	// a credential per run, which a schedule can't supply.
	PerRunNames(ctx context.Context, owner string, names map[string]string) ([]string, error)
}

// ErrCredentialExpired: a run's credential would expire before its time
// limit ends, so it fails before any notebook code runs.
var ErrCredentialExpired = errors.New("credential_expired")

// sealCredentials checks and seals a new run's credentials.
func (m *Manager) sealCredentials(ctx context.Context, runID, owner string, names map[string]string, given map[string]connections.Credential) ([]store.RunCredential, error) {
	if m.d.Data == nil || len(names) == 0 {
		if len(given) > 0 {
			return nil, &spaces.InvalidError{Msg: "connection_credentials: this run reads no connections"}
		}
		return nil, nil
	}
	creds, err := m.d.Data.SealCredentials(ctx, runID, owner, names, given, m.d.Now())
	var ie *connections.InvalidError
	if errors.As(err, &ie) {
		return nil, &spaces.InvalidError{Msg: ie.Msg} // a bad request, as the run's other checks answer
	}
	return creds, err
}

// resolveData settles a new run's environment and names. A function's run
// gets only the names its version declared, resolved with the caller's
// bindings, which must match them (name and type) or nothing runs.
func (m *Manager) resolveData(ctx context.Context, owner, spaceID string, req SubmitRequest, sub submission) (string, map[string]string, error) {
	if sub.function != "" && len(sub.connections) == 0 {
		if req.Environment != "" {
			return "", nil, &spaces.InvalidError{Msg: "environment: this function reads no connections"}
		}
		return "", nil, nil
	}
	if m.d.Data == nil {
		if sub.function != "" {
			return "", nil, &spaces.InvalidError{Msg: "this function reads connections, and connections are off on this nbsandbox"}
		}
		if req.Environment != "" {
			return "", nil, &spaces.InvalidError{Msg: "environment: connections are off on this nbsandbox"}
		}
		return "", nil, nil
	}
	var only []string // a function's run: only the names its version declared
	if sub.function != "" {
		only = make([]string, 0, len(sub.connections))
		for name := range sub.connections {
			only = append(only, name)
		}
	}
	env, names, err := m.d.Data.Resolve(ctx, owner, spaceID, req.Environment, only)
	if err != nil {
		if sub.function != "" {
			var ie *spaces.InvalidError
			if errors.As(err, &ie) {
				return "", nil, &spaces.InvalidError{Msg: "function " + sub.function + ": " + ie.Msg}
			}
		}
		return "", nil, err
	}
	if sub.function == "" {
		return env, names, nil
	}
	types, err := m.d.Data.Types(ctx, owner, names)
	if err != nil {
		return "", nil, err
	}
	var missing []string
	own := map[string]string{}
	for name, typ := range sub.connections {
		switch {
		case names[name] == "":
			missing = append(missing, fmt.Sprintf("%s (%s, not bound)", name, typ))
		case types[name] != typ:
			missing = append(missing, fmt.Sprintf("%s (%s, bound to a %s connection)", name, typ, types[name]))
		default:
			own[name] = names[name]
		}
	}
	if len(missing) > 0 {
		sort.Strings(missing)
		where := "this space"
		if env != "" {
			where = "this space's environment " + env
		}
		return "", nil, &spaces.InvalidError{Msg: fmt.Sprintf("function %s needs connections %s doesn't give it: %s",
			sub.function, where, strings.Join(missing, ", "))}
	}
	return env, own, nil
}

// declaredConnections is what a version being published reads: the names
// its space declares and their types.
func (m *Manager) declaredConnections(ctx context.Context, _, spaceID string) (string, error) {
	if m.d.Data == nil {
		return "{}", nil
	}
	types, err := m.d.Data.Declared(ctx, spaceID)
	if err != nil {
		return "", err
	}
	if types == nil {
		types = map[string]string{}
	}
	b, _ := json.Marshal(types)
	return string(b), nil
}

// fetcherFor makes a starting run's fetcher, if its space binds names.
func (e *executor) fetcherFor(ctx context.Context, r store.Run) (*isolation.Fetcher, error) {
	if r.Environment == "" || e.d.Data == nil {
		return nil, nil
	}
	names, err := e.d.DB.RunConnections(ctx, r.ID)
	if err != nil || len(names) == 0 {
		return nil, err
	}
	creds, err := e.d.DB.Credentials(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	_, timeout := e.cfg.sizeOf(r.Size)
	ends := e.d.Now().Add(timeout)
	for _, n := range sortedKeys(creds) {
		if c := creds[n]; !c.ExpiresAt.IsZero() && c.ExpiresAt.Before(ends) {
			return nil, fmt.Errorf("%w: %q's credential expires at %s, before the run's time limit would end (%s)", ErrCredentialExpired,
				n, c.ExpiresAt.UTC().Format(time.RFC3339), ends.UTC().Format(time.RFC3339))
		}
	}
	// The gateway token outlives the run's timeout a little: the run is
	// stopped by then whatever happens.
	// A run, a schedule's or a function call writes as its caller: only
	// with write in the space (checked now, at start).
	return e.d.Data.Fetcher(ctx, r.ID, r.Owner, names, e.d.Now().Add(timeout+5*time.Minute), connections.Scope{SpaceID: r.SpaceID})
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
