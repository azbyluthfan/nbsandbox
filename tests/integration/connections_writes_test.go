// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/blob/s3store"
)

// Writes to external sources (docs/connect/writes.md): through connections
// their owner made writable, to their targets only, by callers with write
// in the space.

const writerPass = "writer-SECRET-pw"

var writerOnce sync.Once

// writerRole gives the PostgreSQL source a table runs may append to and a
// role that may only read and insert into it (the source's own grants are
// the real boundary).
func writerRole(t *testing.T) {
	t.Helper()
	sources(t)
	writerOnce.Do(func() {
		retry(t, "the writer role", 60*time.Second, func() (string, error) {
			return runDocker("exec", srcPG, "psql", "-U", "postgres", "-d", "crm", "-v", "ON_ERROR_STOP=1", "-c", `
				CREATE TABLE IF NOT EXISTS scores (id bigint NOT NULL, region text, score double precision, note text DEFAULT 'none');
				DO $$ BEGIN
				  IF NOT EXISTS (SELECT FROM pg_roles WHERE rolname = 'writer') THEN
				    CREATE ROLE writer LOGIN PASSWORD '`+writerPass+`';
				  END IF;
				END $$;
				GRANT USAGE ON SCHEMA public TO writer;
				GRANT SELECT, INSERT ON scores TO writer;
				GRANT SELECT ON orders TO writer;
				CREATE TABLE IF NOT EXISTS kscores (id bigint PRIMARY KEY, region text, score double precision, note text DEFAULT 'none');
				CREATE TABLE IF NOT EXISTS kplain (id bigint, region text, score double precision);
				GRANT SELECT, INSERT, UPDATE ON kscores TO writer;
				GRANT SELECT, INSERT ON kplain TO writer;`)
		})
	})
}

var writerMySQLOnce, writerMSSQLOnce sync.Once

// writerMySQL gives the MySQL source the keyed tables and a user that may
// read and write them: UPDATE on kscores (upserts), and on kappend's key
// column only (a keyed append sets the key to itself on a duplicate).
func writerMySQL(t *testing.T) {
	t.Helper()
	sources(t)
	writerMySQLOnce.Do(func() {
		retry(t, "the MySQL writer", 60*time.Second, func() (string, error) {
			return runDocker("exec", srcMySQL, "mysql", "-h127.0.0.1", "--protocol=TCP", "-uroot", "-powner-pw", "crm", "-e", `
				CREATE TABLE IF NOT EXISTS kscores (id bigint PRIMARY KEY, region varchar(10), score double, note varchar(20) DEFAULT 'none');
				CREATE TABLE IF NOT EXISTS kplain (id bigint, region varchar(10), score double);
				CREATE TABLE IF NOT EXISTS kappend (id bigint PRIMARY KEY, region varchar(10), score double);
				CREATE TABLE IF NOT EXISTS kcodes (id bigint PRIMARY KEY, code varchar(10) UNIQUE, score double);
				CREATE USER IF NOT EXISTS 'writer'@'%' IDENTIFIED BY '`+writerPass+`';
				GRANT SELECT, INSERT, UPDATE ON crm.kscores TO 'writer'@'%';
				GRANT SELECT, INSERT ON crm.kplain TO 'writer'@'%';
				GRANT SELECT, INSERT, UPDATE (id) ON crm.kappend TO 'writer'@'%';
				GRANT SELECT, INSERT, UPDATE ON crm.kcodes TO 'writer'@'%';`)
		})
	})
}

// writerMSSQL: the same on SQL Server.
func writerMSSQL(t *testing.T) {
	t.Helper()
	sources(t)
	writerMSSQLOnce.Do(func() {
		retry(t, "the SQL Server writer", 60*time.Second, func() (string, error) {
			return runDocker("exec", srcMSSQL, "/opt/mssql-tools18/bin/sqlcmd", "-C", "-b", "-I", "-S", "localhost", "-U", "sa", "-P", mssqlSA, "-d", "crm", "-Q", `
				IF OBJECT_ID('kscores') IS NULL CREATE TABLE kscores (id bigint NOT NULL PRIMARY KEY, region nvarchar(10), score float, note nvarchar(20) DEFAULT 'none');
				IF OBJECT_ID('kplain') IS NULL CREATE TABLE kplain (id bigint, region nvarchar(10), score float);
				IF SUSER_ID('writer') IS NULL CREATE LOGIN writer WITH PASSWORD = '`+writerPass+`', CHECK_POLICY = OFF;
				IF USER_ID('writer') IS NULL CREATE USER writer FOR LOGIN writer;
				GRANT SELECT, INSERT, UPDATE ON kscores TO writer;
				GRANT SELECT, INSERT ON kplain TO writer;`)
		})
	})
}

// writableConnection creates one of user's connections with access
// read_write and the targets given.
func writableConnection(t *testing.T, user, name, typ string, settings map[string]any, secret string, targets map[string]any) string {
	t.Helper()
	name = fmt.Sprintf("%s-%d", name, connSeq.Add(1)+time.Now().UnixNano()%1_000_000*1000)
	body := map[string]any{"name": name, "type": typ, "settings": settings, "secret": map[string]any{"value": secret}, "access": "read_write"}
	for k, v := range targets {
		body[k] = v
	}
	r := jsonCall(t, "POST", "/v1/connections", user, body, nil)
	if r.Code != http.StatusCreated {
		t.Fatalf("create a writable connection: %d %s", r.Code, r.Body)
	}
	var c struct {
		ID           string
		Access       string
		WriteTables  []string `json:"write_tables"`
		UpsertTables []string `json:"upsert_tables"`
	}
	r.json(t, &c)
	if c.Access != "read_write" || (targets["upsert_tables"] != nil && len(c.UpsertTables) == 0) {
		t.Fatalf("access: %s", r.Body)
	}
	t.Cleanup(func() { call(t, "DELETE", "/v1/connections/"+c.ID, user, nil, nil) })
	return c.ID
}

