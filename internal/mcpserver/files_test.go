// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
)

// fakeFiles is the files API: downloads with ranges and versions, and
// conditional writes (If-Match), as nbsandbox serves them.
type fakeFiles struct {
	mu        sync.Mutex
	files     map[string]string // path -> content
	versions  map[string]int
	ranges    []string // Range headers seen
	puts      int
	beforePut func(f *fakeFiles) // someone else's change, between read and write
}

func newFakeFiles(files map[string]string) *fakeFiles {
	f := &fakeFiles{files: files, versions: map[string]int{}}
	for p := range files {
		f.versions[p] = 1
	}
	return f
}

func (f *fakeFiles) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var p string
	switch {
	case strings.HasPrefix(r.URL.Path, "/v1/spaces/s1/files/"):
		p = strings.TrimPrefix(r.URL.Path, "/v1/spaces/s1/files/")
	case strings.HasPrefix(r.URL.Path, "/v1/spaces/s1/runs/r1/artifacts/"):
		p = "artifacts/" + strings.TrimPrefix(r.URL.Path, "/v1/spaces/s1/runs/r1/artifacts/")
	default:
		http.NotFound(w, r)
		return
	}
	content, ok := f.files[p]
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"not found"}}`))
		return
	}
	switch r.Method {
	case "GET":
		f.ranges = append(f.ranges, r.Header.Get("Range"))
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, f.versions[p]))
		http.ServeContent(w, r, p, time.Time{}, strings.NewReader(content))
	case "PUT":
		if f.beforePut != nil {
			f.beforePut(f)
		}
		cur := fmt.Sprintf(`"v%d"`, f.versions[p])
		if r.Header.Get("If-Match") != cur {
			w.Header().Set("ETag", cur)
			w.WriteHeader(http.StatusPreconditionFailed)
			_, _ = w.Write([]byte(`{"error":{"code":"version_mismatch","message":"changed"}}`))
			return
		}
		b, _ := io.ReadAll(r.Body)
		f.files[p] = string(b)
		f.versions[p]++
		f.puts++
		w.Header().Set("ETag", fmt.Sprintf(`"v%d"`, f.versions[p]))
		_, _ = w.Write([]byte(`{"path":"` + p + `"}`))
	}
}

func connectTo(t *testing.T, h http.Handler, o Options) (*mcp.ClientSession, string) {
	t.Helper()
	api := httptest.NewServer(h)
	t.Cleanup(api.Close)
	o.Client = &apiclient.Client{BaseURL: api.URL, HTTP: api.Client()}
	o.Identity = &apiclient.Identity{Token: "tok"}
	o.Version = "test"
	s := New(o)
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cs.Close() })
	return cs, api.URL
}

// texts are a result's text contents, one by one.
func texts(res *mcp.CallToolResult) []string {
	var l []string
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			l = append(l, tc.Text)
		}
	}
	return l
}

func TestReadFileByLines(t *testing.T) {
	var ten strings.Builder
	for i := 1; i <= 10; i++ {
		fmt.Fprintf(&ten, "line %d\n", i)
	}
	long := strings.Repeat(strings.Repeat("x", 99)+"\n", 1000) // 100 KB
	cs, _ := connectTo(t, newFakeFiles(map[string]string{"ten.txt": ten.String(), "long.txt": long, "empty.txt": ""}), Options{})

	res, _ := callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "ten.txt"})
	if l := texts(res); res.IsError || len(l) != 2 || l[0] != ten.String() || l[1] != "[all 10 lines; version v1]" {
		t.Errorf("whole file: %q", l)
	}
	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "ten.txt", "start_line": 3, "end_line": 5})
	if l := texts(res); len(l) != 2 || l[0] != "line 3\nline 4\nline 5\n" || l[1] != "[lines 3-5 of 10; version v1]" {
		t.Errorf("lines 3-5: %q", l)
	}
	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "ten.txt", "start_line": 9, "end_line": 99})
	if l := texts(res); len(l) != 2 || l[0] != "line 9\nline 10\n" || !strings.HasPrefix(l[1], "[lines 9-10 of 10") {
		t.Errorf("past the end: %q", l)
	}
	for _, bad := range []map[string]any{{"start_line": 11}, {"start_line": 0}, {"start_line": 5, "end_line": 4}} {
		args := map[string]any{"space_id": "s1", "path": "ten.txt"}
		for k, v := range bad {
			args[k] = v
		}
		if res, text := callTool(t, cs, "read_file", args); !res.IsError {
			t.Errorf("%v accepted: %s", bad, text)
		}
	}
	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "long.txt"})
	if l := texts(res); len(l) != 2 || len(l[0]) != 655*100 || !strings.Contains(l[1], "[lines 1-655 of 1000; the rest is over 64 KiB: read on with start_line=656") {
		t.Errorf("long file: %d bytes, %q", len(l[0]), l[1])
	}
	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "empty.txt"})
	if l := texts(res); res.IsError || len(l) != 2 || l[0] != "" || !strings.HasPrefix(l[1], "[an empty file") {
		t.Errorf("empty file: %q", l)
	}
}

func TestBinaryFilesEmbeddedOrLinked(t *testing.T) {
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00", 92)  // 100 bytes
	pdf := "%PDF-1.7\n\x00\xff" + strings.Repeat("\x01", 89) // 100 bytes
	big := "%PDF-1.7\n\x00\xff" + strings.Repeat("\x01", 90) // 101 bytes
	f := newFakeFiles(map[string]string{"chart.png": png, "report.pdf": pdf, "big.pdf": big, "artifacts/out.pdf": pdf})
	cs, base := connectTo(t, f, Options{MaxEmbed: 100})

	res, _ := callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "chart.png"})
	img, ok := res.Content[len(res.Content)-1].(*mcp.ImageContent)
	if res.IsError || !ok || string(img.Data) != png || img.MIMEType != "image/png" {
		t.Errorf("an image: %+v", res.Content)
	}

	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "report.pdf"})
	er, ok := res.Content[len(res.Content)-1].(*mcp.EmbeddedResource)
	if res.IsError || !ok || string(er.Resource.Blob) != pdf || er.Resource.MIMEType != "application/pdf" || er.Resource.URI != base+"/v1/spaces/s1/files/report.pdf" {
		t.Errorf("a PDF at the limit: %+v", res.Content)
	}

	res, _ = callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "big.pdf"})
	link, ok := res.Content[len(res.Content)-1].(*mcp.ResourceLink)
	if res.IsError || !ok || link.URI != base+"/v1/spaces/s1/files/big.pdf" || link.Size == nil || *link.Size != 101 || link.MIMEType != "application/pdf" ||
		!strings.Contains(texts(res)[0], "your own nbsandbox credentials") {
		t.Errorf("a PDF over the limit: %+v", res.Content)
	}
	// Only as much as could be returned is downloaded.
	if r := f.ranges[len(f.ranges)-1]; r != fmt.Sprintf("bytes=0-%d", 8<<20-1) {
		t.Errorf("range %q", r)
	}

	res, _ = callTool(t, cs, "read_artifact", map[string]any{"space_id": "s1", "run_id": "r1", "path": "out.pdf"})
	if er, ok := res.Content[len(res.Content)-1].(*mcp.EmbeddedResource); res.IsError || !ok || string(er.Resource.Blob) != pdf {
		t.Errorf("a binary artifact: %+v", res.Content)
	}
	if res, _ := callTool(t, cs, "read_file", map[string]any{"space_id": "s1", "path": "report.pdf", "start_line": 2}); !res.IsError {
		t.Error("line ranges of a binary file must be refused")
	}
}

func TestEditFile(t *testing.T) {
	code := "import pandas as pd\n\ndef load():\n    return pd.read_csv('a.csv')\n\ndef total(df):\n    return df.amount.sum()\n\nprint('done')\nprint('done')\n"
	f := newFakeFiles(map[string]string{"etl.py": code})
	cs, _ := connectTo(t, f, Options{})

	res, text := callTool(t, cs, "edit_file", map[string]any{"space_id": "s1", "path": "etl.py", "old_text": "read_parquet", "new_text": "x"})
	if !res.IsError || !strings.Contains(text, "isn't in the file") {
		t.Errorf("no match: %s", text)
	}
	res, text = callTool(t, cs, "edit_file", map[string]any{"space_id": "s1", "path": "etl.py", "old_text": "print('done')", "new_text": "x"})
	if !res.IsError || !strings.Contains(text, "occurs 2 times") {
		t.Errorf("two matches: %s", text)
	}
	if f.puts != 0 {
		t.Fatal("a refused edit was written")
	}

	res, text = callTool(t, cs, "edit_file", map[string]any{"space_id": "s1", "path": "etl.py",
		"old_text": "pd.read_csv('a.csv')", "new_text": "pd.read_csv('a.csv',\n                       sep=';')"})
	want := "--- etl.py\n+++ etl.py\n@@ -1,7 +1,8 @@\n import pandas as pd\n \n def load():\n-    return pd.read_csv('a.csv')\n+    return pd.read_csv('a.csv',\n+                       sep=';')\n \n def total(df):\n     return df.amount.sum()\n\n[written: etl.py is now version v2]"
	if res.IsError || text != want {
		t.Errorf("edit:\n%s\nwant\n%s", text, want)
	}
	if !strings.Contains(f.files["etl.py"], "sep=';')\n\ndef total") {
		t.Errorf("written %q", f.files["etl.py"])
	}

	// Someone else saves the file between edit_file's read and its write.
	f.beforePut = func(f *fakeFiles) { f.files["etl.py"] = "theirs"; f.versions["etl.py"]++ }
	res, text = callTool(t, cs, "edit_file", map[string]any{"space_id": "s1", "path": "etl.py", "old_text": "def total", "new_text": "def grand_total"})
	if !res.IsError || !strings.Contains(text, "changed since it was read (version v2, now v3)") || f.files["etl.py"] != "theirs" {
		t.Errorf("a concurrent change: %s; file %q", text, f.files["etl.py"])
	}
}

// nbformat's own layout: indent 1, sorted keys, sources as lists of lines.
const notebook = `{
 "cells": [
  {
   "cell_type": "markdown",
   "id": "a1",
   "metadata": {},
   "source": [
    "# Sales\n",
    "Monthly totals."
   ]
  },
  {
   "cell_type": "code",
   "execution_count": 1,
   "id": "b2",
   "metadata": {},
   "outputs": [],
   "source": [
    "import pandas as pd\n",
    "df = pd.read_csv(\"sales.csv\")\n",
    "df.head()"
   ]
  },
  {
   "cell_type": "code",
   "execution_count": null,
   "id": "c3",
   "metadata": {},
   "outputs": [],
   "source": "x = 1 < 2"
  },
  {
   "cell_type": "code",
   "execution_count": null,
   "id": "d4",
   "metadata": {},
   "outputs": [],
   "source": []
  }
 ],
 "metadata": {"kernelspec": {"name": "python3"}},
 "nbformat": 4,
 "nbformat_minor": 5
}
`

func TestEditNotebookCells(t *testing.T) {
	f := newFakeFiles(map[string]string{"nb.ipynb": notebook})
	cs, _ := connectTo(t, f, Options{})
	edit := func(args map[string]any) (*mcp.CallToolResult, string) {
		args["space_id"], args["path"] = "s1", "nb.ipynb"
		return callTool(t, cs, "edit_file", args)
	}
	source := func(i int) string {
		t.Helper()
		c, err := cellSource([]byte(f.files["nb.ipynb"]), i)
		if err != nil {
			t.Fatal(err)
		}
		return c.text
	}

	res, text := edit(map[string]any{"cell": 1, "old_text": `pd.read_csv("sales.csv")`, "new_text": `pd.read_csv("sales.csv", parse_dates=["month"])`})
	if res.IsError || !strings.Contains(text, "--- nb.ipynb (cell 1, code)") || !strings.Contains(text, `+df = pd.read_csv("sales.csv", parse_dates=["month"])`) {
		t.Fatalf("an edit in a cell: %s", text)
	}
	want := strings.Replace(notebook, `"df = pd.read_csv(\"sales.csv\")\n",`, `"df = pd.read_csv(\"sales.csv\", parse_dates=[\"month\"])\n",`, 1)
	if f.files["nb.ipynb"] != want {
		t.Errorf("only the cell's line changes; the notebook is now\n%s", f.files["nb.ipynb"])
	}

	res, text = edit(map[string]any{"cell": 0, "new_source": "# Sales by month\n\nTotals & <b>trends</b>."})
	if res.IsError || source(0) != "# Sales by month\n\nTotals & <b>trends</b>." {
		t.Fatalf("a new source: %s", text)
	}
	if !strings.Contains(f.files["nb.ipynb"], "   \"source\": [\n    \"# Sales by month\\n\",\n    \"\\n\",\n    \"Totals & <b>trends</b>.\"\n   ]\n") {
		t.Errorf("the list keeps nbformat's layout:\n%s", f.files["nb.ipynb"])
	}

	// A source kept as one string stays one; an empty list gets the layout.
	if res, text = edit(map[string]any{"cell": 2, "old_text": "1 < 2", "new_text": "\"a\"\nprint(x)"}); res.IsError || !strings.Contains(f.files["nb.ipynb"], `"source": "x = \"a\"\nprint(x)"`) {
		t.Errorf("a string source: %s\n%s", text, f.files["nb.ipynb"])
	}
	if res, text = edit(map[string]any{"cell": 3, "new_source": "y = 2\n"}); res.IsError || !strings.Contains(f.files["nb.ipynb"], "   \"source\": [\n    \"y = 2\\n\"\n   ]\n") {
		t.Errorf("an empty cell: %s\n%s", text, f.files["nb.ipynb"])
	}
	var nb map[string]any
	if err := json.Unmarshal([]byte(f.files["nb.ipynb"]), &nb); err != nil {
		t.Fatalf("the notebook is no longer JSON: %v", err)
	}

	for _, bad := range []map[string]any{
		{"cell": 9, "new_source": "x"},                              // no such cell
		{"cell": 1, "old_text": "nothing like it", "new_text": "x"}, // not in the cell
		{"old_text": `"cells": [`, "new_text": `"cells": `},         // invalid JSON
		{"cell": 1, "new_source": "x", "old_text": "df"},            // both
		{"new_source": "x"},                                         // no cell
	} {
		before := f.files["nb.ipynb"]
		if res, text := edit(bad); !res.IsError || f.files["nb.ipynb"] != before {
			t.Errorf("%v accepted: %s", bad, text)
		}
	}
	if res, text := callTool(t, cs, "edit_file", map[string]any{"space_id": "s1", "path": "nb.ipynb", "cell": 9, "new_source": "x"}); !strings.Contains(text, "has 4 cells") {
		t.Errorf("out of range: %v %s", res.IsError, text)
	}
}

func TestUnifiedDiffEdges(t *testing.T) {
	// At the start, with no newline at the end.
	got := unifiedDiff("a", "a", "one\ntwo", "ONE\ntwo", 0, 3, 3)
	if got != "--- a\n+++ a\n@@ -1,2 +1,2 @@\n-one\n+ONE\n two\n\\ No newline at end of file\n\n" {
		t.Errorf("%q", got)
	}
	// A whole source replaced, from empty.
	got = unifiedDiff("c", "c", "", "x\n", 0, 0, 2)
	if got != "--- c\n+++ c\n@@ -0,0 +1,1 @@\n+x\n\n" {
		t.Errorf("%q", got)
	}
	// Deleting a line.
	got = unifiedDiff("d", "d", "a\nb\nc\n", "a\nc\n", 2, 2, 0)
	if got != "--- d\n+++ d\n@@ -1,3 +1,2 @@\n a\n-b\n c\n\n" {
		t.Errorf("%q", got)
	}
}

func TestLimitsInDescriptions(t *testing.T) {
	describe := func(cs *mcp.ClientSession) map[string]string {
		res, err := cs.ListTools(context.Background(), nil)
		if err != nil {
			t.Fatal(err)
		}
		m := map[string]string{}
		for _, tool := range res.Tools {
			m[tool.Name] = tool.Description
		}
		return m
	}
	limits := &Limits{MemoryBytes: 2 << 30, CPUs: 1, TmpBytes: 512 << 20, TimeoutSeconds: 600}
	cs, _ := connectTo(t, http.NotFoundHandler(), Options{Limits: limits})
	d := describe(cs)
	if !strings.Contains(d["run_notebook"], "Limits of a run: 2 GiB memory, 1 CPU, 512 MiB in /tmp, stopped after 10 minutes; no network") ||
		!strings.Contains(d["run_notebook"], "waits up to wait_seconds (default 120, at most 600)") {
		t.Errorf("run_notebook: %s", d["run_notebook"])
	}
	for _, name := range []string{"run_cell", "run_command", "open_session"} {
		if !strings.Contains(d[name], "Limits of a session (a run's): 2 GiB memory, 1 CPU, 512 MiB in /tmp; no network") {
			t.Errorf("%s: %s", name, d[name])
		}
	}

	// Unknown at first: learnt on the first call, as its caller.
	runtime := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/runtime" {
			_, _ = w.Write([]byte(`{"python_version":"3.13","limits":{"memory_bytes":1073741824,"cpus":0.5,"timeout_seconds":90}}`))
			return
		}
		_, _ = w.Write([]byte(`{"items":[]}`))
	})
	cs, _ = connectTo(t, runtime, Options{})
	if d := describe(cs); !strings.Contains(d["run_cell"], "nbsandbox_runtime reports; no network") {
		t.Errorf("before: %s", d["run_cell"])
	}
	callTool(t, cs, "list_spaces", nil)
	if d := describe(cs); !strings.Contains(d["run_cell"], "1 GiB memory, 0.5 CPU;") || !strings.Contains(d["run_notebook"], "stopped after 90 seconds") {
		t.Errorf("after: %s / %s", d["run_cell"], d["run_notebook"])
	}
}

func TestSizesAndTimesForPeople(t *testing.T) {
	for n, want := range map[int64]string{512: "512 bytes", 1536: "1.5 KiB", 10 << 20: "10 MiB", 3 << 30: "3 GiB"} {
		if got := bytesText(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	for d, want := range map[time.Duration]string{time.Hour: "1 hour", 2 * time.Hour: "2 hours", 10 * time.Minute: "10 minutes", 90 * time.Second: "90 seconds"} {
		if got := durationText(d); got != want {
			t.Errorf("%s: %q", d, got)
		}
	}
	if !bytes.Equal([]byte(mimeType("Chart.PNG")), []byte("image/png")) || mimeType("x.unknownext") != "application/octet-stream" {
		t.Error("mime types")
	}
}
