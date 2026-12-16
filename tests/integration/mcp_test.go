// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
	"github.com/azbyluthfan/nbsandbox/internal/mcpserver"
)

// The MCP server's tools for agents, against the stack, as alice: a
// session's shell commands and the files a cell or a command leaves in its
// OUTPUT_DIR, editing a notebook's cell, and binary files returned or
// linked. Alone:
//
//	go test -tags integration -count=1 -run '^TestMCPAgentTools$' ./tests/integration/
func TestMCPAgentTools(t *testing.T) {
	sp := space(t, "alice")
	png := "\x89PNG\r\n\x1a\n" + strings.Repeat("\x00\xff", 500)
	big := strings.Repeat("\x00\x01\x02\xfe", 150<<10) // 600 KiB, over the limit below
	upload(t, "alice", sp, "", map[string]string{"nb.ipynb": codeNotebook("x = 1", "print(x)"), "logo.png": png, "big.bin": big})

	const maxEmbed = 512 << 10
	s := mcpserver.New(mcpserver.Options{Client: &apiclient.Client{BaseURL: baseURL, HTTP: httpClient},
		Identity: &apiclient.Identity{Name: "alice", Password: passwords["alice"]}, Version: "test", MaxEmbed: maxEmbed})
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
	tool := func(name string, args map[string]any) (*mcp.CallToolResult, string) {
		t.Helper()
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		var text strings.Builder
		for _, c := range res.Content {
			if tc, ok := c.(*mcp.TextContent); ok {
				text.WriteString(tc.Text + "\n")
			}
		}
		return res, text.String()
	}

	// Binary files: an image as an image; one over the limit as a link.
	res, text := tool("read_file", map[string]any{"space_id": sp, "path": "logo.png"})
	if img, ok := res.Content[len(res.Content)-1].(*mcp.ImageContent); res.IsError || !ok || string(img.Data) != png || img.MIMEType != "image/png" {
		t.Errorf("read_file logo.png: %s %+v", text, res.Content)
	}
	res, text = tool("read_file", map[string]any{"space_id": sp, "path": "big.bin"})
	if link, ok := res.Content[len(res.Content)-1].(*mcp.ResourceLink); res.IsError || !ok || link.URI != baseURL+"/v1/spaces/"+sp+"/files/big.bin" ||
		link.Size == nil || *link.Size != int64(len(big)) {
		t.Errorf("read_file big.bin: %s %+v", text, res.Content)
	}

	// The limits were read on the first call: the run tools state them.
	tools, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range tools.Tools {
		if (tl.Name == "run_cell" || tl.Name == "run_command") && !strings.Contains(tl.Description, "Limits of a session (a run's): ") {
			t.Errorf("%s doesn't state the limits: %s", tl.Name, tl.Description)
		}
	}

	// A notebook's cell, edited in place: the notebook stays valid and the
	// file's other cell is untouched.
	res, text = tool("edit_file", map[string]any{"space_id": sp, "path": "nb.ipynb", "cell": 1, "new_source": "print(x + 1)\nprint('it\\'s \"done\"')"})
	if res.IsError || !strings.Contains(text, "+print(x + 1)") || !strings.Contains(text, "-print(x)") {
		t.Fatalf("edit_file: %s", text)
	}
	res, text = tool("edit_file", map[string]any{"space_id": sp, "path": "nb.ipynb", "cell": 1, "old_text": "print", "new_text": "p"})
	if !res.IsError || !strings.Contains(text, "occurs 2 times") {
		t.Errorf("an ambiguous edit: %s", text)
	}
	r := call(t, "GET", "/v1/spaces/"+sp+"/files/nb.ipynb", "alice", nil, nil)
	var nb struct {
		Cells []struct {
			Source string `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(r.Body, &nb); err != nil || len(nb.Cells) != 2 || nb.Cells[0].Source != "x = 1" || nb.Cells[1].Source != "print(x + 1)\nprint('it\\'s \"done\"')" {
		t.Fatalf("the notebook after the edit (%v): %s", err, r.Body)
	}

	// A session: a shell command, and files back from a cell.
	res, text = tool("open_session", map[string]any{"space_id": sp, "notebook": "nb.ipynb"})
	var opened struct{ ID string }
	if res.IsError || json.Unmarshal([]byte(text), &opened) != nil || opened.ID == "" {
		t.Fatalf("open_session: %s", text)
	}
	t.Cleanup(func() { call(t, "DELETE", "/v1/spaces/"+sp+"/sessions/"+opened.ID, "alice", nil, nil) })

	command := "printf '%s\\n' \"it's\" 'a \"quote\"' && pwd\n" +
		"echo to-stderr >&2; echo \"$OUTPUT_DIR\" > \"$OUTPUT_DIR/where.txt\"; exit 3"
	res, text = tool("run_command", map[string]any{"space_id": sp, "session_id": opened.ID, "command": command, "wait_seconds": 300})
	if res.IsError || !strings.Contains(text, `"exit_code":3`) || !strings.Contains(text, "[stdout]\nit's\na \"quote\"\n/space\n") ||
		!strings.Contains(text, "[stderr]\nto-stderr\n") || !strings.Contains(text, "where.txt") {
		t.Fatalf("run_command: %s", text)
	}
	var where string
	for _, c := range res.Content {
		if er, ok := c.(*mcp.EmbeddedResource); ok && strings.HasSuffix(er.Resource.URI, "/where.txt") {
			where = strings.TrimSpace(er.Resource.Text)
		}
	}
	if !strings.HasPrefix(where, "/tmp/") {
		t.Errorf("run_command's OUTPUT_DIR: %q (%s)", where, text)
	}

	want := bytes.Repeat([]byte{0, 1, 2, 3, 250, 251, 252, 253}, 32<<10) // 256 KiB: many chunks
	res, text = tool("run_cell", map[string]any{"space_id": sp, "session_id": opened.ID, "code": "import os\n" +
		"assert os.environ['OUTPUT_DIR'] == OUTPUT_DIR and OUTPUT_DIR != " + jsonString(where) + "\n" +
		"open(os.path.join(OUTPUT_DIR, 'out.bin'), 'wb').write(bytes([0, 1, 2, 3, 250, 251, 252, 253]) * (32 << 10))\n" +
		"open(os.path.join(OUTPUT_DIR, 'note.txt'), 'w').write('hello')\n" +
		"os.mkdir(os.path.join(OUTPUT_DIR, 'skipped'))\nprint('saved')"})
	if res.IsError || !strings.Contains(text, "saved") || !strings.Contains(text, ": 2 files]") {
		t.Fatalf("run_cell: %s", text)
	}
	var gotBin, gotNote bool
	for _, c := range res.Content {
		if er, ok := c.(*mcp.EmbeddedResource); ok {
			switch {
			case strings.HasSuffix(er.Resource.URI, "/out.bin"):
				gotBin = bytes.Equal(er.Resource.Blob, want)
			case strings.HasSuffix(er.Resource.URI, "/note.txt"):
				gotNote = er.Resource.Text == "hello"
			}
		}
	}
	if !gotBin || !gotNote {
		t.Errorf("the cell's files: out.bin %v, note.txt %v (%s)", gotBin, gotNote, text)
	}

	// OUTPUT_DIR is not the space's: nothing in it is written back.
	if r := call(t, "POST", "/v1/spaces/"+sp+"/sessions/"+opened.ID+"/sync", "alice", nil, nil); r.Code != http.StatusOK {
		t.Fatalf("sync: %d %s", r.Code, r.Body)
	}
	if r := call(t, "GET", "/v1/spaces/"+sp+"/files", "alice", nil, nil); strings.Contains(string(r.Body), "out.bin") || strings.Contains(string(r.Body), "where.txt") {
		t.Errorf("OUTPUT_DIR's files reached the space: %s", r.Body)
	}

	if res, text := tool("end_session", map[string]any{"space_id": sp, "session_id": opened.ID}); res.IsError {
		t.Errorf("end_session: %s", text)
	}
}

func jsonString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
