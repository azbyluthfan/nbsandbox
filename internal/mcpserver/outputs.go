// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/azbyluthfan/nbsandbox/internal/apiclient"
)

// OUTPUT_DIR: each run_cell and run_command gets a fresh, empty folder in
// the session's /tmp, named in OUTPUT_DIR (an environment variable, and a
// Python variable), and the files it leaves at the folder's top level come
// back with its result. The folder is not in the space, so nothing in it is
// written back; it stays until the session ends.
//
// It all goes through the kernel, as code any cell could run: a silent
// request (no output, no execution count, like the web UI's variables
// panel) makes the folder before the cell, and silent requests list and
// read it after, their answers in user_expressions. Arguments are passed as
// base64-encoded JSON, never as Python source. A reply must stay under the
// session's message limit (sessions.max_message, at least 64 KiB, plus 64
// KiB), so files are read in chunks, a few requests at a time.

// outChunk is how much of a file one request reads (as base64, a third
// more: about 33 KB a reply, well under 64 KiB); outWindow is how many
// reads are asked for at once. Under gVisor, eight replies of 64 KiB asked
// for at once never arrived while the session carried on (the weekly run of
// 2026-12-17); smaller replies, fewer at a time, keep clear of it.
var (
	outChunk  = 24 << 10
	outWindow = 2
)

// maxOutFiles is the most files of one OUTPUT_DIR listed.
const maxOutFiles = 100

// helperCode runs one helper operation in the kernel, leaving its answer
// (JSON) in _nbsandbox_mcp_out for user_expressions. Its names start with
// "_", so the variables panel never lists them.
const helperCode = `def _nbsandbox_mcp(a):
    import base64, os, tempfile
    op = a["op"]
    if op == "prepare":
        run_dir = os.environ.get("NBSANDBOX_RUN_DIR") or os.path.join(tempfile.gettempdir(), "nbsandbox-session")
        base = os.path.join(run_dir, "out")
        os.makedirs(base, exist_ok=True)
        d = tempfile.mkdtemp(prefix=a["prefix"], dir=base)
        os.environ["OUTPUT_DIR"] = d
        get_ipython().user_ns["OUTPUT_DIR"] = d
        return {"dir": d}
    if op == "list":
        files, more = [], 0
        with os.scandir(a["dir"]) as it:
            for e in it:
                try:
                    e.name.encode("utf-8")
                    if not e.is_file():
                        continue
                    size = e.stat().st_size
                except (OSError, UnicodeError):
                    continue
                if len(files) < a["max"]:
                    files.append({"name": e.name, "size": size})
                else:
                    more += 1
        files.sort(key=lambda f: f["name"])
        return {"files": files, "more": more}
    if op == "read":
        name = a["name"]
        if name in ("", ".", "..") or os.path.basename(name) != name:
            raise ValueError("not a file name: %r" % name)
        with open(os.path.join(a["dir"], name), "rb") as f:
            f.seek(a["offset"])
            return {"data": base64.b64encode(f.read(a["size"])).decode("ascii")}
    raise ValueError("unknown operation %r" % op)


def _nbsandbox_mcp_run(b):
    import base64, json
    try:
        r = _nbsandbox_mcp(json.loads(base64.b64decode(b).decode("utf-8")))
    except Exception as e:
        r = {"error": "%s: %s" % (type(e).__name__, e)}
    return json.dumps(r)


class _NbsandboxJSON(str):
    def __repr__(self):
        return str(self)


_nbsandbox_mcp_out = _NbsandboxJSON(_nbsandbox_mcp_run("ARGS"))
del _nbsandbox_mcp, _nbsandbox_mcp_run, _NbsandboxJSON
`

