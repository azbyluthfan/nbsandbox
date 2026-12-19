// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"fmt"
	"mime/multipart"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Inputs. Fields without omitempty are required; the jsonschema tag is the
// description an agent sees.

type noInput struct{}

type spaceInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID (from list_spaces or create_space)"`
}

type createSpaceInput struct {
	Name         string `json:"name" jsonschema:"a name for the space"`
	ExpiresAfter string `json:"expires_after,omitempty" jsonschema:"delete the space once it has gone unused this long, e.g. 24h or 72h (1h at least); 0 for never; default: the server's (usually never)"`
	Image        string `json:"image,omitempty" jsonschema:"the runner image its runs and sessions use, a name from list_images; default: the runner image (default)"`
}

type writeFileInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID"`
	Path    string `json:"path" jsonschema:"the file's path in the space; folders are created as needed; an existing file is replaced"`
	Content string `json:"content" jsonschema:"the file's text; for a notebook, its nbformat 4 JSON"`
}

type runNotebookInput struct {
	SpaceID     string         `json:"space_id" jsonschema:"the space's ID"`
	Notebook    string         `json:"notebook" jsonschema:"path of the notebook (.ipynb) or Python script (.py) in the space"`
	Parameters  map[string]any `json:"parameters,omitempty" jsonschema:"values for the notebook's parameters cell (any JSON)"`
	ReadOnly    bool           `json:"read_only,omitempty" jsonschema:"mount the space read-only, so the run can't change its files"`
	WaitSeconds *int           `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result, 0 to 600 (default 120); if the run is still going, call get_run_result later"`
	Environment string         `json:"environment,omitempty" jsonschema:"the space environment its connections' names are read in, e.g. dev or prod (default: the space's default)"`
}

type runInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID"`
	RunID   string `json:"run_id" jsonschema:"the run's ID"`
}

type runResultInput struct {
	SpaceID     string `json:"space_id" jsonschema:"the space's ID"`
	RunID       string `json:"run_id" jsonschema:"the run's ID"`
	WaitSeconds *int   `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the run to finish, 0 to 600 (default 120)"`
}

type runLogInput struct {
	SpaceID   string `json:"space_id" jsonschema:"the space's ID"`
	RunID     string `json:"run_id" jsonschema:"the run's ID"`
	TailBytes int    `json:"tail_bytes,omitempty" jsonschema:"how much of the end of the log to return (default and most: 65536)"`
}

type artifactInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID"`
	RunID   string `json:"run_id" jsonschema:"the run's ID"`
	Path    string `json:"path" jsonschema:"the artifact's path, from list_artifacts"`
}

type functionInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID"`
	Name    string `json:"name" jsonschema:"the function's name"`
}

type invokeInput struct {
	SpaceID     string         `json:"space_id" jsonschema:"the space's ID"`
	Name        string         `json:"name" jsonschema:"the function's name"`
	Version     int            `json:"version,omitempty" jsonschema:"a published version (default: the latest)"`
	Parameters  map[string]any `json:"parameters,omitempty" jsonschema:"the function's input, matching its contract (get_function)"`
	WaitSeconds *int           `json:"wait_seconds,omitempty" jsonschema:"how long to wait for the result, 0 to 600 (default 120)"`
	Environment string         `json:"environment,omitempty" jsonschema:"the space environment its connections' names are read in, e.g. dev or prod (default: the space's default)"`
}

type scheduleInput struct {
	SpaceID string `json:"space_id" jsonschema:"the space's ID"`
	Name    string `json:"name" jsonschema:"the schedule's name, from list_schedules"`
}

func readOnly(title string) *mcp.ToolAnnotations {
	no := false
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, OpenWorldHint: &no}
}

func changes(title string, destructive bool) *mcp.ToolAnnotations {
	no := false
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &destructive, OpenWorldHint: &no}
}

