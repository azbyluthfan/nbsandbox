// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os/exec"
	"regexp"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
)

// fakeSessions is a session's REST calls and its channel, answering like
// the session bridge: a state message first, then Jupyter messages.
type fakeSessions struct {
	mu    sync.Mutex
	paths []string
	auth  []string
	// The kernel's side of OUTPUT_DIR and run_command.
	outFiles map[string][]byte // what the cell leaves in its OUTPUT_DIR
	reads    int               // chunks read
	commands []string          // commands run, as the kernel decoded them
	silent   []bool            // each execute_request's silent flag
}

var (
	helperArgs  = regexp.MustCompile(`_nbsandbox_mcp_run\("([A-Za-z0-9+/=]*)"\)`)
	commandArgs = regexp.MustCompile(`_nbsandbox_command\("([A-Za-z0-9+/=]*)"\)`)
)

// args decodes the base64 JSON a helper or command request carries.
func args(re *regexp.Regexp, code string) map[string]any {
	m := re.FindStringSubmatch(code)
	if m == nil {
		return nil
	}
	b, err := base64.StdEncoding.DecodeString(m[1])
	if err != nil {
		return nil
	}
	var v map[string]any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	return v
}

var pngBytes = []byte("\x89PNG fake image")

func (f *fakeSessions) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	f.mu.Unlock()
	switch {
	case r.Method == "POST" && r.URL.Path == "/v1/spaces/s1/sessions":
		var body map[string]string
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]string{"id": "k1", "notebook": body["notebook"], "mode": body["mode"], "status": "starting"})
	case r.Method == "DELETE" && r.URL.Path == "/v1/spaces/s1/sessions/k1":
		_, _ = w.Write([]byte(`{"id":"k1","status":"ended"}`))
	case r.Method == "POST" && r.URL.Path == "/v1/spaces/s1/sessions/k1/interrupt":
		w.WriteHeader(http.StatusAccepted)
		_, _ = w.Write([]byte(`{"ok":true}`))
	case r.Method == "GET" && r.URL.Path == "/v1/spaces/s1/sessions/k1/channel":
		f.channel(w, r)
	case r.Method == "GET" && r.URL.Path == "/v1/spaces/s1/sessions/gone/channel":
		http.Error(w, `{"error":{"code":"not_found","message":"no such session"}}`, http.StatusNotFound)
	default:
		http.NotFound(w, r)
	}
}

