// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package auth

import (
	"context"
	"fmt"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Groups in shared spaces (docs/project/plan-shared-spaces.md#groups). A
// space grants a role to a group principal as to a caller:
// "group:<provider>:<name>", where provider is the identity provider's
// id_prefix ("basic" for users.yaml), so groups of different providers never
// collide. Caller IDs never start with "group:": usernames have no ":", and
// id_prefix can't be "group".
const (
	GroupPrefix = "group:"
	// BasicGroups is the provider of users.yaml's groups.
	BasicGroups = "basic"
	// MaxGroups bounds the groups taken from one token; the rest are
	// ignored.
	MaxGroups = 1000
	// maxGroupValue bounds a group's name as the provider sends it.
	maxGroupValue = 255
	// DefaultGroupsMaxAge is auth.groups_max_age's default.
	DefaultGroupsMaxAge = 24 * time.Hour
)

// basicGroupRE is a users.yaml group name.
var basicGroupRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// GroupPrincipal is the principal of provider's group name.
func GroupPrincipal(provider, name string) string { return GroupPrefix + provider + ":" + name }

// IsGroup reports whether a principal is a group's.
func IsGroup(principal string) bool { return strings.HasPrefix(principal, GroupPrefix) }

// ParseGroup splits a group principal into its provider and name. The name
// may itself contain ":".
func ParseGroup(principal string) (provider, name string, err error) {
	rest, ok := strings.CutPrefix(principal, GroupPrefix)
	if !ok {
		return "", "", fmt.Errorf("a group is group:<provider>:<name>, got %q", principal)
	}
	provider, name, ok = strings.Cut(rest, ":")
	if !ok || provider == "" || name == "" {
		return "", "", fmt.Errorf("a group is group:<provider>:<name> (the provider is basic, or the identity provider's id_prefix), got %q", principal)
	}
	if provider == BasicGroups {
		if !basicGroupRE.MatchString(name) {
			return "", "", fmt.Errorf("a users.yaml group's name is 1 to 64 letters, digits, '.', '_' or '-', got %q", name)
		}
	} else if !idPrefixRE.MatchString(provider) {
		return "", "", fmt.Errorf("%q is not an identity provider's id_prefix", provider)
	}
	if !validGroupValue(name) {
		return "", "", fmt.Errorf("a group's name is 1 to %d bytes without control characters or surrounding spaces", maxGroupValue)
	}
	return provider, name, nil
}

// validGroupValue: a group name a provider sends that nbsandbox takes.
func validGroupValue(v string) bool {
	if v == "" || len(v) > maxGroupValue || strings.TrimSpace(v) != v {
		return false
	}
	for _, r := range v {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

// tokenGroups are the group principals of a token's groups claim: a list
// of strings (or one string). Values nbsandbox can't use are ignored, and
// so is everything past MaxGroups.
func tokenGroups(provider string, claim any) []string {
	var vals []string
	switch v := claim.(type) {
	case string:
		vals = []string{v}
	case []any:
		vals = strings2(v)
	}
	out := make([]string, 0, min(len(vals), MaxGroups))
	for _, v := range vals {
		if len(out) == MaxGroups {
			break
		}
		if validGroupValue(v) {
			out = append(out, GroupPrincipal(provider, v))
		}
	}
	return out
}

// GroupStore keeps each caller's groups as last seen (store.DB).
type GroupStore interface {
	// CallerGroups returns caller's groups and when they were seen; a
	// zero time if never.
	CallerGroups(ctx context.Context, caller string) ([]string, time.Time, error)
	PutCallerGroups(ctx context.Context, caller string, groups []string, at time.Time) error
}

// Groups finds a caller's groups for a check of their role in a space: the
// request's own, when the check is for the caller who sent it; otherwise
// (a schedule's fire, a run's write, anything without a request) the
// groups their last authenticated request had, if seen within MaxAge. Older,
// their group-derived roles lapse until they send a request again.
type Groups struct {
	Store  GroupStore    // nil: only a request's own groups count
	MaxAge time.Duration // default DefaultGroupsMaxAge
	Log    *slog.Logger
	Now    func() time.Time // default time.Now

	mu   sync.Mutex
	seen map[string]seenGroups // by caller: what this process last wrote
}

type seenGroups struct {
	key string
	at  time.Time
}

// maxSeen bounds the cache of written groups (cleared when full).
const maxSeen = 100_000

func (g *Groups) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *Groups) maxAge() time.Duration {
	if g.MaxAge > 0 {
		return g.MaxAge
	}
	return DefaultGroupsMaxAge
}

// refresh is how often unchanged groups are written again, so that seen_at
// stays well within MaxAge while the caller is active.
func (g *Groups) refresh() time.Duration { return min(time.Minute, g.maxAge()/2) }

// Seen records an authenticated caller's groups: written when they changed,
// or when this process last wrote them longer ago than a minute (less for
// a MaxAge under two minutes). A failure is logged; the request goes on.
func (g *Groups) Seen(ctx context.Context, p Principal) {
	if g == nil || g.Store == nil || !p.groupsKnown || p.ID == "" {
		return
	}
	key := strings.Join(p.Groups, "\n")
	now := g.now()
	g.mu.Lock()
	if s, ok := g.seen[p.ID]; ok && s.key == key && now.Sub(s.at) < g.refresh() {
		g.mu.Unlock()
		return
	}
	if g.seen == nil || len(g.seen) >= maxSeen {
		g.seen = map[string]seenGroups{}
	}
	g.seen[p.ID] = seenGroups{key: key, at: now}
	g.mu.Unlock()
	groups := p.Groups
	if groups == nil {
		groups = []string{}
	}
	if err := g.Store.PutCallerGroups(context.WithoutCancel(ctx), p.ID, groups, now); err != nil {
		g.mu.Lock()
		delete(g.seen, p.ID) // try again on the next request
		g.mu.Unlock()
		if g.Log != nil {
			g.Log.Warn("record a caller's groups", "caller", p.ID, "error", err)
		}
	}
}

// Of returns caller's groups for a check of their role (see Groups).
// Safe on a nil Groups: the request's own groups only.
func (g *Groups) Of(ctx context.Context, caller string) ([]string, error) {
	if p, ok := From(ctx); ok && p.ID == caller && p.groupsKnown {
		return p.Groups, nil
	}
	if g == nil || g.Store == nil {
		return nil, nil
	}
	groups, at, err := g.Store.CallerGroups(ctx, caller)
	if err != nil {
		return nil, err
	}
	if at.IsZero() || g.now().Sub(at) > g.maxAge() {
		return nil, nil
	}
	return groups, nil
}

// Lapsed reports whether caller has groups too old for a check without a
// request (Of ignores them), and when they were last seen: to explain why
// a schedule lost its access.
func (g *Groups) Lapsed(ctx context.Context, caller string) (time.Time, bool) {
	if g == nil || g.Store == nil {
		return time.Time{}, false
	}
	if p, ok := From(ctx); ok && p.ID == caller && p.groupsKnown {
		return time.Time{}, false
	}
	groups, at, err := g.Store.CallerGroups(ctx, caller)
	if err != nil || at.IsZero() || len(groups) == 0 {
		return time.Time{}, false
	}
	return at, g.now().Sub(at) > g.maxAge()
}

// MaxAgeOf is the groups' maximum age in effect.
func (g *Groups) MaxAgeOf() time.Duration {
	if g == nil {
		return DefaultGroupsMaxAge
	}
	return g.maxAge()
}
