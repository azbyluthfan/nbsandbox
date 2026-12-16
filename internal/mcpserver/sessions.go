// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
)

// Interactive sessions (docs/use/sessions.md): a notebook's live kernel, kept
// between tool calls by nbsandbox. Each tool call connects to the
// session's channel, does its one thing and disconnects; the session and
// its variables go on until end_session or until it is left idle.

type openSessionInput struct {
	SpaceID     string `json:"space_id" jsonschema:"the space's ID"`
	Notebook    string `json:"notebook" jsonschema:"path of the .ipynb file in the space the session belongs to"`
	ReadOnly    bool   `json:"read_only,omitempty" jsonschema:"mount the space read-only: the kernel can't change its files (and can open beside a run that changes them)"`
	Environment string `json:"environment,omitempty" jsonschema:"the space environment its connections' names are read in, e.g. dev or prod (default: the space's default)"`
}

type sessionInput struct {
	SpaceID   string `json:"space_id" jsonschema:"the space's ID"`
	SessionID string `json:"session_id" jsonschema:"the session's ID (from open_session or list_sessions)"`
}

type runCellInput struct {
	SpaceID     string `json:"space_id" jsonschema:"the space's ID"`
	SessionID   string `json:"session_id" jsonschema:"the session's ID (from open_session)"`
	Code        string `json:"code" jsonschema:"Python code to run in the session's kernel, like a notebook cell; variables stay for the next cells"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the cell to finish, 1 to 600 (default 120); a cell still running goes on, its output after that is not returned"`
}

type runCommandInput struct {
	SpaceID     string `json:"space_id" jsonschema:"the space's ID"`
	SessionID   string `json:"session_id" jsonschema:"the session's ID (from open_session)"`
	Command     string `json:"command" jsonschema:"the shell command to run with bash in the space's folder, e.g. ls -la or python make_report.py; pipes, redirection and several lines are fine"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the command to finish, 1 to 600 (default 120); a command still running goes on, its output is not returned"`
}

type completeInput struct {
	SpaceID   string `json:"space_id" jsonschema:"the space's ID"`
	SessionID string `json:"session_id" jsonschema:"the session's ID"`
	Code      string `json:"code" jsonschema:"the code to complete, e.g. df[\" or pd.read_"`
	CursorPos *int   `json:"cursor_pos,omitempty" jsonschema:"where to complete, in characters (default: the end of code)"`
}

// maxImages is the most images (charts) run_cell returns for one cell.
const maxImages = 4

func (t *tools) registerSessions(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_sessions", Annotations: readOnly("List sessions"),
		Description: "The space's open sessions: notebook, mode and status."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/sessions", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "complete_code", Annotations: readOnly("Complete code in a session"),
		Description: "Ask a session's kernel to complete code from its live objects: a DataFrame's columns after df[\", a module's names after np., a function's keyword arguments."},
		func(ctx context.Context, req *mcp.CallToolRequest, in completeInput) (*mcp.CallToolResult, any, error) {
			pos := len([]rune(in.Code))
			if in.CursorPos != nil {
				pos = *in.CursorPos
			}
			k, err := t.connect(ctx, req, in.SpaceID, in.SessionID)
			if err != nil {
				return nil, nil, err
			}
			defer func() { _ = k.Close() }()
			id, err := k.Send("shell", "complete_request", map[string]any{"code": in.Code, "cursor_pos": pos})
			if err != nil {
				return nil, nil, err
			}
			m, err := k.Next(ctx, 30*time.Second, func(m apiclient.KernelMsg) bool {
				return (m.Parent["msg_id"] == id && m.Type() == "complete_reply") || ended(m)
			})
			if err != nil {
				return nil, nil, err
			}
			if ended(m) {
				return nil, nil, fmt.Errorf("the session ended: %v", m.Content["reason"])
			}
			return nil, map[string]any{"matches": m.Content["matches"], "cursor_start": m.Content["cursor_start"], "cursor_end": m.Content["cursor_end"]}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "interrupt_session", Annotations: changes("Interrupt a session's cell", false),
		Description: "Stop the cell running in a session (KeyboardInterrupt). The kernel and its variables stay."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "POST", "/v1/spaces/"+seg(in.SpaceID)+"/sessions/"+seg(in.SessionID)+"/interrupt", nil,
				http.StatusOK, http.StatusAccepted, http.StatusNoContent)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "end_session", Annotations: changes("End a session", true),
		Description: "End a session: its kernel stops and its variables are gone. A read-write session's changed files are written to the space first."},
		func(ctx context.Context, req *mcp.CallToolRequest, in sessionInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "DELETE", "/v1/spaces/"+seg(in.SpaceID)+"/sessions/"+seg(in.SessionID), nil,
				http.StatusOK, http.StatusNoContent)
			return nil, v, err
		})
}