func (f *fakeSessions) channel(w http.ResponseWriter, r *http.Request) {
	ws, err := (&websocket.Upgrader{}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer func() { _ = ws.Close() }()
	send := func(channel, typ, parent string, content map[string]any) {
		_ = ws.WriteJSON(map[string]any{"channel": channel, "header": map[string]any{"msg_type": typ},
			"parent_header": map[string]any{"msg_id": parent}, "content": content})
	}
	send("bridge", "state", "", map[string]any{"status": "ready", "kernel": "idle", "mode": "read-write"})
	for {
		var m struct {
			Header  map[string]any `json:"header"`
			Content map[string]any `json:"content"`
		}
		if ws.ReadJSON(&m) != nil {
			return
		}
		id, _ := m.Header["msg_id"].(string)
		code, _ := m.Content["code"].(string)
		switch m.Header["msg_type"] {
		case "complete_request":
			send("iopub", "status", "other", map[string]any{"execution_state": "busy"}) // another client's: ignored
			send("shell", "complete_reply", id, map[string]any{"matches": []string{"amount", "month"}, "cursor_start": 4, "cursor_end": 4})
		case "execute_request":
			f.mu.Lock()
			silent, _ := m.Content["silent"].(bool)
			f.silent = append(f.silent, silent)
			f.mu.Unlock()
			if a := args(helperArgs, code); a != nil {
				f.helper(send, id, a)
				continue
			}
			if a := args(commandArgs, code); a != nil {
				f.mu.Lock()
				f.commands = append(f.commands, fmt.Sprint(a["command"]))
				f.mu.Unlock()
				send("iopub", "status", id, map[string]any{"execution_state": "busy"})
				send("iopub", "stream", id, map[string]any{"name": "stdout", "text": "out\n"})
				send("iopub", "stream", id, map[string]any{"name": "stderr", "text": "err\n"})
				send("iopub", "status", id, map[string]any{"execution_state": "idle"})
				send("shell", "execute_reply", id, expressionReply(`{"exit_code":3,"stdout_bytes":4,"stderr_bytes":4}`))
				continue
			}
			send("iopub", "status", id, map[string]any{"execution_state": "busy"})
			send("iopub", "execute_input", id, map[string]any{"execution_count": 7})
			switch {
			case strings.Contains(code, "sleep"):
				continue // never idle
			case strings.Contains(code, "queued"):
				send("iopub", "status", id, map[string]any{"execution_state": "idle"})
				send("shell", "execute_reply", id, map[string]any{"status": "aborted"}) // after idle, as it can be
				continue
			case strings.Contains(code, "boom"):
				send("iopub", "error", id, map[string]any{"ename": "ZeroDivisionError", "evalue": "division by zero",
					"traceback": []string{"\x1b[31mTraceback\x1b[0m", "\x1b[1;31mZeroDivisionError\x1b[0m: division by zero"}})
			default:
				send("iopub", "stream", id, map[string]any{"name": "stdout", "text": "hello\n"})
				send("iopub", "display_data", id, map[string]any{"data": map[string]any{
					"image/png": base64.StdEncoding.EncodeToString(pngBytes), "text/plain": "<Figure>"}})
				send("iopub", "execute_result", id, map[string]any{"data": map[string]any{"text/plain": "42"}})
			}
			send("iopub", "status", id, map[string]any{"execution_state": "idle"})
			send("shell", "execute_reply", id, map[string]any{"status": "ok"})
		}
	}
}

// expressionReply is an execute_reply whose user_expressions["v"] is text.
func expressionReply(text string) map[string]any {
	return map[string]any{"status": "ok", "user_expressions": map[string]any{
		"v": map[string]any{"status": "ok", "data": map[string]any{"text/plain": text}, "metadata": map[string]any{}}}}
}

// helper answers the helper's operations on the cell's OUTPUT_DIR.
func (f *fakeSessions) helper(send func(channel, typ, parent string, content map[string]any), id string, a map[string]any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out any
	switch a["op"] {
	case "prepare":
		out = map[string]any{"dir": "/tmp/nbsandbox-session/out/" + fmt.Sprint(a["prefix"]) + "x1"}
	case "list":
		var files []map[string]any
		for name, b := range f.outFiles {
			files = append(files, map[string]any{"name": name, "size": len(b)})
		}
		sort.Slice(files, func(i, j int) bool { return fmt.Sprint(files[i]["name"]) < fmt.Sprint(files[j]["name"]) })
		out = map[string]any{"files": files, "more": 0}
	case "read":
		f.reads++
		b := f.outFiles[fmt.Sprint(a["name"])]
		off, _ := a["offset"].(float64)
		size, _ := a["size"].(float64)
		b = b[min(int(off), len(b)):min(int(off+size), len(b))]
		out = map[string]any{"data": base64.StdEncoding.EncodeToString(b)}
	}
	text, _ := json.Marshal(out)
	send("iopub", "status", id, map[string]any{"execution_state": "busy"})
	send("iopub", "status", id, map[string]any{"execution_state": "idle"})
	send("shell", "execute_reply", id, expressionReply(string(text)))
}

func connectSessions(t *testing.T, f *fakeSessions) *mcp.ClientSession {
	t.Helper()
	cs, _ := connectSessionsWith(t, f, Options{})
	return cs
}

func connectSessionsWith(t *testing.T, f *fakeSessions, o Options) (*mcp.ClientSession, string) {
	t.Helper()
	api := httptest.NewServer(f)
	t.Cleanup(api.Close)
	o.Client, o.Identity, o.Version = &apiclient.Client{BaseURL: api.URL, HTTP: api.Client()}, &apiclient.Identity{Token: "tok"}, "test"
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

func TestSessionTools(t *testing.T) {
	f := &fakeSessions{}
	cs := connectSessions(t, f)

	if res, text := callTool(t, cs, "open_session", map[string]any{"space_id": "s1", "notebook": "nb.ipynb", "read_only": true}); res.IsError ||
		!strings.Contains(text, `"mode":"read-only"`) || !strings.Contains(text, `"id":"k1"`) {
		t.Fatalf("open_session: %s", text)
	}

	res, text := callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "k1", "code": "print('hello'); 42"})
	if res.IsError || !strings.HasPrefix(text, `{"execution_count":7,"status":"ok"}`) || !strings.Contains(text, "hello\n42\n") {
		t.Errorf("run_cell: %q", text)
	}
	var img *mcp.ImageContent
	for _, c := range res.Content {
		if i, ok := c.(*mcp.ImageContent); ok {
			img = i
		}
	}
	if img == nil || string(img.Data) != string(pngBytes) || img.MIMEType != "image/png" || strings.Contains(text, "<Figure>") {
		t.Errorf("the chart: %v (text %q)", img, text)
	}

	res, text = callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "k1", "code": "1/0 # boom"})
	if !res.IsError || !strings.Contains(text, `"status":"error"`) || !strings.Contains(text, "ZeroDivisionError: division by zero") || strings.Contains(text, "\x1b") {
		t.Errorf("a failing cell: %v %q", res.IsError, text)
	}

	_, text = callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "k1", "code": "time.sleep(99)", "wait_seconds": 1})
	if !strings.Contains(text, `"status":"running"`) || !strings.Contains(text, "interrupt_session") {
		t.Errorf("a long cell: %q", text)
	}

	res, text = callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "k1", "code": "x # queued"})
	if !res.IsError || !strings.Contains(text, `"status":"aborted"`) || !strings.Contains(text, "run it again") {
		t.Errorf("an aborted cell: %v %q", res.IsError, text)
	}

	_, text = callTool(t, cs, "complete_code", map[string]any{"space_id": "s1", "session_id": "k1", "code": `df["`})
	if !strings.Contains(text, `"matches":["amount","month"]`) {
		t.Errorf("complete_code: %s", text)
	}

	for _, tool := range []string{"interrupt_session", "end_session"} {
		if res, text := callTool(t, cs, tool, map[string]any{"space_id": "s1", "session_id": "k1"}); res.IsError {
			t.Errorf("%s: %s", tool, text)
		}
	}

	res, text = callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "gone", "code": "1"})
	if !res.IsError || !strings.Contains(text, "list_sessions") {
		t.Errorf("a session that's gone: %q", text)
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	for _, a := range f.auth {
		if a != "Bearer tok" {
			t.Errorf("auth %q", a)
		}
	}
}

