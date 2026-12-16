// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
	"github.com/azbyluthfan/nbsandbox/internal/mcpserver"
)

// Python scripts (.py) run, publish and fire where notebooks do
// (docs/use/runs.md). Alone:
//
//	go test -tags integration -count=1 -run '^TestScript' ./tests/integration/

// reportPy reads its parameters both ways, imports a module beside it, and
// returns what it saw.
const reportPy = `import sys
import nbsandbox
import helper  # beside the script, in jobs/

params = nbsandbox.parameters()
print("hello from", __file__, sys.argv)
print("to stderr", file=sys.stderr)
nbsandbox.output({
    "region": region,                      # a global, set before the script ran
    "months": params["months"] * 2,
    "file": __file__,
    "argv": sys.argv,
    "helper": helper.greet(region),
    "name": __name__,
})
`

const helperPy = "def greet(who):\n    return 'hi ' + who\n"

// failPy fails on line 5, inside a function called from line 7.
const failPy = `import nbsandbox

def check(months):
    if months < 1:
        raise ValueError(f"months must be positive, got {months}")

check(months)
`

func resultOf(t *testing.T, sp, runID string) callerResult {
	t.Helper()
	var res callerResult
	call(t, "GET", "/v1/spaces/"+sp+"/runs/"+runID+"/result", "alice", nil, nil).json(t, &res)
	return res
}

func TestScriptRun(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "jobs", map[string]string{"report.py": reportPy, "helper.py": helperPy})

	run := startRun(t, "alice", sp, "jobs/report.py", map[string]any{"region": "jakarta", "months": 6})
	run = waitRun(t, "alice", sp, run.ID, 2*time.Minute)
	res := resultOf(t, sp, run.ID)
	var out struct {
		Region, File, Helper, Name string
		Months                     int
		Argv                       []string
	}
	_ = json.Unmarshal(res.Output, &out)
	ok := run.Status == "succeeded" && out.Region == "jakarta" && out.Months == 12 && out.File == "/space/jobs/report.py" &&
		len(out.Argv) == 1 && out.Argv[0] == "/space/jobs/report.py" && out.Helper == "hi jakarta" && out.Name == "__main__"
	log := string(call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
	logOK := strings.Contains(log, "hello from /space/jobs/report.py ['/space/jobs/report.py']") && strings.Contains(log, "to stderr") &&
		!strings.Contains(log, "Passed unknown parameter")
	finding(t, "script-run", "run a Python script with parameters", "succeeded; parameters as globals and from nbsandbox.parameters(); __file__, argv, a module beside it; stdout and stderr in the log",
		fmt.Sprintf("%s, output %s, log ok %v", run.Status, res.Output, logOK), ok && logOK)
	if !ok || !logOK {
		t.Fatalf("run %+v output %s\nlog:\n%s", run, res.Output, log)
	}
	// The executed notebook is the wrapped script.
	if r := call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/output.ipynb", "alice", nil, nil); r.Code != http.StatusOK ||
		!strings.Contains(string(r.Body), "nbsandbox-script-source") {
		t.Errorf("output.ipynb: %d", r.Code)
	}
}

func TestScriptFailureNamesItsLine(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"fail.py": failPy})
	run := waitRun(t, "alice", sp, startRun(t, "alice", sp, "fail.py", map[string]any{"months": 0}).ID, 2*time.Minute)
	res := resultOf(t, sp, run.ID)
	want := "line 5 of fail.py raised ValueError: months must be positive, got 0"
	ok := run.Status == "failed" && run.ErrorKind == "execution_error" && run.Message == want &&
		res.Error != nil && res.Error.CellIndex == nil && res.Error.ExceptionType == "ValueError" && res.Error.Message == want
	finding(t, "script-failure-line", "a script raises inside a function", want+"; no cell index",
		fmt.Sprintf("%s %q", run.Status, run.Message), ok)
	if !ok {
		t.Fatalf("run %+v result %+v", run, res.Error)
	}

	// A script that is not UTF-8 is refused at submission.
	upload(t, "alice", sp, "", map[string]string{"latin1.py": "x = '\xe9'\n"})
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/runs", "alice", map[string]any{"notebook": "latin1.py"}, nil)
	if r.Code != http.StatusBadRequest || !strings.Contains(string(r.Body), "UTF-8") {
		t.Errorf("a Latin-1 script: %d %s", r.Code, r.Body)
	}
}