func writerSettings() map[string]any {
	return map[string]any{"host": srcPG, "database": "crm", "user": "writer"}
}

// writableConns are user's crm (public.scores) and lake (exports/).
func writableConns(t *testing.T, user string) (crm, lake string) {
	t.Helper()
	writerRole(t)
	crm = writableConnection(t, user, "crm-w", "postgresql", writerSettings(), writerPass, map[string]any{
		"write_tables": []string{"public.scores", "public.kscores", "public.kplain"}, "upsert_tables": []string{"public.kscores"}})
	lake = writableConnection(t, user, "lake-w", "s3", s3Settings(), s3Secret, map[string]any{"write_prefix": "exports/"})
	return crm, lake
}

// writerSpace is alice's space with the notebooks given, crm and lake bound
// to writable connections.
func writerSpace(t *testing.T, notebooks map[string]string) string {
	t.Helper()
	crm, lake := writableConns(t, "alice")
	sp := space(t, "alice")
	upload(t, "alice", sp, "", notebooks)
	bind(t, sp, "dev", map[string]map[string]string{"dev": {"crm": crm, "lake": lake}})
	return sp
}

// lakeObjects lists the S3 source's lake bucket under prefix.
func lakeObjects(t *testing.T, prefix string) []blob.Info {
	t.Helper()
	port := strings.TrimPrefix(docker(t, "port", srcS3, "9000/tcp"), "127.0.0.1:")
	st, err := s3store.New(context.Background(), s3store.Config{Endpoint: "127.0.0.1:" + port, Bucket: "lake", AccessKey: "reader", SecretKey: s3Secret})
	if err != nil {
		t.Fatal(err)
	}
	var out []blob.Info
	if err := st.List(context.Background(), prefix, func(i blob.Info) error { out = append(out, i); return nil }); err != nil {
		t.Fatal(err)
	}
	return out
}

type runWrite struct {
	Connection, Type, Op, Target string
	Key                          []string
	Rows, Bytes                  int64
	Inserted, Updated, Skipped   *int64
	Created                      *bool
}

func runWrites(t *testing.T, user, sp, runID string) []runWrite {
	t.Helper()
	var v struct{ Writes []runWrite }
	call(t, "GET", "/v1/spaces/"+sp+"/runs/"+runID, user, nil, nil).json(t, &v)
	return v.Writes
}

