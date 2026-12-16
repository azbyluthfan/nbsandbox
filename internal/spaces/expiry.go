// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Expiring spaces (docs/use/spaces-and-files.md): a space with an expiry is
// deleted once it has gone unused that long. A run or function call, a
// session opening or ending, a file change and a publish are use (Touch).

// Expiry bounds.
const (
	// MinExpiry is the shortest expiry a space may have.
	MinExpiry = time.Hour
	// DefaultMaxExpiry is spaces.max_expiry's default: a year.
	DefaultMaxExpiry = 8760 * time.Hour
)

// ParseExpiry reads an expiry: a duration such as "72h" or "90m", or "0"
// for none.
func ParseExpiry(v string) (time.Duration, error) {
	v = strings.TrimSpace(v)
	if v == "0" {
		return 0, nil
	}
	d, err := time.ParseDuration(v)
	if err != nil || d < 0 {
		return 0, invalid("expires_after must be a duration such as \"72h\" or \"90m\" (\"0\" for none), got %q", v)
	}
	return d, nil
}

// FormatExpiry writes an expiry the way ParseExpiry reads it, as short as
// it goes: "72h", "90m", "45s".
func FormatExpiry(d time.Duration) string {
	switch {
	case d == 0:
		return "0"
	case d%time.Hour == 0:
		return strconv.FormatInt(int64(d/time.Hour), 10) + "h"
	case d%time.Minute == 0:
		return strconv.FormatInt(int64(d/time.Minute), 10) + "m"
	case d%time.Second == 0:
		return strconv.FormatInt(int64(d/time.Second), 10) + "s"
	}
	return d.String()
}

// validExpiry checks an expiry a caller asked for (0: none).
func (s *Service) validExpiry(d time.Duration) error {
	switch {
	case d == 0 && s.cfg.DefaultExpiry > 0:
		return invalid("spaces on this server always expire (spaces.default_expiry %s): expires_after must be between %s and %s",
			FormatExpiry(s.cfg.DefaultExpiry), FormatExpiry(s.cfg.MinExpiry), FormatExpiry(s.cfg.MaxExpiry))
	case d == 0:
		return nil
	case d < s.cfg.MinExpiry || d > s.cfg.MaxExpiry:
		return invalid("expires_after must be between %s and %s, or 0 for none; got %s",
			FormatExpiry(s.cfg.MinExpiry), FormatExpiry(s.cfg.MaxExpiry), FormatExpiry(d))
	}
	return nil
}

// Touch records use of a space: an expiring space's expiry moves forward
// (seldom written: see store.TouchSpace). It never fails its caller.
func (s *Service) Touch(ctx context.Context, id string) {
	if _, err := s.db.TouchSpace(context.WithoutCancel(ctx), id, s.now()); err != nil {
		s.log.Warn("expiry: record a space's use", "space_id", id, "error", err)
	}
}

// expireBatch is how many expired spaces one pass deletes at most; the
// rest wait for the next.
const expireBatch = 100

// DeleteExpired deletes spaces past their expiry, as DELETE
// /v1/spaces/{id} does: the row with its runs, functions, schedules,
// members and bindings, the folder on this host, and (with the cleanup's
// next CollectGarbage) the files' contents. A space in use (a queued or
// running run, an open session) is left for a later pass; one with a
// schedule that is on or a published function never expires. It returns
// the spaces it deleted.
func (s *Service) DeleteExpired(ctx context.Context) ([]Space, error) {
	now := s.now()
	list, err := s.db.ExpiredSpaces(ctx, now, expireBatch)
	if err != nil {
		return nil, fmt.Errorf("expired spaces: %w", err)
	}
	var out []Space
	for _, sp := range list {
		gone, err := s.deleteExpired(ctx, sp.ID, now)
		if err != nil {
			s.log.Warn("expiry: delete a space", "space_id", sp.ID, "error", err)
			continue
		}
		if gone {
			out = append(out, fromStore(sp))
		}
	}
	return out, nil
}

func (s *Service) deleteExpired(ctx context.Context, id string, now time.Time) (bool, error) {
	unlock := s.lock(id)
	defer unlock()
	gone, err := s.db.DeleteExpiredSpace(ctx, id, now)
	if err != nil || !gone {
		return false, err
	}
	s.removeDeleted(id)
	return true, nil
}