func (t *tools) register(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "nbsandbox_runtime", Annotations: readOnly("Runtime and packages"),
		Description: "The Python version, installed packages and per-run limits (memory, CPUs, time, disk) of the runner every notebook runs in. Runs have no network: a package not listed here can't be installed. Among them, for building files to return as artifacts: python-pptx (decks), python-docx (Word), openpyxl and xlsxwriter (Excel), reportlab (PDF), pypdf, matplotlib and seaborn (charts), altair (interactive charts: chart.save(\"chart.html\", inline=True) for one self-contained page, .png, .svg or .pdf for documents)."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/runtime", nil, http.StatusOK)
			if m, ok := v.(map[string]any); ok {
				delete(m, "modules") // the package list says the same, shorter
				delete(m, "completions")
			}
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_images", Annotations: readOnly("List runner images"),
		Description: "The runner images a space can run in, as the operator offers them: default (the runner image above) and others built on it " +
			"with more software (system tools, fonts, packages). Each says whether the caller may use it (usable), whether it is ready, its Python " +
			"version and how many packages it has. Pick one with create_space's image; a space on an image other than default takes no requirements.txt."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/images", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_spaces", Annotations: readOnly("List spaces"),
		Description: "The caller's spaces and those shared with them, each with the caller's role (read, write or owner) and its creator (owner): each holds files (notebooks, data) and the runs made from them. " +
			"A space with expires_after is deleted at expires_at unless it is used before then."},
		func(ctx context.Context, req *mcp.CallToolRequest, _ noInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "create_space", Annotations: changes("Create a space", false),
		Description: "Create a new, empty space and return it (its id is what the other tools take as space_id). " +
			"With expires_after, nbsandbox deletes the space once it has gone unused that long (runs, sessions and file changes are use): " +
			"for a space that belongs to one conversation or task."},
		func(ctx context.Context, req *mcp.CallToolRequest, in createSpaceInput) (*mcp.CallToolResult, any, error) {
			body := map[string]string{"name": in.Name}
			if in.ExpiresAfter != "" {
				body["expires_after"] = in.ExpiresAfter
			}
			if in.Image != "" {
				body["image"] = in.Image
			}
			v, _, err := t.call(ctx, req, "POST", "/v1/spaces", body, http.StatusCreated)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "delete_space", Annotations: changes("Delete a space", true),
		Description: "Delete a space with all its files, runs, functions and schedules, for good (owners only). " +
			"Refused while a run is queued or running in it; open sessions in it are ended."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "DELETE", "/v1/spaces/"+seg(in.SpaceID), nil, http.StatusNoContent)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_files", Annotations: readOnly("List files"),
		Description: "The space's files and folders, with sizes and versions."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/files", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "write_file", Annotations: changes("Write a file", true),
		Description: "Write a text file into the space (a notebook as nbformat 4 JSON, a CSV, a Python module), replacing a file with the same path. Notebooks must be Python notebooks."},
		func(ctx context.Context, req *mcp.CallToolRequest, in writeFileInput) (*mcp.CallToolResult, any, error) {
			v, err := t.upload(ctx, req, in.SpaceID, in.Path, []byte(in.Content))
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_run_result", Annotations: readOnly("Get a run's result"),
		Description: "Wait for a run to finish (up to wait_seconds) and return its result: status, error and the notebook's output. If it is still going, returns the run as it is."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runResultInput) (*mcp.CallToolResult, any, error) {
			out, err := t.waitResult(ctx, req, in.SpaceID, in.RunID, in.WaitSeconds)
			return nil, out, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_run", Annotations: readOnly("Get a run"),
		Description: "A run's details now: status, timing, resource usage, error, without waiting."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/runs/"+seg(in.RunID), nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_runs", Annotations: readOnly("List runs"),
		Description: "The space's runs, newest first."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/runs", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_run_log", Annotations: readOnly("Get a run's log"),
		Description: "The end of a run's log: what its cells printed, and nbsandbox's own lines about the run (start, cells, finish)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runLogInput) (*mcp.CallToolResult, any, error) {
			body, err := t.text(ctx, req, "/v1/spaces/"+seg(in.SpaceID)+"/runs/"+seg(in.RunID)+"/log")
			if err != nil {
				return nil, nil, err
			}
			n := in.TailBytes
			if n <= 0 || n > MaxText {
				n = MaxText
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: cut(body, n, true)}}}, nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "cancel_run", Annotations: changes("Cancel a run", true),
		Description: "Stop a queued or running run. Its partial output is kept."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "POST", "/v1/spaces/"+seg(in.SpaceID)+"/runs/"+seg(in.RunID)+"/cancel", nil, http.StatusAccepted, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_artifacts", Annotations: readOnly("List a run's artifacts"),
		Description: "The files a run wrote to its artifacts folder (charts, CSVs, models)."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/runs/"+seg(in.RunID)+"/artifacts", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_functions", Annotations: readOnly("List functions"),
		Description: "The space's published functions: notebooks callable with an input and an output contract."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/functions", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_function", Annotations: readOnly("Get a function's contract"),
		Description: "A function's input and output schemas (JSON Schema) for its latest version: what invoke_function's parameters must look like."},
		func(ctx context.Context, req *mcp.CallToolRequest, in functionInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/functions/"+seg(in.Name)+"/contract", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_schedules", Annotations: readOnly("List schedules"),
		Description: "The space's schedules: what each runs (a notebook or a function, with its parameters), when (cron and time zone, next fire times), " +
			"whether it is on or paused (and why), and its last fire. Its runs act as its creator. Read-only: schedules are made in the API or the web UI."},
		func(ctx context.Context, req *mcp.CallToolRequest, in spaceInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/schedules", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_schedule_fires", Annotations: readOnly("List a schedule's fires"),
		Description: "A schedule's fires, newest first: each fire time, its outcome (started with its run_id and run_status, skipped or refused with the reason, " +
			"or pending). Use get_run or get_run_result on a run_id."},
		func(ctx context.Context, req *mcp.CallToolRequest, in scheduleInput) (*mcp.CallToolResult, any, error) {
			v, _, err := t.call(ctx, req, "GET", "/v1/spaces/"+seg(in.SpaceID)+"/schedules/"+seg(in.Name)+"/fires", nil, http.StatusOK)
			return nil, v, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "invoke_function", Annotations: changes("Invoke a function", false),
		Description: "Call a published function with parameters and wait for its result. Function calls never change the space's files."},
		func(ctx context.Context, req *mcp.CallToolRequest, in invokeInput) (*mcp.CallToolResult, any, error) {
			p := "/v1/spaces/" + seg(in.SpaceID) + "/functions/" + seg(in.Name)
			if in.Version > 0 {
				p += fmt.Sprintf("/versions/%d", in.Version)
			}
			body := map[string]any{}
			if in.Parameters != nil {
				body["parameters"] = in.Parameters
			}
			if in.Environment != "" {
				body["environment"] = in.Environment
			}
			v, _, err := t.call(ctx, req, "POST", p+"/invoke", body, http.StatusCreated, http.StatusOK)
			if err != nil {
				return nil, nil, err
			}
			id, _ := v.(map[string]any)["id"].(string)
			if id == "" {
				return nil, v, nil
			}
			out, err := t.waitResult(ctx, req, in.SpaceID, id, in.WaitSeconds)
			return nil, out, err
		})

	t.registerFiles(s)
	t.registerSessions(s)
	t.registerLimited(s)
}