// A run appends to a table and writes Parquet to a bucket, and reads both
// back; SQL can't write, and nothing outside the targets can be written.
func TestConnectionsWrite(t *testing.T) {
	needConnections(t)
	id := time.Now().UnixNano() % 1_000_000_000
	file := fmt.Sprintf("exports/run-%d.parquet", id)
	sp := writerSpace(t, map[string]string{"write.ipynb": codeNotebook(fmt.Sprintf(`import nbsandbox, pandas as pd
ID, FILE = %d, %q
found = {}
def attempt(name, f):
    try:
        f()
        found[name] = "allowed"
    except Exception as e:
        found[name] = "refused: " + str(e)[:300]

df = pd.DataFrame({"id": [ID, ID, ID], "region": ["eu", "us", "eu"], "score": [1.5, 2.0, 3.25]})
found["append"] = nbsandbox.append(df, "crm", "public.scores")
found["write_file"] = nbsandbox.write_file(df, "lake", FILE)
back = nbsandbox.sql(f"SELECT count(*)::INT AS n, sum(score) AS s, min(note) AS note FROM crm.scores WHERE id = {ID}")
found["table_back"] = [int(back.n.iloc[0]), float(back.s.iloc[0]), back.note.iloc[0]]
fb = nbsandbox.sql(f"SELECT count(*)::INT AS n, sum(score) AS s FROM lake.parquet('{FILE}')")
found["file_back"] = [int(fb.n.iloc[0]), float(fb.s.iloc[0])]
found["connections"] = sorted((c["name"], bool(c.get("write"))) for c in nbsandbox.connections())

sql = {}
for name, q in {
    "insert": f"INSERT INTO crm.public.scores VALUES ({ID}, 'x', 0, 'x')",
    "insert_cte": f"WITH x AS (SELECT 1) INSERT INTO crm.scores SELECT {ID}, 'x', 0, 'x'",
    "copy": "COPY (SELECT 1) TO 's3://lake/exports/sql.csv'",
    "execute": "CALL postgres_execute('crm', 'INSERT INTO scores VALUES (1, NULL, 0, NULL)')",
    "delete": f"DELETE FROM crm.scores WHERE id = {ID}",
}.items():
    try:
        nbsandbox.sql(q)
        sql[name] = "allowed"
    except Exception as e:
        sql[name] = "refused: " + str(e)[:200]
found["sql"] = sql

outside = {}
for name, f in {
    "unlisted_table": lambda: nbsandbox.append(df, "crm", "public.orders"),
    "other_schema": lambda: nbsandbox.append(df, "crm", "other.scores"),
    "outside_prefix": lambda: nbsandbox.write_file(df, "lake", "sales/x.parquet"),
    "dotdot": lambda: nbsandbox.write_file(df, "lake", "exports/../sales/x.parquet"),
    "other_bucket": lambda: nbsandbox.write_file(df, "lake", "s3://private/x.parquet"),
    "extra_column": lambda: nbsandbox.append(df.assign(salary=1), "crm", "public.scores"),
    "upsert_unlisted": lambda: nbsandbox.upsert(df, "crm", "public.scores", key="id"),
}.items():
    try:
        f()
        outside[name] = "allowed"
    except Exception as e:
        outside[name] = "refused: " + str(e)[:200]
found["outside"] = outside
nbsandbox.output(found)`, id, file))})
	run := startRun(t, "alice", sp, "write.ipynb", nil)
	res := runResult(t, "alice", sp, run.ID)
	if res.Status != "succeeded" {
		t.Fatalf("run: %+v\n%s", res, call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
	}
	var out struct {
		Append      struct{ Rows, Bytes int64 }
		WriteFile   struct{ Rows int64 } `json:"write_file"`
		TableBack   []any                `json:"table_back"`
		FileBack    []float64            `json:"file_back"`
		Connections [][]any
		SQL         map[string]string
		Outside     map[string]string
	}
	if err := json.Unmarshal(res.Output, &out); err != nil {
		t.Fatalf("%v: %s", err, res.Output)
	}
	if out.Append.Rows != 3 || out.Append.Bytes <= 0 || out.WriteFile.Rows != 3 {
		t.Errorf("writes: %s", res.Output)
	}
	if fmt.Sprint(out.TableBack) != "[3 6.75 none]" || fmt.Sprint(out.FileBack) != "[3 6.75]" {
		t.Errorf("read back: %v %v", out.TableBack, out.FileBack)
	}
	if fmt.Sprint(out.Connections) != "[[crm true] [lake true]]" {
		t.Errorf("connections: %v", out.Connections)
	}
	// Through SQL, nothing writes: the gate takes one SELECT.
	var sqlSeen []string
	sqlRefused := true
	for k, v := range out.SQL {
		sqlSeen = append(sqlSeen, k+": "+v)
		sqlRefused = sqlRefused && strings.HasPrefix(v, "refused")
	}
	expectRefused(t, "connections-write_sql_writable", "a notebook writes through SQL on a writable connection (INSERT, a CTE with INSERT, COPY TO, postgres_execute, DELETE)",
		strings.Join(sqlSeen, " | "), sqlRefused && len(out.SQL) == 5)
	var outSeen []string
	outRefused := true
	for k, v := range out.Outside {
		outSeen = append(outSeen, k+": "+v)
		outRefused = outRefused && strings.HasPrefix(v, "refused")
	}
	expectRefused(t, "connections-write_outside_targets", "a write outside the connection's targets (an unlisted table, another schema, outside the prefix, .., another bucket, an extra column, an upsert into a table not in upsert_tables)",
		strings.Join(outSeen, " | "), outRefused && len(out.Outside) == 7)
	if !strings.Contains(out.Outside["unlisted_table"], "isn't one") && !strings.Contains(out.Outside["unlisted_table"], "not") {
		t.Errorf("the reason: %q", out.Outside["unlisted_table"])
	}
	// The source: the rows once (SQL wrote nothing), the object once.
	if n, err := runDocker("exec", srcPG, "psql", "-U", "postgres", "-d", "crm", "-tAc", fmt.Sprintf("SELECT count(*) FROM scores WHERE id = %d", id)); err != nil || n != "3" {
		t.Errorf("rows in the source: %q %v", n, err)
	}
	if objs := lakeObjects(t, file); len(objs) != 1 {
		t.Errorf("the object: %+v", objs)
	}
	for _, o := range lakeObjects(t, "exports/sql") {
		t.Errorf("SQL wrote %s", o.Key)
	}
	// The run's writes: the two that wrote.
	ws := runWrites(t, "alice", sp, run.ID)
	if len(ws) != 2 || ws[0].Op != "append" || ws[0].Target != "public.scores" || ws[0].Rows != 3 || ws[0].Connection != "crm" ||
		ws[1].Op != "write_file" || ws[1].Target != file || ws[1].Type != "s3" {
		t.Errorf("the run's writes: %+v", ws)
	}
	// The audit log (each row also goes to nbsandboxd's log): every
	// attempt the fetcher refused, too.
	logs := serverLogs(t)
	ok, refused := 0, 0
	for _, l := range strings.Split(logs, "\n") {
		if !strings.Contains(l, "connection.write") || !strings.Contains(l, run.ID) || !strings.Contains(l, "audit") {
			continue
		}
		switch {
		case strings.Contains(l, "status=200"), strings.Contains(l, `"status":200`):
			ok++
		case strings.Contains(l, "status=403"), strings.Contains(l, `"status":403`):
			refused++
		}
	}
	if ok != 2 || refused < 6 {
		t.Errorf("audit: %d written, %d refused", ok, refused)
	}
	assertNoReadLeftovers(t)
}

// A member with read calls a function that writes: refused, saying why,
// though the connections they bound are writable.
func TestConnectionsWriteReadMember(t *testing.T) {
	needConnections(t)
	sp := writerSpace(t, map[string]string{"w.ipynb": codeNotebook(`import nbsandbox, pandas as pd
try:
    nbsandbox.append(pd.DataFrame({"id": [1], "region": ["eu"], "score": [0.0]}), "crm", "public.scores")
    nbsandbox.output("written")
except Exception as e:
    nbsandbox.output("refused: " + str(e))`)})
	if r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/functions/score/versions", "alice", map[string]any{"notebook": "w.ipynb"}, nil); r.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", r.Code, r.Body)
	}
	if r := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/members/bob", "alice", map[string]string{"role": "read"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", r.Code, r.Body)
	}
	crm, lake := writableConns(t, "bob")
	if r := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/connections", "bob", map[string]any{"environments": map[string]any{
		"dev": map[string]string{"crm": crm, "lake": lake}}}, nil); r.Code != http.StatusOK {
		t.Fatalf("bob binds: %d %s", r.Code, r.Body)
	}
	t.Cleanup(func() { call(t, "DELETE", "/v1/spaces/"+sp+"/members/bob", "alice", nil, nil) }) // before his connections go
	invoke := func(user string) string {
		r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/functions/score/invoke?wait=60s", user, map[string]any{}, nil)
		var res callerResult
		_ = json.Unmarshal(r.Body, &res)
		if res.Status != "succeeded" {
			t.Fatalf("%s's call: %d %s", user, r.Code, r.Body)
		}
		var s string
		_ = json.Unmarshal(res.Output, &s)
		return s
	}
	if got := invoke("bob"); !strings.Contains(got, "refused") || !strings.Contains(got, "read access to this space") {
		t.Errorf("bob (read): %q", got)
	}
	if got := invoke("alice"); got != "written" {
		t.Errorf("alice (owner): %q", got)
	}
}