// commandCode runs a shell command (bash if the image has it) in the
// space's folder, with its output in temporary files, so a command that
// prints gigabytes doesn't fill the kernel's memory; the end of each
// stream is printed to the kernel's own stdout and stderr, and the exit
// code is left in _nbsandbox_command_result.
const commandCode = `def _nbsandbox_command(b):
    import base64, json, os, subprocess, sys, tempfile
    a = json.loads(base64.b64decode(b).decode("utf-8"))
    cwd = a["cwd"] if os.path.isdir(a["cwd"]) else None
    shell = "/bin/bash" if os.path.exists("/bin/bash") else None
    r = {}
    with tempfile.TemporaryFile() as out, tempfile.TemporaryFile() as err:
        p = subprocess.run(a["command"], shell=True, executable=shell, cwd=cwd, stdin=subprocess.DEVNULL, stdout=out, stderr=err)
        r["exit_code"] = p.returncode
        for name, f, stream in (("stdout", out, sys.stdout), ("stderr", err, sys.stderr)):
            size = f.seek(0, 2)
            r[name + "_bytes"] = size
            f.seek(max(0, size - a["keep"]))
            data = f.read()
            if data:
                stream.write(data.decode("utf-8", "replace"))
                stream.flush()
    return json.dumps(r)


class _NbsandboxJSON(str):
    def __repr__(self):
        return str(self)


try:
    _nbsandbox_command_result = _NbsandboxJSON(_nbsandbox_command("ARGS"))
finally:
    del _nbsandbox_command, _NbsandboxJSON
`

// withArgs puts args into code, as base64-encoded JSON: the only thing
// substituted into it, and only [A-Za-z0-9+/=].
func withArgs(code string, args map[string]any) string {
	b, _ := json.Marshal(args)
	return strings.Replace(code, `"ARGS"`, `"`+base64.StdEncoding.EncodeToString(b)+`"`, 1)
}

// silentRequest is an execute_request that leaves no trace in the
// notebook: no output of its own, no execution count, no history.
func silentRequest(code string, expr string) map[string]any {
	return map[string]any{"code": code, "silent": true, "store_history": false, "allow_stdin": false, "stop_on_error": false,
		"user_expressions": map[string]any{"v": expr}}
}

func helperRequest(args map[string]any) map[string]any {
	return silentRequest(withArgs(helperCode, args), "_nbsandbox_mcp_out")
}

// expression reads user_expressions["v"] of an execute_reply: JSON.
func expression(reply map[string]any, v any) error {
	switch s, _ := reply["status"].(string); s {
	case "ok":
	case "aborted":
		return errors.New("the kernel skipped the request (a cell before it failed)")
	default:
		return fmt.Errorf("%v: %v", reply["ename"], reply["evalue"])
	}
	ue, _ := reply["user_expressions"].(map[string]any)
	e, _ := ue["v"].(map[string]any)
	if s, _ := e["status"].(string); s != "ok" {
		return fmt.Errorf("%v: %v", e["ename"], e["evalue"])
	}
	data, _ := e["data"].(map[string]any)
	text, _ := data["text/plain"].(string)
	var errorOnly struct {
		Error string `json:"error"`
	}
	if json.Unmarshal([]byte(text), &errorOnly) == nil && errorOnly.Error != "" {
		return errors.New(errorOnly.Error)
	}
	return json.Unmarshal([]byte(text), v)
}

// helper runs one helper operation and decodes its answer into v. Right
// after a cell fails, the kernel may still skip what comes next (ipykernel
// aborts what is queued): it asks again then.
func helper(ctx context.Context, k *apiclient.Kernel, args map[string]any, v any) error {
	for try := 0; ; try++ {
		id, err := k.Send("shell", "execute_request", helperRequest(args))
		if err != nil {
			return err
		}
		m, err := k.Next(ctx, 30*time.Second, func(m apiclient.KernelMsg) bool {
			return (m.Parent["msg_id"] == id && m.Type() == "execute_reply") || ended(m)
		})
		if err != nil {
			return err
		}
		if ended(m) {
			return fmt.Errorf("the session ended: %v", m.Content["reason"])
		}
		if m.Content["status"] == "aborted" && try < 3 {
			time.Sleep(200 * time.Millisecond)
			continue
		}
		return expression(m.Content, v)
	}
}