// A script published as a function: its contract comes from the publish
// request.
func TestScriptFunction(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"score.py": "import nbsandbox\nnbsandbox.output({'score': len(region) * weight})\n"})
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/functions/score/versions", "alice", map[string]any{"notebook": "score.py",
		"contract": map[string]any{
			"input": map[string]any{"type": "object", "required": []string{"region", "weight"},
				"properties": map[string]any{"region": map[string]any{"type": "string"}, "weight": map[string]any{"type": "integer"}}},
			"output": map[string]any{"type": "object", "required": []string{"score"}},
		}}, nil)
	if r.Code != http.StatusCreated {
		t.Fatalf("publish: %d %s", r.Code, r.Body)
	}
	code, res, body := invoke(t, sp, "score/invoke", map[string]any{"region": "jakarta", "weight": 3})
	ok := code == http.StatusOK && res.Status == "succeeded" && string(res.Output) == `{"score":21}`
	bad, _, badBody := invoke(t, sp, "score/invoke", map[string]any{"region": "jakarta"})
	finding(t, "script-function", "publish a script with a contract and call it", "21 for valid input; 400 for input missing weight",
		fmt.Sprintf("%d %s; %d", code, res.Output, bad), ok && bad == http.StatusBadRequest)
	if !ok || bad != http.StatusBadRequest {
		t.Fatalf("invoke: %d %s; bad input: %d %s", code, body, bad, badBody)
	}
}

// A schedule's target may be a script; fired now, it runs.
func TestScriptSchedule(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"daily.py": "import nbsandbox\nprint('daily for', region)\nnbsandbox.output({'region': region})\n"})
	s := createSchedule(t, "alice", sp, map[string]any{"name": "daily", "notebook": "daily.py", "cron": "0 8 * * 1-5",
		"time_zone": "UTC", "parameters": map[string]any{"region": "bandung"}})
	r := call(t, "POST", "/v1/spaces/"+sp+"/schedules/"+s.Name+"/fire", "alice", nil, nil)
	var f fireJSON
	r.json(t, &f)
	if r.Code != http.StatusCreated || f.Outcome != "started" || f.RunID == "" {
		t.Fatalf("fire now: %d %s", r.Code, r.Body)
	}
	run := waitRun(t, "alice", sp, f.RunID, 2*time.Minute)
	res := resultOf(t, sp, run.ID)
	ok := run.Status == "succeeded" && string(res.Output) == `{"region":"bandung"}`
	finding(t, "script-schedule", "fire now a schedule that runs a script", "the run succeeds with the schedule's parameters",
		fmt.Sprintf("%s %s", run.Status, res.Output), ok)
	if !ok {
		t.Fatalf("run %+v output %s", run, res.Output)
	}
}

// MCP's run_notebook runs a script too.
func TestScriptThroughMCP(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"sum.py": "import nbsandbox\nnbsandbox.output(sum(xs))\n"})
	s := mcpserver.New(mcpserver.Options{Client: &apiclient.Client{BaseURL: baseURL, HTTP: httpClient},
		Identity: &apiclient.Identity{Name: "alice", Password: passwords["alice"]}, Version: "test"})
	st, ct := mcp.NewInMemoryTransports()
	ctx := context.Background()
	if _, err := s.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "integration"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = cs.Close() }()
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "run_notebook", Arguments: map[string]any{"space_id": sp, "notebook": "sum.py",
		"parameters": map[string]any{"xs": []int{1, 2, 3}}, "wait_seconds": 120}})
	if err != nil {
		t.Fatal(err)
	}
	var text strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			text.WriteString(tc.Text)
		}
	}
	ok := !res.IsError && strings.Contains(text.String(), `"status":"succeeded"`) && strings.Contains(text.String(), `"output":6`)
	finding(t, "script-mcp", "MCP run_notebook with a script", "succeeded with output 6", text.String(), ok)
	if !ok {
		t.Fatalf("run_notebook: %s", text.String())
	}
}
