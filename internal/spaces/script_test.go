// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/store"
)

type wrapped struct {
	Cells []struct {
		CellType string `json:"cell_type"`
		ID       string `json:"id"`
		Metadata struct {
			Tags []string `json:"tags"`
		} `json:"metadata"`
		Outputs []any  `json:"outputs"`
		Source  string `json:"source"`
	} `json:"cells"`
	Metadata struct {
		Kernelspec struct {
			Name     string `json:"name"`
			Language string `json:"language"`
		} `json:"kernelspec"`
		Nbsandbox struct {
			Script string `json:"script"`
		} `json:"nbsandbox"`
	} `json:"metadata"`
	NBFormat      int `json:"nbformat"`
	NBFormatMinor int `json:"nbformat_minor"`
}

func unwrap(t *testing.T, b []byte) wrapped {
	t.Helper()
	if err := ValidateNotebook(strings.NewReader(string(b))); err != nil {
		t.Fatalf("not a valid notebook: %v", err)
	}
	var w wrapped
	if err := json.Unmarshal(b, &w); err != nil {
		t.Fatal(err)
	}
	return w
}

func TestScriptNotebook(t *testing.T) {
	src := "#!/usr/bin/env python\nimport json\n\nprint(json.dumps({\"a\": \"<&>\"}))\n# ünïcode \u2028 \"quotes\" \\ back\n"
	b, err := ScriptNotebook("jobs/report.py", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	w := unwrap(t, b)
	if w.NBFormat != 4 || w.NBFormatMinor != 5 || w.Metadata.Kernelspec.Name != "python3" || w.Metadata.Kernelspec.Language != "python" {
		t.Fatalf("format or kernel: %+v", w)
	}
	if w.Metadata.Nbsandbox.Script != "jobs/report.py" {
		t.Fatalf("metadata.nbsandbox.script = %q", w.Metadata.Nbsandbox.Script)
	}
	if len(w.Cells) != 3 {
		t.Fatalf("%d cells, want 3", len(w.Cells))
	}
	for i, tag := range []string{"parameters", ScriptPreludeTag, ScriptSourceTag} {
		c := w.Cells[i]
		if c.CellType != "code" || len(c.Metadata.Tags) != 1 || c.Metadata.Tags[0] != tag || c.ID == "" || c.Outputs == nil {
			t.Errorf("cell %d: %+v, want a code cell tagged %s", i, c, tag)
		}
	}
	if w.Cells[0].Source != "" {
		t.Errorf("the parameters cell holds %q", w.Cells[0].Source)
	}
	for _, want := range []string{`__file__ = "/space/jobs/report.py"`, `__import__("sys").argv = [__file__]`,
		`__import__("sys").path.insert(0, "/space/jobs")`} {
		if !strings.Contains(w.Cells[1].Source, want) {
			t.Errorf("the prelude lacks %q:\n%s", want, w.Cells[1].Source)
		}
	}
	for _, line := range strings.Split(w.Cells[1].Source, "\n") {
		if strings.HasPrefix(line, "import ") || strings.HasPrefix(line, "from ") {
			t.Errorf("the prelude imports (dependency checks would read it): %q", line)
		}
	}
	if w.Cells[2].Source != src {
		t.Errorf("the script's cell is not verbatim:\n%q\nwant\n%q", w.Cells[2].Source, src)
	}
}

func TestScriptNotebookEdges(t *testing.T) {
	b, err := ScriptNotebook("empty.py", nil)
	if err != nil {
		t.Fatalf("an empty script: %v", err)
	}
	if w := unwrap(t, b); len(w.Cells) != 3 || w.Cells[2].Source != "" || !strings.Contains(w.Cells[1].Source, `"/space/empty.py"`) {
		t.Fatalf("an empty script: %+v", w)
	}
	// A byte-order mark goes; lines don't move.
	b, err = ScriptNotebook("bom.py", []byte("\xef\xbb\xbfx = 1\ny = 2\n"))
	if err != nil || unwrap(t, b).Cells[2].Source != "x = 1\ny = 2\n" {
		t.Fatalf("a script with a BOM: %v", err)
	}
	for _, bad := range []string{"x = '\xff\xfe'\n", "\xe9t\xe9 = 1\n"} { // Latin-1, not UTF-8
		if _, err := ScriptNotebook("latin1.py", []byte(bad)); err == nil || !strings.Contains(err.Error(), "UTF-8") {
			t.Errorf("non-UTF-8 %q: %v", bad, err)
		}
	}
	// A path that needs quoting stays a valid string literal.
	b, err = ScriptNotebook(`odd "name".py`, []byte("pass\n"))
	if err != nil || !strings.Contains(unwrap(t, b).Cells[1].Source, `__file__ = "/space/odd \"name\".py"`) {
		t.Fatalf("a quoted path: %v", err)
	}
}

func TestIsScript(t *testing.T) {
	for p, want := range map[string][2]bool{
		"a.py": {true, true}, "dir/B.PY": {true, true}, "a.ipynb": {false, true}, "a.pyc": {false, false},
		"a.txt": {false, false}, "py": {false, false}, "a.py.txt": {false, false},
	} {
		if IsScript(p) != want[0] || IsRunnable(p) != want[1] {
			t.Errorf("%s: IsScript %v IsRunnable %v, want %v", p, IsScript(p), IsRunnable(p), want)
		}
	}
}

func TestReadNotebookScript(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 64<<10)
	sp, _ := e.svc.Create(ctx, "alice", "")
	if _, err := e.svc.Upload(ctx, "alice", sp.ID, "", parts("job.py", "print('hi')\n", "bad.py", "x = '\xff'\n", "notes.txt", "x")); err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.ReadNotebook(ctx, sp.ID, "job.py")
	if err != nil {
		t.Fatalf("ReadNotebook(job.py): %v", err)
	}
	if w := unwrap(t, b); w.Cells[2].Source != "print('hi')\n" || w.Metadata.Nbsandbox.Script != "job.py" {
		t.Fatalf("job.py read as %+v", w)
	}
	var ie *InvalidError
	for p, want := range map[string]string{
		"bad.py":     "bad.py: a Python script must be UTF-8 text",
		"missing.py": "script missing.py does not exist in the space",
		"notes.txt":  "notes.txt is not a notebook (.ipynb) or a Python script (.py)",
	} {
		if _, err := e.svc.ReadNotebook(ctx, sp.ID, p); !errors.As(err, &ie) || ie.Msg != want {
			t.Errorf("ReadNotebook(%s) = %v, want %q", p, err, want)
		}
	}
	// Larger than the file limit: refused as a notebook would be.
	big := e.svc.cfg.MaxFile
	e.svc.cfg.MaxFile = 4
	if _, err := e.svc.ReadNotebook(ctx, sp.ID, "job.py"); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "larger than the file limit") {
		t.Errorf("a script over the limit: %v", err)
	}
	e.svc.cfg.MaxFile = big
}