// execution is what one execute_request did.
type execution struct {
	out            strings.Builder // what it printed and returned, and its error, in order
	stdout, stderr strings.Builder
	images         []mcp.Content
	dropped        int // images over maxImages
	failed         bool
	finished       bool
	reply          map[string]any // its execute_reply, if it came
	count          any
	outDir         string // its OUTPUT_DIR
}

// execute makes a fresh OUTPUT_DIR, sends the request, and gathers its
// output until the kernel is idle again, or until wait.
func execute(ctx context.Context, k *apiclient.Kernel, content map[string]any, prefix string, wait time.Duration) (*execution, error) {
	prep, err := k.Send("shell", "execute_request", helperRequest(map[string]any{"op": "prepare", "prefix": prefix}))
	if err != nil {
		return nil, err
	}
	id, err := k.Send("shell", "execute_request", content)
	if err != nil {
		return nil, err
	}
	e := &execution{}
	prepared := func(m apiclient.KernelMsg) {
		var v struct {
			Dir string `json:"dir"`
		}
		if expression(m.Content, &v) == nil {
			e.outDir = v.Dir
		}
	}
	addData := func(data map[string]any) {
		if png, ok := data["image/png"].(string); ok {
			if len(e.images) >= maxImages {
				e.dropped++
			} else if b, err := base64.StdEncoding.DecodeString(strings.TrimSpace(png)); err == nil {
				e.images = append(e.images, &mcp.ImageContent{Data: b, MIMEType: "image/png"})
				return
			}
		}
		if text, ok := data["text/plain"].(string); ok {
			e.out.WriteString(text + "\n")
		}
	}
	gotPrep := false
	deadline := time.Now().Add(wait)
	for !e.finished {
		left := time.Until(deadline)
		if left <= 0 {
			break
		}
		m, err := k.Next(ctx, left, func(m apiclient.KernelMsg) bool {
			return m.Parent["msg_id"] == id || m.Parent["msg_id"] == prep || ended(m)
		})
		if err != nil {
			if ctx.Err() == nil && time.Now().After(deadline) {
				break // waited long enough; the cell goes on
			}
			return nil, err
		}
		if ended(m) {
			return nil, fmt.Errorf("the session ended: %v", m.Content["reason"])
		}
		if m.Parent["msg_id"] == prep {
			if m.Type() == "execute_reply" {
				prepared(m)
				gotPrep = true
			}
			continue
		}
		data, _ := m.Content["data"].(map[string]any)
		switch m.Type() {
		case "execute_input":
			e.count = m.Content["execution_count"]
		case "stream":
			text, _ := m.Content["text"].(string)
			e.out.WriteString(text)
			if m.Content["name"] == "stderr" {
				e.stderr.WriteString(text)
			} else {
				e.stdout.WriteString(text)
			}
		case "execute_result", "display_data":
			addData(data)
		case "error":
			e.failed = true
			var tb []string
			if l, ok := m.Content["traceback"].([]any); ok {
				for _, x := range l {
					s, _ := x.(string)
					tb = append(tb, ansi.ReplaceAllString(s, ""))
				}
			}
			fmt.Fprintf(&e.out, "%v: %v\n%s\n", m.Content["ename"], m.Content["evalue"], strings.Join(tb, "\n"))
		case "execute_reply":
			e.reply = m.Content
		case "status":
			e.finished = m.Content["execution_state"] == "idle"
		}
	}
	// Replies come on another channel than the idle status: they can follow it.
	for e.finished && (e.reply == nil || !gotPrep) {
		m, err := k.Next(ctx, 2*time.Second, func(m apiclient.KernelMsg) bool {
			return (m.Parent["msg_id"] == id || m.Parent["msg_id"] == prep) && m.Type() == "execute_reply"
		})
		if err != nil {
			break
		}
		if m.Parent["msg_id"] == prep {
			prepared(m)
			gotPrep = true
		} else {
			e.reply = m.Content
		}
	}
	if s, _ := e.reply["status"].(string); s == "error" && !e.failed {
		// No error message came (silent requests, a cell interrupted as it started).
		e.failed = true
		fmt.Fprintf(&e.out, "%v: %v\n", e.reply["ename"], e.reply["evalue"])
	}
	return e, nil
}