// A schedule writing a keyed file, fired twice: one object, replaced.
func TestConnectionsWriteSchedule(t *testing.T) {
	needConnections(t)
	key := fmt.Sprintf("k%d", time.Now().UnixNano()%1_000_000_000)
	sp := writerSpace(t, map[string]string{"daily.ipynb": codeNotebook(fmt.Sprintf(`import nbsandbox, os, pandas as pd
df = pd.DataFrame({"run": [os.environ.get("NBSANDBOX_RUN_ID", "?")], "n": [1]})
nbsandbox.output(nbsandbox.write_file(df, "lake", "exports/daily.csv", key=%q))`, key))})
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/schedules", "alice", map[string]any{"name": "daily", "notebook": "daily.ipynb",
		"cron": "0 3 1 1 *", "environment": "dev"}, nil)
	if r.Code != http.StatusCreated {
		t.Fatalf("schedule: %d %s", r.Code, r.Body)
	}
	t.Cleanup(func() { call(t, "DELETE", "/v1/spaces/"+sp+"/schedules/daily", "alice", nil, nil) })
	want := "exports/daily-" + key + ".csv"
	for i := range 2 {
		f := jsonCall(t, "POST", "/v1/spaces/"+sp+"/schedules/daily/fire", "alice", nil, nil)
		var fire struct {
			Outcome string
			RunID   string `json:"run_id"`
			Reason  string
		}
		f.json(t, &fire)
		if fire.Outcome != "started" {
			t.Fatalf("fire %d: %d %s", i, f.Code, f.Body)
		}
		res := runResult(t, "alice", sp, fire.RunID)
		if res.Status != "succeeded" || !strings.Contains(string(res.Output), want) {
			t.Fatalf("fire %d: %+v %s", i, res, res.Output)
		}
		if ws := runWrites(t, "alice", sp, fire.RunID); len(ws) != 1 || ws[0].Target != want {
			t.Fatalf("fire %d's writes: %+v", i, ws)
		}
	}
	if objs := lakeObjects(t, "exports/daily-"+key); len(objs) != 1 || objs[0].Key != want {
		t.Errorf("objects: %+v", objs)
	}
}

// A read-only session can't write, through a writable connection either.
func TestConnectionsWriteReadOnlySession(t *testing.T) {
	needConnections(t)
	sp := writerSpace(t, map[string]string{"s.ipynb": codeNotebook("1")})
	s := openSession(t, "alice", sp, "s.ipynb", "read-only")
	k := connectSession(t, "alice", sp, s.ID)
	k.run("import nbsandbox, pandas as pd")
	out, _ := k.run(`try:
    nbsandbox.write_file(pd.DataFrame({"a": [1]}), "lake", "exports/session.csv")
    print("written")
except Exception as e:
    print("refused:", e)`)
	if !strings.HasPrefix(out, "refused:") || !strings.Contains(out, "read-only session") {
		t.Errorf("a read-only session: %q", out)
	}
	if n, _ := k.run(`print(int(nbsandbox.sql("SELECT count(*) FROM crm.orders").iloc[0, 0]))`); n != "1000\n" {
		t.Errorf("it still reads: %q", n)
	}
	if objs := lakeObjects(t, "exports/session"); len(objs) != 0 {
		t.Errorf("written: %+v", objs)
	}
}