// registerSessionRuns adds the session tools whose descriptions state the
// limits (registerLimited).
func (t *tools) registerSessionRuns(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "open_session", Annotations: changes("Open a session", false),
		Description: "Start (or get) a notebook's live kernel: an interactive session. Then run_cell runs code in it one cell at a time, and the variables stay between cells, " +
			"so a slow step (loading data, training) runs once; run_command runs shell commands in it. Same sandbox as a run: no network, the same limits, only this space's files. " + t.limitsText(true) + " " +
			"A read-write session writes the files its kernel changes back to the space. End it with end_session when done; one left idle with nobody connected ends by itself (30 minutes by default)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in openSessionInput) (*mcp.CallToolResult, any, error) {
			mode := "read-write"
			if in.ReadOnly {
				mode = "read-only"
			}
			body := map[string]string{"notebook": in.Notebook, "mode": mode}
			if in.Environment != "" {
				body["environment"] = in.Environment
			}
			v, _, err := t.call(ctx, req, "POST", "/v1/spaces/"+seg(in.SpaceID)+"/sessions", body, http.StatusCreated, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "run_cell", Annotations: changes("Run code in a session", false),
		Description: "Run Python code in a session's kernel and return what it printed, its result (the last expression), the error with its traceback if it failed, and charts as images. " +
			"The session's variables, imports and loaded data stay for the next call. " + outputDirText + " " + t.limitsText(true) + " " + waitText +
			" A cell still running then goes on in the session, and the result says so (status running): that is not an error; its later output is not returned. Run another cell to wait for it (it runs once this one ends), or interrupt_session to stop it."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runCellInput) (*mcp.CallToolResult, any, error) {
			return t.runCell(ctx, req, in.SpaceID, in.SessionID, in.Code, waitFor(in.WaitSeconds))
		})

	mcp.AddTool(s, &mcp.Tool{Name: "run_command", Annotations: changes("Run a shell command in a session", false),
		Description: "Run a shell command (bash) in a session's container, in the space's folder (/space), as its kernel's user: the same sandbox and limits as its cells, nothing more. " +
			fmt.Sprintf("Returns its exit code, and its stdout and stderr (the last %d KiB of each). ", MaxText>>11) + outputDirText + " " + t.limitsText(true) + " " + waitText +
			" A command still running then goes on in the session, and the result says so (status running): that is not an error, but its output is not returned, so send the output of a long command to a file. interrupt_session stops it."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runCommandInput) (*mcp.CallToolResult, any, error) {
			return t.runCommand(ctx, req, in.SpaceID, in.SessionID, in.Command, waitFor(in.WaitSeconds))
		})
}

// outputDirText describes OUTPUT_DIR, for the descriptions.
const outputDirText = "Each call gets a fresh, empty folder named in OUTPUT_DIR (a Python variable and an environment variable): the files left at its top level come back with the result " +
	"(as content, up to the server's limit in all; larger ones are described). It is in the session's /tmp, not in the space: nothing in it is written back, and it stays until the session ends."

// waitFor is a call's wait: wait_seconds, 1 to 600, default 120.
func waitFor(seconds *int) time.Duration {
	wait := 120
	if seconds != nil {
		wait = min(max(*seconds, 1), 600)
	}
	return time.Duration(wait) * time.Second
}

// connect opens the session's channel as the caller.
func (t *tools) connect(ctx context.Context, req *mcp.CallToolRequest, spaceID, sessionID string) (*apiclient.Kernel, error) {
	who, err := t.who(ctx, req)
	if err != nil {
		return nil, err
	}
	k, err := t.o.Client.ConnectSession(ctx, who, seg(spaceID), seg(sessionID))
	if err != nil {
		return nil, fmt.Errorf("%w (is the session still open? list_sessions shows the open ones)", err)
	}
	return k, nil
}

func ended(m apiclient.KernelMsg) bool {
	return m.Channel == "bridge" && m.Content["status"] == "ended"
}

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