// outFile is a file in an OUTPUT_DIR.
type outFile struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
}

// collect returns the files at the top level of dir: their content up to
// the embedding limit in all, and a note on each one too large.
func (t *tools) collect(ctx context.Context, k *apiclient.Kernel, uriBase, dir string) (string, []mcp.Content) {
	var list struct {
		Files []outFile `json:"files"`
		More  int       `json:"more"`
	}
	if err := helper(ctx, k, map[string]any{"op": "list", "dir": dir, "max": maxOutFiles}, &list); err != nil {
		return fmt.Sprintf("\n[OUTPUT_DIR %s couldn't be read: %v]", dir, err), nil
	}
	if len(list.Files) == 0 {
		return "", nil
	}
	budget := t.maxEmbed()
	var notes strings.Builder
	var content []mcp.Content
	fmt.Fprintf(&notes, "\n[OUTPUT_DIR %s: %d files", dir, len(list.Files)+list.More)
	if list.More > 0 {
		fmt.Fprintf(&notes, ", the first %d by name returned or described", len(list.Files))
	}
	notes.WriteString("]")
	for _, f := range list.Files {
		where := dir + "/" + f.Name
		if f.Size > budget {
			fmt.Fprintf(&notes, "\n%s: %s, over what is left of the %s this server returns: not returned. It stays at %s in the session until the session ends: "+
				"read it with run_cell or run_command, or copy it into /space to keep it (a read-write session writes it back to the space).",
				f.Name, bytesText(f.Size), bytesText(t.maxEmbed()), where)
			continue
		}
		b, err := readOut(ctx, k, dir, f.Name, f.Size)
		if err != nil {
			fmt.Fprintf(&notes, "\n%s: couldn't be read: %v", f.Name, err)
			continue
		}
		budget -= int64(len(b))
		uri := uriBase + strings.TrimPrefix(where, "/")
		if text, ok := textOf(b, false); ok && !images[mimeType(f.Name)] {
			content = append(content, &mcp.TextContent{Text: fmt.Sprintf("%s: text (%s, %s), returned as an embedded resource", f.Name, mimeType(f.Name), bytesText(int64(len(b))))},
				&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: uri, MIMEType: mimeType(f.Name), Text: text}})
			continue
		}
		content = append(content, blobContent(f.Name, uri, b)...)
	}
	return notes.String(), content
}

// readOut reads a file of an OUTPUT_DIR in chunks, outWindow at a time.
func readOut(ctx context.Context, k *apiclient.Kernel, dir, name string, size int64) ([]byte, error) {
	buf := make([]byte, 0, size)
	var queue []string
	var off int64
	send := func() error {
		id, err := k.Send("shell", "execute_request", helperRequest(map[string]any{"op": "read", "dir": dir, "name": name, "offset": off, "size": outChunk}))
		if err != nil {
			return err
		}
		off += int64(outChunk)
		queue = append(queue, id)
		return nil
	}
	for off < size && len(queue) < outWindow {
		if err := send(); err != nil {
			return nil, err
		}
	}
	for len(queue) > 0 {
		id := queue[0]
		queue = queue[1:]
		m, err := k.Next(ctx, 30*time.Second, func(m apiclient.KernelMsg) bool {
			return (m.Parent["msg_id"] == id && m.Type() == "execute_reply") || ended(m)
		})
		if err != nil {
			return nil, err
		}
		if ended(m) {
			return nil, fmt.Errorf("the session ended: %v", m.Content["reason"])
		}
		var v struct {
			Data string `json:"data"`
		}
		if err := expression(m.Content, &v); err != nil {
			return nil, err
		}
		b, err := base64.StdEncoding.DecodeString(v.Data)
		if err != nil {
			return nil, err
		}
		buf = append(buf, b...)
		if off < size {
			if err := send(); err != nil {
				return nil, err
			}
		}
	}
	return buf, nil
}