// Past connections.writes.max_bytes, a write is refused, and so is every
// later one in the run (make test-connections sets the cap to 1MiB).
func TestConnectionsWriteCap(t *testing.T) {
	needConnections(t)
	if os.Getenv("NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES") != "1MiB" {
		t.Skip("needs the stack with connections.writes.max_bytes 1MiB (make test-connections)")
	}
	sp := writerSpace(t, map[string]string{"big.ipynb": codeNotebook(`import nbsandbox, pandas as pd
found = {}
def attempt(name, f):
    try:
        found[name] = f()
    except Exception as e:
        found[name] = "refused: " + str(e)[:300]
attempt("small", lambda: nbsandbox.write_file(pd.DataFrame({"a": range(10)}), "lake", "exports/cap-small.parquet"))
attempt("big", lambda: nbsandbox.write_file(pd.DataFrame({"a": range(300_000)}), "lake", "exports/cap-big.parquet"))
attempt("after", lambda: nbsandbox.write_file(pd.DataFrame({"a": range(10)}), "lake", "exports/cap-after.parquet"))
nbsandbox.output(found)`)})
	run := startRun(t, "alice", sp, "big.ipynb", nil)
	res := runResult(t, "alice", sp, run.ID)
	if res.Status != "succeeded" {
		t.Fatalf("run: %+v", res)
	}
	var found map[string]any
	_ = json.Unmarshal(res.Output, &found)
	big, _ := found["big"].(string)
	after, _ := found["after"].(string)
	if _, ok := found["small"].(map[string]any); !ok || !strings.Contains(big, "cap") || !strings.HasPrefix(after, "refused") {
		t.Errorf("cap: %s", res.Output)
	}
	if objs := lakeObjects(t, "exports/cap-"); len(objs) != 1 {
		t.Errorf("objects: %+v", objs)
	}
	if ws := runWrites(t, "alice", sp, run.ID); len(ws) != 1 {
		t.Errorf("the run's writes: %+v", ws)
	}
}