func TestRunCellReturnsItsOutputFiles(t *testing.T) {
	defer func(c, w int) { outChunk, outWindow = c, w }(outChunk, outWindow)
	outChunk, outWindow = 7, 2 // many chunks, a few at a time
	f := &fakeSessions{outFiles: map[string][]byte{
		"chart.png": pngBytes,
		"data.csv":  []byte("month,total\n1,42\n"),
		"model.bin": []byte("\x00\x01\x02 a binary model"),
		"huge.bin":  make([]byte, 200),
	}}
	cs, _ := connectSessionsWith(t, f, Options{MaxEmbed: 100})
	res, text := callTool(t, cs, "run_cell", map[string]any{"space_id": "s1", "session_id": "k1", "code": "save()"})
	if res.IsError || !strings.Contains(text, "[OUTPUT_DIR /tmp/nbsandbox-session/out/cell-x1: 4 files]") {
		t.Fatalf("run_cell: %s", text)
	}
	if !strings.Contains(text, "huge.bin: 200 bytes, over what is left of the 100 bytes this server returns: not returned. It stays at /tmp/nbsandbox-session/out/cell-x1/huge.bin") {
		t.Errorf("a file over the limit: %s", text)
	}
	var images, resources int
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.ImageContent:
			images++
		case *mcp.EmbeddedResource:
			resources++
			switch c.Resource.URI {
			case "nbsandbox://spaces/s1/sessions/k1/tmp/nbsandbox-session/out/cell-x1/data.csv":
				if c.Resource.Text != "month,total\n1,42\n" || c.Resource.MIMEType != "text/csv" {
					t.Errorf("the CSV: %+v", c.Resource)
				}
			case "nbsandbox://spaces/s1/sessions/k1/tmp/nbsandbox-session/out/cell-x1/model.bin":
				if string(c.Resource.Blob) != "\x00\x01\x02 a binary model" || c.Resource.MIMEType != "application/octet-stream" {
					t.Errorf("the model: %+v", c.Resource)
				}
			default:
				t.Errorf("resource %s", c.Resource.URI)
			}
		}
	}
	// The cell's own chart, and chart.png from OUTPUT_DIR.
	if images != 2 || resources != 2 {
		t.Errorf("%d images, %d resources: %+v", images, resources, res.Content)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.reads != 3+3+3 { // 16, 17 and 18 bytes in chunks of 7
		t.Errorf("%d chunks read", f.reads)
	}
	// The cell is a cell; everything around it is silent.
	if len(f.silent) < 2 || !f.silent[0] || f.silent[1] || !slicesAll(f.silent[2:], true) {
		t.Errorf("silent flags %v", f.silent)
	}
}

func slicesAll(l []bool, v bool) bool {
	for _, x := range l {
		if x != v {
			return false
		}
	}
	return true
}

