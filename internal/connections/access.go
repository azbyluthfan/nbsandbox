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

// MaxWriteTables bounds a connection's write_tables (and its upsert_tables
// and create_schemas).
const MaxWriteTables = 100

// Names a writable connection may list: the fetcher checks a write against
// the same patterns (fetcher-image/fetcher.py: TABLE_PART, PATH_SEGMENT).
var (
	tablePart   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)
	pathSegment = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.=+-]{0,254}$`)
)

// Writes is a connection's access and what it may write: tables
// (databases) or one prefix (object storage). Upserts are the tables runs
// may also upsert into: update rows, not only add them. Creates are the
// schemas runs may create tables in; a table in one may be written as if
// it were in Tables.
type Writes struct {
	Access  string   `json:"access"`
	Tables  []string `json:"write_tables,omitempty"`
	Prefix  string   `json:"write_prefix,omitempty"`
	Upserts []string `json:"upsert_tables,omitempty"`
	Creates []string `json:"create_schemas,omitempty"`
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
// schema.table (exact names, no patterns) or schemas runs may create tables
// in (create_schemas, exact names), or both, and may list upsert_tables,
// each in write_tables or in one of create_schemas; writable object storage
// names one path prefix (ending in /, no ..).
func checkWrites(typ string, w Writes) (Writes, error) {
	if w.Access == "" {
		w.Access = AccessRead
	}
	switch w.Access {
	case AccessRead:
		if len(w.Tables) > 0 || w.Prefix != "" || len(w.Upserts) > 0 || len(w.Creates) > 0 {
			return Writes{}, invalid("write_tables, upsert_tables, create_schemas and write_prefix are for access read_write")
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
		if len(w.Tables) == 0 && len(w.Creates) == 0 {
			return Writes{}, invalid("access read_write needs write_tables (the tables runs may append to, as schema.table) " +
				"or create_schemas (the schemas runs may create tables in)")
		}
		tables, err := tableList("write_tables", w.Tables)
		if err != nil {
			return Writes{}, err
		}
		creates, err := schemaList("create_schemas", w.Creates)
		if err != nil {
			return Writes{}, err
		}
		upserts, err := tableList("upsert_tables", w.Upserts)
		if err != nil {
			return Writes{}, err
		}
		for _, t := range upserts {
			schema, _, _ := strings.Cut(t, ".")
			if !slices.Contains(tables, t) && !slices.Contains(creates, schema) {
				return Writes{}, invalid("upsert_tables: %q isn't in write_tables or in one of create_schemas (an upsert inserts rows too): "+
					"list it in write_tables too", t)
			}
		}
		return Writes{Access: AccessReadWrite, Tables: tables, Upserts: upserts, Creates: creates}, nil
	}
	if len(w.Tables) > 0 {
		return Writes{}, invalid("write_tables is for databases: object storage names one write_prefix")
	}
	if len(w.Upserts) > 0 {
		return Writes{}, invalid("upsert_tables is for databases: object storage names one write_prefix")
	}
	if len(w.Creates) > 0 {
		return Writes{}, invalid("create_schemas is for databases: object storage names one write_prefix")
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

// tableList checks and sorts a list of schema.table (field names it).
func tableList(field string, in []string) ([]string, error) {
	if len(in) > MaxWriteTables {
		return nil, invalid("at most %d %s", MaxWriteTables, field)
	}
	out := make([]string, 0, len(in))
	for _, t := range in {
		t = strings.TrimSpace(t)
		schema, table, ok := strings.Cut(t, ".")
		if !ok || !tablePart.MatchString(schema) || !tablePart.MatchString(table) {
			return nil, invalid("%s: %q isn't schema.table (letters, digits, _ and $; exact names, no patterns)", field, t)
		}
		if slices.Contains(out, t) {
			return nil, invalid("%s: %q is listed twice", field, t)
		}
		out = append(out, t)
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.Sort(out)
	return out, nil
}

// schemaList checks and sorts a list of schema names (field names it).
func schemaList(field string, in []string) ([]string, error) {
	if len(in) > MaxWriteTables {
		return nil, invalid("at most %d %s", MaxWriteTables, field)
	}
	out := make([]string, 0, len(in))
	for _, s := range in {
		s = strings.TrimSpace(s)
		if !tablePart.MatchString(s) {
			return nil, invalid("%s: %q isn't a schema's name (letters, digits, _ and $; exact names, no patterns)", field, s)
		}
		if slices.Contains(out, s) {
			return nil, invalid("%s: %q is listed twice", field, s)
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil, nil
	}
	slices.Sort(out)
	return out, nil
}

// writesOf is a stored connection's access and targets.
func writesOf(c store.Connection) Writes {
	w := Writes{Access: c.Access, Prefix: c.WritePrefix}
	if w.Access == "" {
		w.Access = AccessRead
	}
	_ = json.Unmarshal([]byte(c.WriteTables), &w.Tables)
	_ = json.Unmarshal([]byte(c.UpsertTables), &w.Upserts)
	_ = json.Unmarshal([]byte(c.CreateSchemas), &w.Creates)
	if len(w.Upserts) == 0 {
		w.Upserts = nil
	}
	if len(w.Creates) == 0 {
		w.Creates = nil
	}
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
	upserts := w.Upserts
	if upserts == nil {
		upserts = []string{}
	}
	b, _ = json.Marshal(upserts)
	c.UpsertTables = string(b)
	creates := w.Creates
	if creates == nil {
		creates = []string{}
	}
	b, _ = json.Marshal(creates)
	c.CreateSchemas = string(b)
}
