// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package runs

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/azbyluthfan/nbsandbox/internal/contract"
	"github.com/azbyluthfan/nbsandbox/internal/isolation"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
)

const script = "import nbsandbox\nimport torch\n\nnbsandbox.output({'region': region})\n"

// A Python script runs where a notebook does: it is submitted as the
// notebook that runs it, and its failure names its line.
func TestScriptRuns(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	var mu sync.Mutex
	inputs := map[string]string{}
	e.be.behave = func(_ context.Context, spec isolation.RunSpec, _ isolation.LineSink) (isolation.RunResult, error) {
		b, _ := os.ReadFile(filepath.Join(spec.RunDir, spaces.RunInput))
		mu.Lock()
		inputs[spec.RunID] = string(b)
		mu.Unlock()
		writeOutputNotebook(spec)
		writeStatus(spec, "execution_error", map[string]any{"error": map[string]any{"cell_index": nil, "execution_count": 3,
			"ename": "ValueError", "evalue": "boom", "script": "jobs/report.py", "line": 4}})
		return isolation.RunResult{ExitCode: 10}, nil
	}
	sid := e.space(t, "alice")
	if _, err := e.sp.WriteFile(ctx, "alice", sid, spaces.WriteRequest{Path: "jobs/report.py", Body: strings.NewReader(script)}); err != nil {
		t.Fatal(err)
	}

	v, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "jobs/report.py", Parameters: json.RawMessage(`{"region": "jakarta"}`)})
	if err != nil {
		t.Fatal(err)
	}
	// torch isn't in the (test) image; a script's warnings name no cell.
	var missing []string
	for _, w := range v.DependencyWarnings {
		if w.Cell != nil {
			t.Errorf("a script's warning names a cell: %+v", w)
		}
		missing = append(missing, w.Module)
	}
	if !slices.Contains(missing, "torch") || slices.Contains(missing, "sys") {
		t.Fatalf("warnings %+v", v.DependencyWarnings)
	}
	v = e.wait(t, "alice", sid, v.ID, true)
	if v.Notebook != "jobs/report.py" || v.Status != StatusFailed || v.Message != "line 4 of jobs/report.py raised ValueError: boom" {
		t.Fatalf("run %+v", v)
	}
	var in struct {
		Cells []struct {
			Source string `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal([]byte(inputs[v.ID]), &in); err != nil || len(in.Cells) != 3 || in.Cells[2].Source != script {
		t.Fatalf("the run's input is not the wrapped script: %s", inputs[v.ID])
	}
	res, _ := e.m.GetResult(ctx, "alice", sid, v.ID)
	if res.Error == nil || res.Error.CellIndex != nil || res.Error.ExceptionType != "ValueError" || res.Error.Message != v.Message {
		t.Fatalf("result error %+v", res.Error)
	}

	// Calling both output and emit is refused, naming the script.
	e.upload(t, "alice", sid, "both.py", "import nbsandbox\nnbsandbox.emit(1)\nnbsandbox.output(2)\n")
	var ce *ContractError
	if _, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: "both.py"}); !errors.As(err, &ce) ||
		!strings.HasPrefix(err.Error(), "both.py calls nbsandbox.output and nbsandbox.emit") {
		t.Fatalf("both calls: %v", err)
	}
	// Not UTF-8, or not a script or notebook.
	e.upload(t, "alice", sid, "latin1.py", "x = '\xe9'\n")
	e.upload(t, "alice", sid, "notes.txt", "x")
	var ie *spaces.InvalidError
	for _, p := range []string{"latin1.py", "notes.txt", "missing.py"} {
		if _, _, err := e.m.Submit(ctx, "alice", sid, SubmitRequest{Notebook: p}); !errors.As(err, &ie) {
			t.Errorf("%s: %v, want invalid", p, err)
		}
	}
}

// A published script's contract comes from the publish request; calls run
// the version's script.
func TestScriptFunctions(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	rr := &recordingRun{specs: map[string]isolation.RunSpec{}, seen: map[string]string{}}
	var mu sync.Mutex
	inputs, bundled := map[string]string{}, map[string]string{}
	e.be.behave = func(ctx context.Context, spec isolation.RunSpec, out isolation.LineSink) (isolation.RunResult, error) {
		in, _ := os.ReadFile(filepath.Join(spec.RunDir, spaces.RunInput))
		src, _ := os.ReadFile(filepath.Join(spec.SpaceDir, "score.py"))
		mu.Lock()
		inputs[spec.RunID], bundled[spec.RunID] = string(in), string(src)
		mu.Unlock()
		return rr.run(ctx, spec, out)
	}
	sid := e.space(t, "alice")
	_, _ = e.sp.WriteFile(ctx, "alice", sid, spaces.WriteRequest{Path: "models/model.txt", Body: strings.NewReader("v1\n")})
	e.upload(t, "alice", sid, "score.py", "import nbsandbox\nnbsandbox.output({'forecast': [1]})\n")

	// No contract: anything goes, single mode inferred.
	v, err := e.m.Publish(ctx, "alice", sid, "score", PublishRequest{Notebook: "score.py", Files: []string{"models"}})
	if err != nil || v.Notebook != "score.py" || v.Contract.Mode != contract.ModeSingle || string(v.Contract.Input) != "null" {
		t.Fatalf("publish without a contract: %+v %v", v, err)
	}
	spec := contract.Spec{Input: json.RawMessage(`{"type":"object","required":["region"],"properties":{"region":{"type":"string"}}}`),
		Output: json.RawMessage(`{"type":"object","required":["forecast"]}`)}
	v, err = e.m.Publish(ctx, "alice", sid, "score", PublishRequest{Notebook: "score.py", Files: []string{"models"}, Contract: &spec})
	if err != nil || v.Version != 2 || string(v.Contract.Input) == "null" {
		t.Fatalf("publish with a contract: %+v %v", v, err)
	}
	var ce *contract.Error
	if _, _, err := e.m.Invoke(ctx, "alice", sid, "score", InvokeRequest{Parameters: json.RawMessage(`{"region": 5}`)}); !errors.As(err, &ce) {
		t.Fatalf("the contract isn't applied: %v", err)
	}
	run, _, err := e.m.Invoke(ctx, "alice", sid, "score", InvokeRequest{Parameters: json.RawMessage(`{"region": "jakarta"}`)})
	if err != nil {
		t.Fatal(err)
	}
	run = e.wait(t, "alice", sid, run.ID, true)
	if run.Status != StatusSucceeded || rr.seen[run.ID] != "v1\n" {
		t.Fatalf("invocation %+v saw %q", run, rr.seen[run.ID])
	}
	// The bundle mounted at /space holds the script itself; the run's input
	// is the script wrapped.
	if !strings.Contains(inputs[run.ID], `"script":"score.py"`) || bundled[run.ID] != "import nbsandbox\nnbsandbox.output({'forecast': [1]})\n" {
		t.Fatalf("the invocation's input %s, its /space/score.py %q", inputs[run.ID], bundled[run.ID])
	}

	strict := newEnv(t, func(c *Config) { c.RequireSchemas = true })
	sid2 := strict.space(t, "alice")
	strict.upload(t, "alice", sid2, "score.py", "print(1)\n")
	if _, err := strict.m.Publish(ctx, "alice", sid2, "f", PublishRequest{Notebook: "score.py"}); !errors.As(err, &ce) ||
		!strings.Contains(err.Error(), "give the script's contract in the publish request") {
		t.Fatalf("require_schemas: %v", err)
	}
	if _, err := strict.m.Publish(ctx, "alice", sid2, "f", PublishRequest{Notebook: "score.py", Contract: &spec}); err != nil {
		t.Fatalf("with schemas: %v", err)
	}
}

func TestScriptSchedules(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	sid := e.space(t, "alice")
	e.upload(t, "alice", sid, "daily.py", "print(region)\n")
	if p, err := e.m.CheckScheduled(ctx, "alice", sid, ScheduleTarget{Notebook: "daily.py", Parameters: json.RawMessage(`{"region": "x"}`)}); err != nil || p != `{"region":"x"}` {
		t.Fatalf("a script: %q %v", p, err)
	}
	var ae *AccessError
	if _, err := e.m.CheckScheduled(ctx, "alice", sid, ScheduleTarget{Notebook: "gone.py"}); !errors.As(err, &ae) || ae.Reason != "the script gone.py no longer exists" {
		t.Fatalf("a script gone: %v", err)
	}
}
