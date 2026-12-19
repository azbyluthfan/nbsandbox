// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

func TestCheckWrites(t *testing.T) {
	for _, c := range []struct {
		typ  string
		in   Writes
		want Writes
		err  string
	}{
		{TypePostgreSQL, Writes{}, Writes{Access: AccessRead}, ""},
		{TypeHTTP, Writes{Access: AccessRead}, Writes{Access: AccessRead}, ""},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.b", "public.a"}},
			Writes{Access: AccessReadWrite, Tables: []string{"public.a", "public.b"}}, ""},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.b", "public.b"}}, Writes{}, "listed twice"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "exports/daily"}, Writes{Access: AccessReadWrite, Prefix: "exports/daily/"}, ""},
		{TypeAzureBlob, Writes{Access: AccessReadWrite, Prefix: "out/"}, Writes{Access: AccessReadWrite, Prefix: "out/"}, ""},
		// Refusals.
		{TypePostgreSQL, Writes{Access: "write"}, Writes{}, "read or read_write"},
		{TypePostgreSQL, Writes{Tables: []string{"public.a"}}, Writes{}, "for access read_write"},
		{TypeS3, Writes{Access: AccessRead, Prefix: "x/"}, Writes{}, "for access read_write"},
		{TypeHTTP, Writes{Access: AccessReadWrite}, Writes{}, "http connections take no access"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite}, Writes{}, "write_tables"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Prefix: "x/", Tables: []string{"public.a"}}, Writes{}, "write_prefix is for object storage"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"scores"}}, Writes{}, "schema.table"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.*"}}, Writes{}, "schema.table"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{`public."a"`}}, Writes{}, "schema.table"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"a.b.c"}}, Writes{}, "schema.table"},
		{TypeS3, Writes{Access: AccessReadWrite}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Tables: []string{"public.a"}}, Writes{}, "write_tables is for databases"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "../x/"}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "a/../b/"}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "/abs/"}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: `a\b/`}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "a//b/"}, Writes{}, "write_prefix"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "*/"}, Writes{}, "write_prefix"},
		// Upserts: some of the write tables.
		{TypeMySQL, Writes{Access: AccessReadWrite, Tables: []string{"crm.b", "crm.a"}, Upserts: []string{"crm.b"}},
			Writes{Access: AccessReadWrite, Tables: []string{"crm.a", "crm.b"}, Upserts: []string{"crm.b"}}, ""},
		{TypeSQLServer, Writes{Access: AccessReadWrite, Tables: []string{"dbo.a"}, Upserts: []string{}},
			Writes{Access: AccessReadWrite, Tables: []string{"dbo.a"}}, ""},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.a"}, Upserts: []string{"public.b"}}, Writes{},
			`upsert_tables: "public.b" isn't in write_tables`},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.a"}, Upserts: []string{"public.a", "public.a"}}, Writes{},
			"upsert_tables: \"public.a\" is listed twice"},
		{TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: []string{"public.a"}, Upserts: []string{"public.*"}}, Writes{},
			"upsert_tables: \"public.*\" isn't schema.table"},
		{TypePostgreSQL, Writes{Upserts: []string{"public.a"}}, Writes{}, "for access read_write"},
		{TypeS3, Writes{Access: AccessReadWrite, Prefix: "x/", Upserts: []string{"public.a"}}, Writes{}, "upsert_tables is for databases"},
	} {
		got, err := checkWrites(c.typ, c.in)
		if c.err != "" {
			if !isInvalid(err) || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s %+v: %v, want %q", c.typ, c.in, err, c.err)
			}
			continue
		}
		if err != nil || !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s %+v: %+v %v, want %+v", c.typ, c.in, got, err, c.want)
		}
	}
	var many []string
	for i := range MaxWriteTables + 1 {
		many = append(many, "public.t"+strings.Repeat("x", i%5)+string(rune('a'+i%26))+strings.Repeat("y", i/26))
	}
	if _, err := checkWrites(TypePostgreSQL, Writes{Access: AccessReadWrite, Tables: many}); !isInvalid(err) {
		t.Errorf("too many tables: %v", err)
	}
}