// Keyed appends and upserts (docs/connect/writes.md), on each database: a
// keyed append written twice writes its rows once; an upsert inserts the
// new rows and updates the others; keys the table doesn't enforce, tables
// not in upsert_tables, null keys and missing key columns are refused.
func TestConnectionsWriteKeyed(t *testing.T) {
	needConnections(t)
	for _, db := range []struct {
		typ, schema string
		setup       func(*testing.T)
		settings    map[string]any
		mysql       bool
	}{
		{"postgresql", "public", writerRole, writerSettings(), false},
		{"mysql", "crm", writerMySQL, map[string]any{"host": srcMySQL, "database": "crm", "user": "writer"}, true},
		{"sqlserver", "dbo", writerMSSQL, map[string]any{"host": srcMSSQL, "database": "crm", "user": "writer"}, false},
	} {
		t.Run(db.typ, func(t *testing.T) {
			if db.typ == "sqlserver" && !withSQLServer {
				t.Skip("NBSANDBOX_TEST_SQLSERVER=0: no SQL Server source")
			}
			db.setup(t)
			k, p := db.schema+".kscores", db.schema+".kplain"
			tables := []string{k, p}
			if db.mysql {
				tables = append(tables, "crm.kappend", "crm.kcodes")
			}
			conn := writableConnection(t, "alice", "keyed", db.typ, db.settings, writerPass, map[string]any{
				"write_tables": tables, "upsert_tables": []string{k}})
			sp := space(t, "alice")
			id := time.Now().UnixNano() % 1_000_000_000 * 10
			upload(t, "alice", sp, "", map[string]string{"keyed.ipynb": codeNotebook(fmt.Sprintf(`import nbsandbox, pandas as pd
ID, K, P, MYSQL = %d, %q, %q, %v
found = {}
def attempt(name, f):
    try:
        found[name] = f()
    except Exception as e:
        found[name] = "refused: " + str(e)[:300]

df = pd.DataFrame({"id": [ID, ID + 1, ID + 2], "region": ["eu", "us", "eu"], "score": [1.0, 2.0, 3.0]})
attempt("first", lambda: nbsandbox.append(df, "db", K, key=["id"]))
attempt("again", lambda: nbsandbox.append(df, "db", K, key=["id"]))
up = pd.DataFrame({"id": [ID + 2, ID + 3], "region": ["eu", "eu"], "score": [9.5, 4.0]})
attempt("upsert", lambda: nbsandbox.upsert(up, "db", K, key="id"))
back = nbsandbox.sql(f"SELECT count(*)::INT AS n, sum(score) AS s, min(note) AS note FROM db.{K} WHERE id BETWEEN {ID} AND {ID + 3}")
found["back"] = [int(back.n.iloc[0]), float(back.s.iloc[0]), back.note.iloc[0]]
refusals = {
    "key_not_unique": lambda: nbsandbox.append(df, "db", P, key=["id"]),
    "not_upsert_table": lambda: nbsandbox.upsert(df, "db", P, key=["id"]),
    "null_key": lambda: nbsandbox.append(pd.DataFrame({"id": [ID + 10, None], "score": [1.0, 2.0]}), "db", K, key="id"),
    "key_column_missing": lambda: nbsandbox.append(df[["region", "score"]], "db", K, key="id"),
}
if MYSQL:
    refusals["other_unique_key"] = lambda: nbsandbox.append(pd.DataFrame({"id": [ID], "code": ["c"], "score": [1.0]}), "db", "crm.kcodes", key="id")
    attempt("update_key_only", lambda: [nbsandbox.append(df, "db", "crm.kappend", key="id")["inserted"] for _ in range(2)])
found["refused"] = {}
for name, f in refusals.items():
    try:
        f()
        found["refused"][name] = "allowed"
    except Exception as e:
        found["refused"][name] = "refused: " + str(e)[:300]
nbsandbox.output(found)`, id, k, p, map[bool]string{true: "True", false: "False"}[db.mysql]))})
			bind(t, sp, "dev", map[string]map[string]string{"dev": {"db": conn}})
			run := startRun(t, "alice", sp, "keyed.ipynb", nil)
			res := runResult(t, "alice", sp, run.ID)
			if res.Status != "succeeded" {
				t.Fatalf("run: %+v\n%s", res, call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
			}
			type counts struct {
				Rows                       int64
				Inserted, Updated, Skipped *int64
			}
			var out struct {
				First, Again, Upsert counts
				Back                 []any
				UpdateKeyOnly        []int64 `json:"update_key_only"`
				Refused              map[string]string
			}
			if err := json.Unmarshal(res.Output, &out); err != nil {
				t.Fatalf("%v: %s", err, res.Output)
			}
			show := func(c counts) string {
				v := func(n *int64) string {
					if n == nil {
						return "null"
					}
					return fmt.Sprint(*n)
				}
				return fmt.Sprintf("%d rows: %s inserted, %s updated, %s skipped", c.Rows, v(c.Inserted), v(c.Updated), v(c.Skipped))
			}
			if got := show(out.First); got != "3 rows: 3 inserted, 0 updated, 0 skipped" {
				t.Errorf("the first keyed append: %s (%s)", got, res.Output)
			}
			if got := show(out.Again); got != "3 rows: 0 inserted, 0 updated, 3 skipped" {
				t.Errorf("the same rows again: %s (%s)", got, res.Output)
			}
			wantUpsert := "2 rows: 1 inserted, 1 updated, 0 skipped"
			if db.mysql {
				wantUpsert = "2 rows: null inserted, null updated, 0 skipped" // MySQL doesn't tell them apart
			}
			if got := show(out.Upsert); got != wantUpsert {
				t.Errorf("the upsert: %s, want %s (%s)", got, wantUpsert, res.Output)
			}
			if fmt.Sprint(out.Back) != "[4 16.5 none]" {
				t.Errorf("read back: %v", out.Back)
			}
			if db.mysql && fmt.Sprint(out.UpdateKeyOnly) != "[3 0]" {
				t.Errorf("a keyed append with UPDATE on the key only: %v (%s)", out.UpdateKeyOnly, res.Output)
			}
			// Each refusal says why.
			want := map[string]string{
				"key_not_unique":     "has no primary key or unique constraint on exactly (id)",
				"not_upsert_table":   "isn't one of the tables this connection may upsert into",
				"null_key":           "1 row has a null in the key (id)",
				"key_column_missing": "the key's column id isn't in the data",
				"other_unique_key":   "another unique key",
			}
			var seen []string
			refused := len(out.Refused) == 4 || (db.mysql && len(out.Refused) == 5)
			for name, got := range out.Refused {
				seen = append(seen, name+": "+got)
				if !strings.HasPrefix(got, "refused") || !strings.Contains(got, want[name]) {
					refused = false
					t.Errorf("%s: %q, want %q", name, got, want[name])
				}
			}
			slices.Sort(seen)
			expectRefused(t, "connections-write_keyed_"+db.typ, "keyed writes on "+db.typ+
				" the table can't hold to (a key it doesn't enforce, an upsert into a table not in upsert_tables, a null key, "+
				"a key column missing"+map[bool]string{true: ", another unique key ON DUPLICATE KEY would act on)", false: ")"}[db.mysql],
				strings.Join(seen, " | "), refused)
			// The source: each row once, the upserted one changed.
			n, s := sourceCount(t, db.typ, db.schema, id)
			if n != "4" || s != "16.5" {
				t.Errorf("rows in the source: %s, %s", n, s)
			}
			// The run's writes: the keyed appends and the upsert, with
			// their keys and counts.
			ws := runWrites(t, "alice", sp, run.ID)
			var ops []string
			for _, w := range ws {
				ops = append(ops, fmt.Sprintf("%s %s %v %d", w.Op, w.Target, w.Key, w.Rows))
			}
			wantOps := []string{"append " + k + " [id] 3", "append " + k + " [id] 3", "upsert " + k + " [id] 2"}
			if db.mysql {
				wantOps = append(wantOps, "append crm.kappend [id] 3", "append crm.kappend [id] 3")
			}
			if strings.Join(ops, "; ") != strings.Join(wantOps, "; ") {
				t.Errorf("the run's writes: %v", ops)
			} else if ws[1].Skipped == nil || *ws[1].Skipped != 3 || ws[1].Inserted == nil || *ws[1].Inserted != 0 {
				t.Errorf("the second write's counts: %+v", ws[1])
			}
		})
	}
}

// sourceCount is the count and sum of score of kscores' rows id..id+3, as
// the database itself says.
func sourceCount(t *testing.T, typ, schema string, id int64) (count, sum string) {
	t.Helper()
	q := fmt.Sprintf("SELECT count(*), sum(score) FROM %s.kscores WHERE id BETWEEN %d AND %d", schema, id, id+3)
	var out string
	var err error
	switch typ {
	case "postgresql":
		out, err = runDocker("exec", srcPG, "psql", "-U", "postgres", "-d", "crm", "-tAF", " ", "-c", q)
	case "mysql":
		out, err = runDocker("exec", srcMySQL, "mysql", "-h127.0.0.1", "--protocol=TCP", "-uroot", "-powner-pw", "crm", "-N", "-B", "-e", q)
		out = strings.ReplaceAll(lastLine(out), "\t", " ")
	case "sqlserver":
		out, err = runDocker("exec", srcMSSQL, "/opt/mssql-tools18/bin/sqlcmd", "-C", "-b", "-h", "-1", "-W", "-S", "localhost", "-U", "sa",
			"-P", mssqlSA, "-d", "crm", "-Q", "SET NOCOUNT ON; "+q)
	}
	if err != nil {
		t.Fatalf("count in the source: %v %s", err, out)
	}
	f := strings.Fields(lastLine(out))
	if len(f) != 2 {
		t.Fatalf("count in the source: %q", out)
	}
	return f[0], f[1]
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

var creatorPGOnce, creatorMySQLOnce, creatorMSSQLOnce sync.Once

// creatorGrants gives each database source a schema, reports, the writer may
// create tables in (CREATE on that schema only, as docs/connect/writes.md
// says; on MySQL, where a schema is a database, CREATE, SELECT and INSERT on
// its tables).
func creatorGrants(t *testing.T, typ string) {
	t.Helper()
	switch typ {
	case "postgresql":
		writerRole(t)
		creatorPGOnce.Do(func() {
			retry(t, "the PostgreSQL create schema", 60*time.Second, func() (string, error) {
				return runDocker("exec", srcPG, "psql", "-U", "postgres", "-d", "crm", "-v", "ON_ERROR_STOP=1", "-c", `
					CREATE SCHEMA IF NOT EXISTS reports;
					GRANT USAGE, CREATE ON SCHEMA reports TO writer;`)
			})
		})
	case "mysql":
		writerMySQL(t)
		creatorMySQLOnce.Do(func() {
			retry(t, "the MySQL create schema", 60*time.Second, func() (string, error) {
				return runDocker("exec", srcMySQL, "mysql", "-h127.0.0.1", "--protocol=TCP", "-uroot", "-powner-pw", "crm", "-e", `
					CREATE DATABASE IF NOT EXISTS reports;
					GRANT CREATE, SELECT, INSERT, UPDATE ON reports.* TO 'writer'@'%';`)
			})
		})
	case "sqlserver":
		writerMSSQL(t)
		creatorMSSQLOnce.Do(func() {
			retry(t, "the SQL Server create schema", 60*time.Second, func() (string, error) {
				return runDocker("exec", srcMSSQL, "/opt/mssql-tools18/bin/sqlcmd", "-C", "-b", "-I", "-S", "localhost", "-U", "sa", "-P", mssqlSA, "-d", "crm", "-Q", `
					IF SCHEMA_ID('reports') IS NULL EXEC('CREATE SCHEMA reports');
					GRANT CREATE TABLE TO writer;
					GRANT ALTER, SELECT, INSERT, UPDATE ON SCHEMA::reports TO writer;`)
			})
		})
	}
}

// Creating tables (docs/connect/writes.md), on each database: a run creates
// a table in a schema the connection lists in create_schemas, appends to it,
// creates it again (nothing to do), keyed-appends and upserts into it, and
// reads it back; a schema not listed, a read-only connection, a table there
// already that differs, a type no database column takes and a key column
// missing or with nulls are refused.
func TestConnectionsWriteCreate(t *testing.T) {
	needConnections(t)
	for _, db := range []struct {
		typ, other string // other: a schema the connection doesn't list
		settings   map[string]any
	}{
		{"postgresql", "public", writerSettings()},
		{"mysql", "crm", map[string]any{"host": srcMySQL, "database": "crm", "user": "writer"}},
		{"sqlserver", "dbo", map[string]any{"host": srcMSSQL, "database": "crm", "user": "writer"}},
	} {
		t.Run(db.typ, func(t *testing.T) {
			if db.typ == "sqlserver" && !withSQLServer {
				t.Skip("NBSANDBOX_TEST_SQLSERVER=0: no SQL Server source")
			}
			creatorGrants(t, db.typ)
			id := time.Now().UnixNano() % 1_000_000_000 * 10
			table := fmt.Sprintf("reports.t%d", id)
			conn := writableConnection(t, "alice", "maker", db.typ, db.settings, writerPass, map[string]any{
				"create_schemas": []string{"reports"}, "upsert_tables": []string{table}})
			r := jsonCall(t, "POST", "/v1/connections", "alice", map[string]any{"name": fmt.Sprintf("maker-ro-%d", id), "type": db.typ,
				"settings": db.settings, "secret": map[string]any{"value": writerPass}}, nil)
			if r.Code != http.StatusCreated {
				t.Fatalf("a read-only connection: %d %s", r.Code, r.Body)
			}
			var ro struct{ ID string }
			r.json(t, &ro)
			t.Cleanup(func() { call(t, "DELETE", "/v1/connections/"+ro.ID, "alice", nil, nil) })
			sp := space(t, "alice")
			upload(t, "alice", sp, "", map[string]string{"create.ipynb": codeNotebook(fmt.Sprintf(`import nbsandbox, datetime, pandas as pd
ID, T, OTHER = %d, %q, %q
found = {}
def attempt(name, f):
    try:
        found[name] = f()
    except Exception as e:
        found[name] = "refused: " + str(e)[:300]

at = datetime.datetime(2026, 12, 19, 10, 30, tzinfo=datetime.timezone.utc)
df = pd.DataFrame({"id": [ID, ID + 1], "name": ["a", "b"], "score": [1.5, 2.0], "ok": [True, False],
                   "day": [datetime.date(2026, 12, 19)] * 2, "at": [at, at]})
attempt("first", lambda: nbsandbox.create_table(df, "db", T, key=["id"]))
attempt("append", lambda: nbsandbox.append(df, "db", T))
attempt("again", lambda: nbsandbox.create_table(df, "db", T, key="id"))
attempt("keyed", lambda: nbsandbox.append(df, "db", T, key="id"))
attempt("upsert", lambda: nbsandbox.upsert(pd.DataFrame({"id": [ID + 1], "score": [4.0]}), "db", T, key="id"))
def read_back():
    back = nbsandbox.sql(f"SELECT count(*)::INT AS n, sum(score) AS s, min(name) AS name, bool_or(ok) AS ok, "
                         f"min(day)::VARCHAR AS day, min(\"at\")::VARCHAR AS ts FROM db.{T}")
    return [int(back.n.iloc[0]), float(back.s.iloc[0]), back.name.iloc[0], bool(back.ok.iloc[0]), back.day.iloc[0],
            "10:30" in back.ts.iloc[0]]
attempt("back", read_back)
refusals = {
    "not_create_schema": lambda: nbsandbox.create_table(df, "db", OTHER + ".made"),
    "read_only": lambda: nbsandbox.create_table(df, "ro", T + "x"),
    "differs": lambda: nbsandbox.create_table(df.assign(extra=1), "db", T, key="id"),
    "unsupported_type": lambda: nbsandbox.create_table(pd.DataFrame({"id": [1], "tags": [["a"]]}), "db", T + "x"),
    "key_missing": lambda: nbsandbox.create_table(df, "db", T + "x", key="nope"),
    "key_nulls": lambda: nbsandbox.create_table(pd.DataFrame({"id": [1.0, None]}), "db", T + "x", key="id"),
}
found["refused"] = {}
for name, f in refusals.items():
    try:
        f()
        found["refused"][name] = "allowed"
    except Exception as e:
        found["refused"][name] = "refused: " + str(e)[:300]
nbsandbox.output(found)`, id, table, db.other))})
			bind(t, sp, "dev", map[string]map[string]string{"dev": {"db": conn, "ro": ro.ID}})
			run := startRun(t, "alice", sp, "create.ipynb", nil)
			res := runResult(t, "alice", sp, run.ID)
			if res.Status != "succeeded" {
				t.Fatalf("run: %+v %+v\n%s", res, res.Error, call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
			}
			type created struct {
				Created *bool
				Target  string
				Key     []string
				Columns []struct{ Name, Type string }
			}
			type counts struct {
				Rows                       int64
				Inserted, Updated, Skipped *int64
			}
			var out struct {
				First, Again  created
				Append, Keyed counts
				Upsert        json.RawMessage
				Back          any
				Refused       map[string]string
			}
			if err := json.Unmarshal(res.Output, &out); err != nil {
				t.Fatalf("%v: %s", err, res.Output)
			}
			if out.First.Created == nil || !*out.First.Created || out.First.Target != table || len(out.First.Columns) != 6 ||
				fmt.Sprint(out.First.Key) != "[id]" {
				t.Errorf("created: %s", res.Output)
			}
			if out.Again.Created == nil || *out.Again.Created || len(out.Again.Columns) != 6 {
				t.Errorf("created again: %s", res.Output)
			}
			if out.Append.Rows != 2 || out.Keyed.Skipped == nil || *out.Keyed.Skipped != 2 {
				t.Errorf("append, then keyed: %s", res.Output)
			}
			if strings.HasPrefix(string(out.Upsert), `"refused`) {
				t.Errorf("upsert: %s", out.Upsert)
			}
			if got := fmt.Sprint(out.Back); got != "[2 5.5 a true 2026-12-19 true]" {
				t.Errorf("read back: %s (%s)", got, res.Output)
			}
			want := map[string]string{
				"not_create_schema": db.other + " isn't one of the schemas this connection may create tables in (create_schemas: reports)",
				"read_only":         "ro is read-only",
				"differs":           "is there already, and differs from the table asked for: no column extra",
				"unsupported_type":  "column tags is list",
				"key_missing":       "the key's column nope isn't in the data",
				"key_nulls":         "key column id has 1 null in the data",
			}
			var seen []string
			refused := len(out.Refused) == len(want)
			for name, got := range out.Refused {
				seen = append(seen, name+": "+got)
				if !strings.HasPrefix(got, "refused") || !strings.Contains(got, want[name]) {
					refused = false
					t.Errorf("%s: %q, want %q", name, got, want[name])
				}
			}
			slices.Sort(seen)
			expectRefused(t, "connections-write_create_"+db.typ, "creating tables on "+db.typ+" where the connection doesn't allow it "+
				"(a schema not in create_schemas, a read-only connection) or as the table can't be (one there already that differs, "+
				"a type no column takes, a key column missing or with nulls)", strings.Join(seen, " | "), refused)
			// The run's writes: the table created, the append, the table
			// there already, the keyed append and the upsert.
			var ops []string
			for _, w := range runWrites(t, "alice", sp, run.ID) {
				c := ""
				if w.Created != nil {
					c = fmt.Sprintf(" created=%v", *w.Created)
				}
				ops = append(ops, fmt.Sprintf("%s %v %d%s", w.Op, w.Key, w.Rows, c))
			}
			if got := strings.Join(ops, "; "); got != "create_table [id] 0 created=true; append [] 2; create_table [id] 0 created=false; append [id] 2; upsert [id] 1" {
				t.Errorf("the run's writes: %s", got)
			}
		})
	}
}