// A command reaches the kernel as data: quotes, newlines and anything a
// shell or Python would read specially arrive as they were sent.
func TestRunCommand(t *testing.T) {
	f := &fakeSessions{outFiles: map[string][]byte{"report.txt": []byte("ok\n")}}
	cs := connectSessions(t, f)
	command := "printf '%s\\n' \"a'b\" 'c\"d' \"\"\"x\"\"\" \\\n  && echo $OUTPUT_DIR; python -c 'print(1)'\n# \")); import os; os.system('boom')"
	res, text := callTool(t, cs, "run_command", map[string]any{"space_id": "s1", "session_id": "k1", "command": command})
	if res.IsError || !strings.HasPrefix(text, `{"exit_code":3,"status":"ok"}`) || !strings.Contains(text, "[stdout]\nout\n") || !strings.Contains(text, "[stderr]\nerr\n") ||
		!strings.Contains(text, "[OUTPUT_DIR /tmp/nbsandbox-session/out/cmd-x1: 1 files]") {
		t.Errorf("run_command: %s", text)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.commands) != 1 || f.commands[0] != command {
		t.Errorf("the kernel got %q, want %q", f.commands, command)
	}
	if res, text := callTool(t, cs, "run_command", map[string]any{"space_id": "s1", "session_id": "k1", "command": "  "}); !res.IsError {
		t.Errorf("an empty command: %s", text)
	}
}

// The code sent to the kernel runs as Python (3.9 and later) as it is.
func TestKernelCodeRunsInPython(t *testing.T) {
	py, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	command := "printf '%s\\n' \"a'b\" 'c\"d' '\"\"\"' && echo \"$OUTPUT_DIR\" > \"$OUTPUT_DIR/where.txt\"\necho to-stderr >&2; exit 5"
	stub := "class _Shell:\n    user_ns = {}\ndef get_ipython():\n    return _Shell\n" // what IPython gives a cell
	run := func(code string) string {
		t.Helper()
		out, err := exec.Command(py, "-c", code).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		return string(out)
	}
	t.Setenv("NBSANDBOX_RUN_DIR", dir)
	prep := run(stub + withArgs(helperCode, map[string]any{"op": "prepare", "prefix": "cmd-"}) + "\nprint(_nbsandbox_mcp_out)\nprint(_Shell.user_ns['OUTPUT_DIR'])")
	var v struct {
		Dir string `json:"dir"`
	}
	lines := strings.Split(strings.TrimSpace(prep), "\n")
	if err := json.Unmarshal([]byte(lines[0]), &v); err != nil || !strings.HasPrefix(v.Dir, dir+"/out/cmd-") || lines[1] != v.Dir {
		t.Fatalf("prepare: %q", prep)
	}
	t.Setenv("OUTPUT_DIR", v.Dir)
	out := run(withArgs(commandCode, map[string]any{"command": command, "cwd": dir, "keep": 1 << 10}) + "\nprint(_nbsandbox_command_result)")
	if !strings.Contains(out, "a'b\nc\"d\n\"\"\"\n") || !strings.Contains(out, "to-stderr\n") || !strings.Contains(out, `{"exit_code": 5, "stdout_bytes": 12, "stderr_bytes": 10}`) {
		t.Errorf("command: %q", out)
	}
	out = run(withArgs(helperCode, map[string]any{"op": "list", "dir": v.Dir, "max": 10}) + "\nprint(_nbsandbox_mcp_out)")
	if strings.TrimSpace(out) != `{"files": [{"name": "where.txt", "size": `+fmt.Sprint(len(v.Dir)+1)+`}], "more": 0}` {
		t.Errorf("list: %q", out)
	}
	out = run(withArgs(helperCode, map[string]any{"op": "read", "dir": v.Dir, "name": "where.txt", "offset": 1, "size": 4}) + "\nprint(_nbsandbox_mcp_out)")
	if want, _ := json.Marshal(map[string]string{"data": base64.StdEncoding.EncodeToString([]byte(v.Dir[1:5]))}); strings.ReplaceAll(strings.TrimSpace(out), " ", "") != string(want) {
		t.Errorf("read: %q, want %s", out, want)
	}
	out = run(withArgs(helperCode, map[string]any{"op": "read", "dir": v.Dir, "name": "../x", "offset": 0, "size": 1}) + "\nprint(_nbsandbox_mcp_out)")
	if !strings.Contains(out, "not a file name") {
		t.Errorf("a path, not a name: %q", out)
	}
}