func TestConnectionAccess(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newService(t)
	in := pg("crm", "pg.internal")
	in.Writes = Writes{Access: AccessReadWrite, Tables: []string{"public.scores"}}
	v, err := s.Create(ctx, "alice", in)
	if err != nil || v.Access != AccessReadWrite || !reflect.DeepEqual(v.WriteTables, []string{"public.scores"}) {
		t.Fatalf("create: %+v %v", v, err)
	}
	if got, _ := s.Get(ctx, "alice", v.ID); got.Access != AccessReadWrite || !reflect.DeepEqual(got.WriteTables, []string{"public.scores"}) {
		t.Fatalf("stored: %+v", got)
	}
	// A default connection is read-only.
	ro, err := s.Create(ctx, "alice", pg("ro", "pg.internal"))
	if err != nil || ro.Access != AccessRead || len(ro.WriteTables) != 0 {
		t.Fatalf("default: %+v %v", ro, err)
	}
	// Changing the tables; then read, which drops them.
	tables := []string{"public.scores", "audit.events"}
	if v, err = s.Update(ctx, "alice", v.ID, Patch{WriteTables: &tables}); err != nil || !reflect.DeepEqual(v.WriteTables, []string{"audit.events", "public.scores"}) {
		t.Fatalf("tables: %+v %v", v, err)
	}
	// Upserts: some of them; a write table dropped that is still upserted
	// into is refused; dropping both is fine.
	upserts := []string{"public.scores"}
	if v, err = s.Update(ctx, "alice", v.ID, Patch{UpsertTables: &upserts}); err != nil || !reflect.DeepEqual(v.UpsertTables, upserts) {
		t.Fatalf("upserts: %+v %v", v, err)
	}
	if got, _ := s.Get(ctx, "alice", v.ID); !reflect.DeepEqual(got.UpsertTables, upserts) {
		t.Fatalf("upserts stored: %+v", got)
	}
	onlyAudit := []string{"audit.events"}
	if _, err := s.Update(ctx, "alice", v.ID, Patch{WriteTables: &onlyAudit}); !isInvalid(err) || !strings.Contains(err.Error(), "isn't in write_tables") {
		t.Fatalf("a write table dropped, still upserted into: %v", err)
	}
	none := []string{}
	if v, err = s.Update(ctx, "alice", v.ID, Patch{WriteTables: &onlyAudit, UpsertTables: &none}); err != nil || len(v.UpsertTables) != 0 {
		t.Fatalf("both: %+v %v", v, err)
	}
	if v, err = s.Update(ctx, "alice", v.ID, Patch{WriteTables: &tables, UpsertTables: &upserts}); err != nil {
		t.Fatal(err)
	}
	read := AccessRead
	if v, err = s.Update(ctx, "alice", v.ID, Patch{Access: &read}); err != nil || v.Access != AccessRead || len(v.WriteTables) != 0 || len(v.UpsertTables) != 0 {
		t.Fatalf("read: %+v %v", v, err)
	}
	rw := AccessReadWrite
	if _, err := s.Update(ctx, "alice", v.ID, Patch{Access: &rw}); !isInvalid(err) {
		t.Fatalf("read_write without tables: %v", err)
	}
	// Refused on create: an http connection, a bad name.
	if _, err := s.Create(ctx, "alice", Input{Name: "api", Type: TypeHTTP, Settings: map[string]any{"url": "https://api.example.com"},
		Secret: SecretInput{None: true}, Writes: Writes{Access: AccessReadWrite}}); !isInvalid(err) {
		t.Fatalf("http: %v", err)
	}
	bad := pg("bad", "pg.internal")
	bad.Writes = Writes{Access: AccessReadWrite, Tables: []string{"public.scores; drop table x"}}
	if _, err := s.Create(ctx, "alice", bad); !isInvalid(err) {
		t.Fatalf("bad table: %v", err)
	}
	// Object storage: a prefix.
	lake, err := s.Create(ctx, "alice", Input{Name: "lake", Type: TypeS3, Settings: map[string]any{
		"endpoint": "minio.internal:9000", "bucket": "data", "access_key_id": "AK"},
		Secret: SecretInput{Value: ptr("x")}, Writes: Writes{Access: AccessReadWrite, Prefix: "exports"}})
	if err != nil || lake.WritePrefix != "exports/" {
		t.Fatalf("s3: %+v %v", lake, err)
	}
}

