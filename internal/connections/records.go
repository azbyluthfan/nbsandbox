// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// WritesSettings are the operator's settings for writes
// (connections.writes; docs/project/plan-writes.md).
type WritesSettings struct {
	// Enabled: false refuses every write, whatever a connection allows.
	Enabled bool
	// MaxBytes caps what one run, session or call may write (Arrow bytes
	// its fetcher receives); past it, writes are refused for the rest of it.
	MaxBytes int64
}

// ActionWrite is the audit log's action for a write through a fetcher.
const ActionWrite = "connection.write"

// Scope is what a run, session or function call acts as, for writes: it
// may write only if its caller has write in the space, and only through
// connections their owner made writable.
type Scope struct {
	SpaceID string
	// Session: an interactive session's fetcher (its writes go to the
	// audit log; a run's are also recorded on the run).
	Session bool
	// ReadOnly, if set, is why it may not write whatever the caller's role
	// (a read-only session).
	ReadOnly string
}

// SetAudit gives the service the audit log, where writes are recorded.
func (s *Service) SetAudit(r *audit.Recorder) { s.audit = r }

// writeDenied is why a run acting as owner in scope may not write ("" if
// it may), asked once per fetcher.
func (s *Service) writeDenied(ctx context.Context, owner string, scope Scope) (string, error) {
	if !s.d.Writes.Enabled {
		return "writes are turned off on this nbsandbox (connections.writes.enabled)", nil
	}
	if scope.ReadOnly != "" {
		return scope.ReadOnly, nil
	}
	if scope.SpaceID == "" {
		return "this run isn't in a space it may write in", nil
	}
	groups, err := s.d.Groups.Of(ctx, owner)
	if err != nil {
		return "", err
	}
	sp, err := s.d.DB.SpaceAccess(ctx, owner, groups, scope.SpaceID)
	if errors.Is(err, store.ErrNotFound) {
		return "you have no role in this space any more: writing needs write", nil
	}
	if err != nil {
		return "", err
	}
	if !spaces.Role(sp.Role).Allows(spaces.RoleWrite) {
		return fmt.Sprintf("you have %s access to this space: writing needs write", sp.Role), nil
	}
	return "", nil
}

// fetcherWrite is a writable source's targets in the fetcher's
// configuration, or why this run may not write through it.
type fetcherWrite struct {
	Tables  []string `json:"tables,omitempty"`
	Upserts []string `json:"upsert,omitempty"`
	Creates []string `json:"create,omitempty"` // schemas it may create tables in
	Prefix  string   `json:"prefix,omitempty"`
	Refused string   `json:"refused,omitempty"`
}

// fetcherWrites is the run's record key and its cap.
type fetcherWrites struct {
	Key      string `json:"key"`
	MaxBytes int64  `json:"max_bytes"`
}

// record is one write as the fetcher prints it.
type record struct {
	Name   string   `json:"name"`
	Type   string   `json:"type"`
	Op     string   `json:"op"` // append, upsert, write_file or create_table
	Target string   `json:"target"`
	Key    []string `json:"key"` // a keyed append's or an upsert's, a created table's primary key
	Rows   int64    `json:"rows"`
	// Rows into a table: nil where the database doesn't tell them apart.
	Inserted *int64 `json:"inserted"`
	Updated  *int64 `json:"updated"`
	Skipped  *int64 `json:"skipped"`
	// Created: a create_table's, whether it created the table.
	Created *bool  `json:"created"`
	Bytes   int64  `json:"bytes"`
	Outcome string `json:"outcome"` // ok, refused or failed
	Reason  string `json:"reason"`
}

// what is how a record names its write: the op, with its key.
func (r record) what() string {
	if len(r.Key) == 0 {
		return r.Op
	}
	return fmt.Sprintf("%s (key %s)", r.Op, strings.Join(r.Key, ", "))
}

// optional is n for a log line: its value, or nil.
func optional(n *int64) any {
	if n == nil {
		return nil
	}
	return *n
}

// optionalBool is b for a log line: its value, or nil.
func optionalBool(b *bool) any {
	if b == nil {
		return nil
	}
	return *b
}