// runCell runs code and gathers its output until the kernel is idle again,
// and the files it left in its OUTPUT_DIR.
func (t *tools) runCell(ctx context.Context, req *mcp.CallToolRequest, spaceID, sessionID, code string, wait time.Duration) (*mcp.CallToolResult, any, error) {
	k, err := t.connect(ctx, req, spaceID, sessionID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = k.Close() }()
	e, err := execute(ctx, k, map[string]any{"code": code, "silent": false}, "cell-", wait)
	if err != nil {
		return nil, nil, err
	}
	reply, _ := e.reply["status"].(string)
	status := "ok"
	switch {
	case !e.finished:
		status = "running"
	case e.failed:
		status = "error"
	case reply == "aborted":
		// ipykernel skips requests queued when a cell fails or is interrupted.
		status = "aborted"
		e.failed = true
		e.out.WriteString("[not run: the kernel skipped it because the cell before it failed or was interrupted; run it again]\n")
	}
	head, _ := json.Marshal(map[string]any{"status": status, "execution_count": e.count})
	text := string(head) + "\n" + cut(e.out.String(), MaxText, true)
	if !e.finished {
		text += fmt.Sprintf("\n[still running after %s; this is not an error: the cell goes on in the session. Its later output is not returned; "+
			"run another cell to wait for it (it runs once this one ends), or interrupt_session to stop it.", wait)
		if e.outDir != "" {
			text += " Files it writes go to " + e.outDir + ": read them later with run_command."
		}
		text += "]"
	}
	if e.dropped > 0 {
		text += fmt.Sprintf("\n[%d more images not shown]", e.dropped)
	}
	content := []mcp.Content{&mcp.TextContent{Text: text}}
	content = append(content, e.images...)
	if e.finished && e.outDir != "" {
		notes, files := t.collect(ctx, k, t.sessionURI(spaceID, sessionID), e.outDir)
		content[0] = &mcp.TextContent{Text: text + notes}
		content = append(content, files...)
	}
	return &mcp.CallToolResult{IsError: e.failed, Content: content}, nil, nil
}

// sessionURI names a session's files in the content returned (no URL
// fetches them: they are in the session's container).
func (t *tools) sessionURI(spaceID, sessionID string) string {
	return "nbsandbox://spaces/" + seg(spaceID) + "/sessions/" + seg(sessionID) + "/"
}

// runCommand runs a shell command in the session's container, through its
// kernel: the command is passed as data, never as code.
func (t *tools) runCommand(ctx context.Context, req *mcp.CallToolRequest, spaceID, sessionID, command string, wait time.Duration) (*mcp.CallToolResult, any, error) {
	if strings.TrimSpace(command) == "" {
		return nil, nil, fmt.Errorf("command is empty")
	}
	k, err := t.connect(ctx, req, spaceID, sessionID)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = k.Close() }()
	code := withArgs(commandCode, map[string]any{"command": command, "cwd": "/space", "keep": MaxText / 2})
	content := silentRequest(code, "_nbsandbox_command_result")
	e, err := execute(ctx, k, content, "cmd-", wait)
	if err != nil {
		return nil, nil, err
	}
	var r struct {
		ExitCode    *int  `json:"exit_code"`
		StdoutBytes int64 `json:"stdout_bytes"`
		StderrBytes int64 `json:"stderr_bytes"`
	}
	status := "ok"
	switch {
	case !e.finished:
		status = "running"
	case e.failed:
		status = "error"
	default:
		if err := expression(e.reply, &r); err != nil {
			status = "error"
			e.failed = true
			fmt.Fprintf(&e.out, "%v\n", err)
		}
	}
	head, _ := json.Marshal(map[string]any{"status": status, "exit_code": r.ExitCode})
	var text strings.Builder
	text.Write(head)
	section := func(name, s string, total int64) {
		if s == "" && total == 0 {
			return
		}
		fmt.Fprintf(&text, "\n[%s]\n", name)
		if shown := int64(len(s)); total > shown {
			fmt.Fprintf(&text, "[%d earlier bytes not shown]\n", total-shown)
		}
		text.WriteString(s)
	}
	switch status {
	case "ok":
		section("stdout", e.stdout.String(), r.StdoutBytes)
		section("stderr", e.stderr.String(), r.StderrBytes)
	case "error":
		text.WriteString("\n" + cut(e.out.String(), MaxText, true))
	}
	if !e.finished {
		fmt.Fprintf(&text, "\n[still running after %s; this is not an error: the command goes on in the session, but its output is not returned. "+
			"interrupt_session stops it. For a long command, send its output to a file and read that later.", wait)
		if e.outDir != "" {
			text.WriteString(" Files it writes go to " + e.outDir + ".")
		}
		text.WriteString("]")
	}
	result := []mcp.Content{&mcp.TextContent{Text: text.String()}}
	if e.finished && e.outDir != "" {
		notes, files := t.collect(ctx, k, t.sessionURI(spaceID, sessionID), e.outDir)
		result[0] = &mcp.TextContent{Text: text.String() + notes}
		result = append(result, files...)
	}
	return &mcp.CallToolResult{IsError: e.failed, Content: result}, nil, nil
}