// fakeAudit keeps the audit rows written.
type fakeAudit struct {
	mu   sync.Mutex
	rows []store.AuditEvent
}

func (f *fakeAudit) InsertAudit(_ context.Context, e store.AuditEvent) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows = append(f.rows, e)
	return nil
}
func (f *fakeAudit) ListAudit(context.Context, store.AuditFilter, string, int) ([]store.AuditEvent, string, error) {
	return nil, "", nil
}
func (f *fakeAudit) DeleteAuditBefore(context.Context, time.Time) (int64, error) { return 0, nil }

func sign(key []byte, payload string) string {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(payload))
	return "fetcher: write " + hex.EncodeToString(h.Sum(nil)) + " " + payload
}

func TestFetcherWrites(t *testing.T) {
	ctx := context.Background()
	s, db, _ := newService(t)
	s.d.Fetcher = FetcherSettings{Image: "fetcher:1", GatewayAddress: "nbsandbox-gateway:3128", GatewayContainer: "nbsandbox-gateway", GatewayKey: gwKey}
	s.d.Writes = WritesSettings{Enabled: true, MaxBytes: 1 << 20}
	now := time.Now()
	if err := db.CreateSpace(ctx, store.Space{ID: "s1", Owner: "alice", Name: "s1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	for who, role := range map[string]string{"bob": store.RoleRead, "carol": store.RoleWrite} {
		if err := db.PutSpaceMember(ctx, "s1", store.Member{Principal: who, Role: role, GrantedBy: "alice", GrantedAt: now}); err != nil {
			t.Fatal(err)
		}
	}
	in := pg("crm", "pg.internal")
	in.Writes = Writes{Access: AccessReadWrite, Tables: []string{"public.events", "public.scores"}, Upserts: []string{"public.scores"}}
	crm, err := s.Create(ctx, "alice", in)
	if err != nil {
		t.Fatal(err)
	}
	ro, _ := s.Create(ctx, "alice", pg("ro", "pg.internal"))
	lake, err := s.Create(ctx, "alice", Input{Name: "lake", Type: TypeS3, Settings: map[string]any{
		"endpoint": "minio.internal:9000", "bucket": "data", "access_key_id": "AK"},
		Secret: SecretInput{Value: ptr("x")}, Writes: Writes{Access: AccessReadWrite, Prefix: "exports/"}})
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]string{"crm": crm.ID, "ro": ro.ID, "lake": lake.ID}
	// The connections are alice's, so her runs' fetchers; the role check
	// for other callers is writeDenied, below.
	config := func(scope Scope) (fetcherConfig, func(string)) {
		t.Helper()
		f, err := s.Fetcher(ctx, "run1", "alice", names, now.Add(time.Hour), scope)
		if err != nil {
			t.Fatal(err)
		}
		var cfg fetcherConfig
		if err := json.Unmarshal(f.Config, &cfg); err != nil {
			t.Fatal(err)
		}
		return cfg, f.Records
	}
	writeOf := func(cfg fetcherConfig) map[string]*fetcherWrite {
		out := map[string]*fetcherWrite{}
		for _, src := range cfg.Sources {
			out[src.Name] = src.Write
		}
		return out
	}

	// The owner in her space: the targets, a key and the cap.
	cfg, rec := config(Scope{SpaceID: "s1"})
	w := writeOf(cfg)
	if w["crm"] == nil || !reflect.DeepEqual(w["crm"].Tables, []string{"public.events", "public.scores"}) ||
		!reflect.DeepEqual(w["crm"].Upserts, []string{"public.scores"}) || w["crm"].Refused != "" ||
		w["lake"] == nil || w["lake"].Prefix != "exports/" || w["ro"] != nil {
		t.Fatalf("writes: %+v", w)
	}
	if cfg.Writes == nil || len(cfg.Writes.Key) != 64 || cfg.Writes.MaxBytes != 1<<20 || rec == nil {
		t.Fatalf("record key and cap: %+v", cfg.Writes)
	}
	// A key per fetcher.
	if cfg2, _ := config(Scope{SpaceID: "s1"}); cfg2.Writes.Key == cfg.Writes.Key {
		t.Fatal("the same record key twice")
	}

	// Refused: a read member, a read-only session, writes off, no space.
	if d, _ := s.writeDenied(ctx, "bob", Scope{SpaceID: "s1"}); !strings.Contains(d, "you have read access to this space: writing needs write") {
		t.Fatalf("read member: %q", d)
	}
	if d, _ := s.writeDenied(ctx, "carol", Scope{SpaceID: "s1"}); d != "" {
		t.Fatalf("write member: %q", d)
	}
	if d, _ := s.writeDenied(ctx, "dave", Scope{SpaceID: "s1"}); !strings.Contains(d, "no role") {
		t.Fatalf("no role: %q", d)
	}
	cfg, _ = config(Scope{SpaceID: "s1", Session: true, ReadOnly: "a read-only session can't write"})
	if w := writeOf(cfg); w["crm"] == nil || w["crm"].Refused != "a read-only session can't write" || w["crm"].Tables != nil || w["crm"].Upserts != nil ||
		w["lake"].Refused == "" || w["lake"].Prefix != "" {
		t.Fatalf("read-only session: %+v", w)
	}
	cfg, _ = config(Scope{})
	if w := writeOf(cfg); w["crm"].Refused == "" {
		t.Fatalf("no space: %+v", w)
	}
	s.d.Writes.Enabled = false
	cfg, _ = config(Scope{SpaceID: "s1"})
	if w := writeOf(cfg); !strings.Contains(w["crm"].Refused, "connections.writes.enabled") {
		t.Fatalf("writes off: %+v", w)
	}
	s.d.Writes.Enabled = true

	// Records: signed with the run's key, they go to the run's writes and
	// the audit log; forged or unsigned ones are dropped.
	if err := db.InsertRun(ctx, store.NewRun{ID: "run1", SpaceID: "s1", Owner: "alice", Notebook: "a.ipynb", ParametersJSON: "{}", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	fa := &fakeAudit{}
	s.SetAudit(audit.New(audit.Config{Enabled: true}, fa, nil, nil))
	cfg, rec = config(Scope{SpaceID: "s1"})
	key, _ := hex.DecodeString(cfg.Writes.Key) // as the fetcher reads it
	ok := `{"name":"crm","type":"postgresql","op":"append","target":"public.scores","rows":3,"bytes":120,"outcome":"ok"}`
	refused := `{"name":"crm","type":"postgresql","op":"append","target":"public.payroll","outcome":"refused","reason":"not listed"}`
	failed := `{"name":"lake","type":"s3","op":"write_file","target":"exports/a.parquet","outcome":"failed","reason":"upload"}`
	keyed := `{"name":"crm","type":"postgresql","op":"append","target":"public.scores","key":["id"],"rows":3,"inserted":1,` +
		`"updated":0,"skipped":2,"bytes":120,"outcome":"ok"}`
	upsert := `{"name":"crm","type":"mysql","op":"upsert","target":"crm.scores","key":["id","day"],"rows":3,"inserted":null,` +
		`"updated":null,"skipped":0,"bytes":120,"outcome":"ok"}`
	upsertRefused := `{"name":"crm","type":"postgresql","op":"upsert","target":"public.events","key":["id"],"outcome":"refused",` +
		`"reason":"public.events isn't one of the tables this connection may upsert into"}`
	rec(sign(key, ok))
	rec(sign(key, refused))
	rec(sign(key, failed))
	rec(sign(key, keyed))
	rec(sign(key, upsert))
	rec(sign(key, upsertRefused))
	rec(sign([]byte("another key"), strings.Replace(ok, "public.scores", "public.payroll", 1))) // forged
	rec("fetcher: write " + ok)                                                                 // unsigned
	rec(sign(key, ok)[:len(sign(key, ok))-2] + "9}")                                            // changed after signing
	ws, err := db.RunWrites(ctx, "run1")
	if err != nil || len(ws) != 3 || ws[0].Name != "crm" || ws[0].Op != "append" || ws[0].Target != "public.scores" || ws[0].Rows != 3 || ws[0].Bytes != 120 {
		t.Fatalf("run writes: %+v %v", ws, err)
	}
	if k := ws[1]; !reflect.DeepEqual(k.Key, []string{"id"}) || *k.Inserted != 1 || *k.Updated != 0 || *k.Skipped != 2 {
		t.Fatalf("a keyed append: %+v", k)
	}
	if u := ws[2]; u.Op != "upsert" || !reflect.DeepEqual(u.Key, []string{"id", "day"}) || u.Inserted != nil || u.Updated != nil || *u.Skipped != 0 {
		t.Fatalf("an upsert: %+v", u)
	}
	fa.mu.Lock()
	rows := fa.rows
	fa.mu.Unlock()
	if len(rows) != 6 {
		t.Fatalf("audit rows: %+v", rows)
	}
	for i, want := range []int{200, 403, 502, 200, 200, 403} {
		r := rows[i]
		if r.Action != ActionWrite || r.Status != want || r.Actor != "alice" || r.SpaceID != "s1" || r.Target != "run1" || r.Via != "fetcher" {
			t.Fatalf("audit row %d: %+v", i, r)
		}
	}
	if !strings.Contains(rows[1].Detail, "refused: not listed") || !strings.Contains(rows[0].Detail, "3 rows") {
		t.Fatalf("details: %q %q", rows[0].Detail, rows[1].Detail)
	}
	for i, want := range map[int]string{
		0: "append crm public.scores: 3 rows, 120 bytes",
		3: "append (key id) crm public.scores: 3 rows (1 inserted, 0 updated, 2 skipped), 120 bytes",
		4: "upsert (key id, day) crm crm.scores: 3 rows (0 skipped), 120 bytes",
		5: "upsert (key id) crm public.events refused: public.events isn't one",
	} {
		if !strings.Contains(rows[i].Detail, want) {
			t.Errorf("detail %d: %q, want %q", i, rows[i].Detail, want)
		}
	}

	// A session's writes go to the audit log only.
	scfg, srec := config(Scope{SpaceID: "s1", Session: true})
	skey, _ := hex.DecodeString(scfg.Writes.Key)
	srec(sign(skey, ok))
	if ws, _ := db.RunWrites(ctx, "run1"); len(ws) != 3 {
		t.Fatalf("a session's write on a run: %+v", ws)
	}
	fa.mu.Lock()
	defer fa.mu.Unlock()
	if len(fa.rows) != 7 {
		t.Fatalf("a session's write not audited: %+v", fa.rows)
	}
}

func TestParseRecord(t *testing.T) {
	key := []byte("k")
	p := `{"name":"crm","op":"append","outcome":"ok"}`
	if r, err := parseRecord(key, sign(key, p)); err != nil || r.Name != "crm" {
		t.Fatalf("good: %+v %v", r, err)
	}
	for _, line := range []string{
		"fetcher: serving",
		"fetcher: write nosig",
		"fetcher: write zz " + p,
		sign([]byte("other"), p),
		strings.Replace(sign(key, p), `"crm"`, `"crn"`, 1),
		sign(key, "not json"),
	} {
		if _, err := parseRecord(key, line); err == nil {
			t.Errorf("accepted %q", line)
		}
	}
}