func TestBundleScript(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t, 1<<20, 64<<10)
	sp, _ := e.svc.Create(ctx, "alice", "")
	_, _ = e.svc.Upload(ctx, "alice", sp.ID, "", parts("score.py", "print(1)\n", "data.csv", "a\n1\n"))
	refs, n, err := e.svc.BundleFiles(ctx, sp.ID, "score.py", []string{"data.csv"})
	if err != nil || len(refs) != 2 {
		t.Fatalf("bundle: %v %v", refs, err)
	}
	if err := e.db.AddFunctionVersion(ctx, store.FunctionVersion{SpaceID: sp.ID, Function: "fn", Version: 1, Notebook: "score.py",
		FilesJSON: "[]", NotebookSHA256: refs[0].SHA256, BundleBytes: n, CreatedBy: "alice", CreatedAt: time.Now(), Files: refs}); err != nil {
		t.Fatal(err)
	}
	b, err := e.svc.ReadBundleNotebook(ctx, sp.ID, "fn", 1, "score.py")
	if err != nil {
		t.Fatal(err)
	}
	if w := unwrap(t, b); w.Cells[2].Source != "print(1)\n" || w.Metadata.Nbsandbox.Script != "score.py" {
		t.Fatalf("the version's script read as %+v", w)
	}
	// The bundle holds the script itself, as /space/score.py.
	if c, err := e.svc.ContentOf(ctx, refs[0].SHA256, 1<<20); err != nil || string(c) != "print(1)\n" {
		t.Fatalf("the bundled script: %q %v", c, err)
	}
}
