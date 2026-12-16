// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"encoding/json"
	"regexp"
	"slices"
	"strings"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Access: what runs may do through a connection (docs/project/plan-writes.md).
const (
	AccessRead      = store.AccessRead      // the default: reads only
	AccessReadWrite = store.AccessReadWrite // also writes, to the targets it names
)

// MaxWriteTables bounds a connection's write_tables.
const MaxWriteTables = 100

// Names a writable connection may list: the fetcher checks a write against
// the same patterns (fetcher-image/fetcher.py: TABLE_PART, PATH_SEGMENT).
var (
	tablePart   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
	pathSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.=+-]{0,254}$`)
)

// Writes is a connection's access and what it may write: tables
// (databases) or one prefix (object storage).
type Writes struct {
	Access string   `json:"access"`
	Tables []string `json:"write_tables,omitempty"`
	Prefix string   `json:"write_prefix,omitempty"`
}

// writable says whether runs can write to this connection type at all.
func writable(typ string) bool {
	switch typ {
	case TypePostgreSQL, TypeMySQL, TypeSQLServer, TypeS3, TypeAzureBlob:
		return true
	}
	return false
}

func isDatabase(typ string) bool {
	return typ == TypePostgreSQL || typ == TypeMySQL || typ == TypeSQLServer
}

// checkWrites checks and normalises a connection's access and targets: a
// read-only connection names none; a writable database lists tables as
// schema.table (exact names, no patterns); writable object storage names
// one path prefix (ending in /, no ..).
func checkWrites(typ string, w Writes) (Writes, error) {
	if w.Access == "" {
		w.Access = AccessRead
	}
	switch w.Access {
	case AccessRead:
		if len(w.Tables) > 0 || w.Prefix != "" {
			return Writes{}, invalid("write_tables and write_prefix are for access read_write")
		}
		return Writes{Access: AccessRead}, nil
	case AccessReadWrite:
	default:
		return Writes{}, invalid("access must be read or read_write, got %q", w.Access)
	}
	if !writable(typ) {
		if typ == TypeHTTP {
			return Writes{}, invalid("http connections take no access: requests through the fetcher may already use any method, and the API's own credential decides what they may do")
		}
		return Writes{}, invalid("%s connections can't be written to", typ)
	}
	if isDatabase(typ) {
		if w.Prefix != "" {
			return Writes{}, invalid("write_prefix is for object storage: a database lists write_tables")
		}
		if len(w.Tables) == 0 {
			return Writes{}, invalid("access read_write needs write_tables: the tables runs may append to, as schema.table")
		}
		if len(w.Tables) > MaxWriteTables {
			return Writes{}, invalid("at most %d write_tables", MaxWriteTables)
		}
		out := make([]string, 0, len(w.Tables))
		for _, t := range w.Tables {
			t = strings.TrimSpace(t)
			schema, table, ok := strings.Cut(t, ".")
			if !ok || !tablePart.MatchString(schema) || !tablePart.MatchString(table) {
				return Writes{}, invalid("write_tables: %q isn't schema.table (letters, digits, _ and $; exact names, no patterns)", t)
			}
			if slices.Contains(out, t) {
				return Writes{}, invalid("write_tables: %q is listed twice", t)
			}
			out = append(out, t)
		}
		slices.Sort(out)
		return Writes{Access: AccessReadWrite, Tables: out}, nil
	}
	if len(w.Tables) > 0 {
		return Writes{}, invalid("write_tables is for databases: object storage names one write_prefix")
	}
	p := strings.TrimSpace(w.Prefix)
	if p == "" {
		return Writes{}, invalid("access read_write needs write_prefix: the folder in the bucket or container runs may write under, e.g. exports/")
	}
	if !strings.HasSuffix(p, "/") {
		p += "/"
	}
	if len(p) > 512 {
		return Writes{}, invalid("write_prefix is longer than 512 characters")
	}
	for _, seg := range strings.Split(strings.TrimSuffix(p, "/"), "/") {
		if !pathSegment.MatchString(seg) {
			return Writes{}, invalid("write_prefix %q: segments of letters, digits and _ . = + -, separated by single slashes, "+
				"none starting with '.' or '-' (no leading /, no ..)", w.Prefix)
		}
	}
	return Writes{Access: AccessReadWrite, Prefix: p}, nil
}

// writesOf is a stored connection's access and targets.
func writesOf(c store.Connection) Writes {
	w := Writes{Access: c.Access, Prefix: c.WritePrefix}
	if w.Access == "" {
		w.Access = AccessRead
	}
	_ = json.Unmarshal([]byte(c.WriteTables), &w.Tables)
	return w
}

// setWrites stores w on c.
func setWrites(c *store.Connection, w Writes) {
	c.Access, c.WritePrefix = w.Access, w.Prefix
	tables := w.Tables
	if tables == nil {
		tables = []string{}
	}
	b, _ := json.Marshal(tables)
	c.WriteTables = string(b)
}