// waitText is the wait cap, for the run tools' descriptions.
const waitText = "This call waits up to wait_seconds (default 120, at most 600)."

// registerLimited adds the tools whose descriptions state the limits; it
// runs again, replacing them, once the limits are known.
func (t *tools) registerLimited(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "run_notebook", Annotations: changes("Run a notebook", false),
		Description: "Run a notebook of the space in a fresh sandbox, with parameters, and wait for its result: the status, the error with the failing cell if it failed, the value it returned with nbsandbox.output(...), and what it wrote through writable connections (writes). " +
			"A Python script (.py) runs the same way: its parameters are globals set before it starts (or read them with nbsandbox.parameters()), and a failure names its line. " +
			"A run works on a copy of the space; its changes to the files are written back when it ends (unless read_only). Files it writes under its artifacts folder are listed by list_artifacts. " +
			t.limitsText(false) + " " + waitText + " If the run isn't finished by then, the result says so (finished: false): that is not an error; call get_run_result to keep waiting."},
		func(ctx context.Context, req *mcp.CallToolRequest, in runNotebookInput) (*mcp.CallToolResult, any, error) {
			body := map[string]any{"notebook": in.Notebook}
			if in.Parameters != nil {
				body["parameters"] = in.Parameters
			}
			if in.ReadOnly {
				body["space"] = "read-only"
			}
			if in.Environment != "" {
				body["environment"] = in.Environment
			}
			v, _, err := t.call(ctx, req, "POST", "/v1/spaces/"+seg(in.SpaceID)+"/runs", body, http.StatusCreated, http.StatusOK)
			if err != nil {
				return nil, nil, err
			}
			id, _ := v.(map[string]any)["id"].(string)
			if id == "" {
				return nil, v, nil
			}
			out, err := t.waitResult(ctx, req, in.SpaceID, id, in.WaitSeconds)
			return nil, out, err
		})

	t.registerSessionRuns(s)
}