// counts are a table's rows inserted, updated and skipped, those the
// database told.
func (r record) counts() string {
	var parts []string
	for _, c := range []struct {
		n    *int64
		what string
	}{{r.Inserted, "inserted"}, {r.Updated, "updated"}, {r.Skipped, "skipped"}} {
		if c.n != nil && (*c.n != 0 || len(r.Key) > 0) {
			parts = append(parts, fmt.Sprintf("%d %s", *c.n, c.what))
		}
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

// parseRecord checks a record line's signature with key and reads it.
func parseRecord(key []byte, line string) (record, error) {
	rest, ok := strings.CutPrefix(line, isolation.FetcherRecordPrefix)
	if !ok {
		return record{}, errors.New("not a write record")
	}
	mac, payload, ok := strings.Cut(rest, " ")
	if !ok {
		return record{}, errors.New("a write record without its signature")
	}
	got, err := hex.DecodeString(mac)
	h := hmac.New(sha256.New, key)
	h.Write([]byte(payload))
	if err != nil || !hmac.Equal(got, h.Sum(nil)) {
		return record{}, errors.New("a write record whose signature doesn't match")
	}
	var r record
	if err := json.Unmarshal([]byte(payload), &r); err != nil {
		return record{}, fmt.Errorf("a write record: %w", err)
	}
	return r, nil
}

// recorder returns what a fetcher's write records go to: the run's writes
// (those that wrote) and the audit log (all of them).
func (s *Service) recorder(id, owner string, scope Scope, key []byte) func(string) {
	return func(line string) {
		r, err := parseRecord(key, line)
		if err != nil {
			s.d.Log.Warn("a fetcher's write record refused", "id", id, "error", err)
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if r.Op != "upsert" && r.Op != "append" && r.Op != "create_table" {
			r.Key = nil
		}
		if r.Op != "create_table" {
			r.Created = nil
		} else {
			r.Rows, r.Bytes, r.Inserted, r.Updated, r.Skipped = 0, 0, nil, nil, nil
			if r.Created == nil {
				r.Created = new(bool)
			}
		}
		if r.Outcome == "ok" && !scope.Session && (r.Op == "append" || r.Op == "upsert" || r.Op == "write_file" || r.Op == "create_table") {
			w := store.RunWrite{RunID: id, Name: r.Name, Type: r.Type, Op: r.Op, Target: r.Target, Key: r.Key,
				Rows: r.Rows, Bytes: r.Bytes, Created: r.Created, WrittenAt: s.d.Now()}
			if r.Op == "append" || r.Op == "upsert" {
				w.Inserted, w.Updated, w.Skipped = r.Inserted, r.Updated, r.Skipped
			}
			if err := s.d.DB.InsertRunWrite(ctx, w); err != nil {
				s.d.Log.Error("record a run's write", "run_id", id, "error", err)
			}
		}
		status, detail := http.StatusOK, fmt.Sprintf("%s %s %s: %d rows%s, %d bytes", r.what(), r.Name, r.Target, r.Rows, r.counts(), r.Bytes)
		if r.Op == "create_table" {
			detail = fmt.Sprintf("%s %s %s: created", r.what(), r.Name, r.Target)
			if !*r.Created {
				detail = fmt.Sprintf("%s %s %s: there already, as asked (nothing changed)", r.what(), r.Name, r.Target)
			}
		}
		switch r.Outcome {
		case "ok":
		case "refused":
			status, detail = http.StatusForbidden, fmt.Sprintf("%s %s %s refused: %s", r.what(), r.Name, r.Target, r.Reason)
		default:
			status, detail = http.StatusBadGateway, fmt.Sprintf("%s %s %s failed: %s", r.what(), r.Name, r.Target, r.Reason)
		}
		s.d.Log.Info("connection write", "id", id, "space_id", scope.SpaceID, "owner", owner, "name", r.Name, "op", r.Op,
			"key", strings.Join(r.Key, ","), "target", r.Target, "rows", r.Rows, "inserted", optional(r.Inserted), "updated", optional(r.Updated),
			"skipped", optional(r.Skipped), "created", optionalBool(r.Created), "bytes", r.Bytes, "outcome", r.Outcome)
		if s.audit == nil {
			return
		}
		actx := audit.WithNote(audit.WithVia(ctx, "fetcher"))
		audit.SetDetail(actx, detail)
		s.audit.Record(actx, audit.Entry{Actor: owner, Method: "fetcher", Action: ActionWrite, SpaceID: scope.SpaceID,
			Target: id, Status: status})
	}
}
