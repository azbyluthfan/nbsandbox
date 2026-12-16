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
				GRANT SELECT ON orders TO writer;`)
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
		ID          string
		Access      string
		WriteTables []string `json:"write_tables"`
	}
	r.json(t, &c)
	if c.Access != "read_write" {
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
	crm = writableConnection(t, user, "crm-w", "postgresql", writerSettings(), writerPass, map[string]any{"write_tables": []string{"public.scores"}})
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
	Rows, Bytes                  int64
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
    "append_key": lambda: nbsandbox.append(df, "crm", "public.scores", key="k"),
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
	expectRefused(t, "connections-write_outside_targets", "a write outside the connection's targets (an unlisted table, another schema, outside the prefix, .., another bucket, an extra column)",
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
	logs, _ := runDocker("compose", "-f", composeFile, "logs", "--no-log-prefix", "--since", "10m")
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