// waitResult waits for the run's result, in steps of the API's longest
// wait (60 s), up to the asked time.
func (t *tools) waitResult(ctx context.Context, req *mcp.CallToolRequest, spaceID, runID string, waitSeconds *int) (any, error) {
	total := 120
	if waitSeconds != nil {
		total = min(max(*waitSeconds, 0), 600)
	}
	deadline := time.Now().Add(time.Duration(total) * time.Second)
	base := "/v1/spaces/" + seg(spaceID) + "/runs/" + seg(runID)
	for {
		left := max(int(time.Until(deadline).Seconds()), 0)
		v, code, err := t.call(ctx, req, "GET", fmt.Sprintf("%s/result?wait=%ds", base, min(left, 60)),
			nil, http.StatusOK, http.StatusAccepted, http.StatusConflict)
		if err != nil {
			return nil, err
		}
		if code == http.StatusOK {
			out := map[string]any{"run_id": runID, "finished": true, "result": v}
			// What it wrote through writable connections (docs/connect/writes.md).
			if run, _, err := t.call(ctx, req, "GET", base, nil, http.StatusOK); err == nil {
				if m, ok := run.(map[string]any); ok && m["writes"] != nil {
					out["writes"] = m["writes"]
				}
			}
			return out, nil
		}
		if left == 0 || ctx.Err() != nil {
			run, _, err := t.call(ctx, req, "GET", base, nil, http.StatusOK)
			if err != nil {
				return nil, err
			}
			return map[string]any{"run_id": runID, "finished": false, "run": run,
				"note": "still running (not an error: the run goes on): call get_run_result to keep waiting, get_run_log to follow it, or cancel_run to stop it"}, nil
		}
	}
}

// upload writes one file, creating its folder.
func (t *tools) upload(ctx context.Context, req *mcp.CallToolRequest, spaceID, p string, content []byte) (any, error) {
	who, err := t.who(ctx, req)
	if err != nil {
		return nil, err
	}
	clean := strings.Trim(path.Clean("/"+p), "/")
	dir, name := path.Split(clean)
	if name == "" {
		return nil, fmt.Errorf("path %q names no file", p)
	}
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	w, err := mw.CreateFormFile("file", name)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(content); err != nil {
		return nil, err
	}
	if err := mw.Close(); err != nil {
		return nil, err
	}
	q := ""
	if dir = strings.Trim(dir, "/"); dir != "" {
		q = "?folder=" + filePath(dir)
	}
	r, err := t.o.Client.Do(ctx, who, "POST", "/v1/spaces/"+seg(spaceID)+"/files"+q, &buf, map[string]string{"Content-Type": mw.FormDataContentType()})
	if err != nil {
		return nil, err
	}
	if r.Code != http.StatusCreated {
		return nil, apiError(r)
	}
	var v any
	if err := r.JSON(&v); err != nil {
		return nil, err
	}
	return v, nil
}
