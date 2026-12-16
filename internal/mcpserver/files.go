// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Files: reading a text file by lines, editing one in place (a notebook by
// its cells), and returning binary files (images, PDFs, spreadsheets) as
// MCP content.

type readFileInput struct {
	SpaceID   string `json:"space_id" jsonschema:"the space's ID"`
	Path      string `json:"path" jsonschema:"the file's path in the space, e.g. analysis.ipynb or data/input.csv"`
	StartLine *int   `json:"start_line,omitempty" jsonschema:"the first line to return, from 1 (default 1)"`
	EndLine   *int   `json:"end_line,omitempty" jsonschema:"the last line to return, inclusive (default: the last line)"`
}

type editFileInput struct {
	SpaceID   string  `json:"space_id" jsonschema:"the space's ID"`
	Path      string  `json:"path" jsonschema:"the file's path in the space"`
	OldText   string  `json:"old_text,omitempty" jsonschema:"the exact text to replace, whitespace included: it must occur exactly once in the file (with cell: in that cell's source); include enough of the lines around it to make it unique"`
	NewText   string  `json:"new_text,omitempty" jsonschema:"the text to put in its place (empty: old_text is deleted)"`
	Cell      *int    `json:"cell,omitempty" jsonschema:"for a notebook (.ipynb): the cell to edit, by its index in the notebook's cells, from 0. With new_source its whole source is replaced; with old_text the edit is made in its source only"`
	NewSource *string `json:"new_source,omitempty" jsonschema:"with cell: the cell's new source (its code or Markdown), replacing all of it"`
}

// readCap is the most of a file read_file downloads: enough for any text
// worth reading, and for the largest file returned whole.
func (t *tools) readCap() int64 { return max(t.maxEmbed(), 8<<20) }

func (t *tools) registerFiles(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "read_file", Annotations: readOnly("Read a file"),
		Description: fmt.Sprintf("A file of the space. A text file (a notebook's JSON, a CSV, code) is returned as text, %d KiB at most, optionally only lines start_line to end_line; "+
			"a note after it says which lines these are of how many, and the file's version. "+
			"A binary file (an image, a PDF, a spreadsheet) up to %s is returned as content (an image as an image); a larger one as a link to download with your own credentials.",
			MaxText>>10, t.embedText())},
		func(ctx context.Context, req *mcp.CallToolRequest, in readFileInput) (*mcp.CallToolResult, any, error) {
			p := "/v1/spaces/" + seg(in.SpaceID) + "/files/" + filePath(in.Path)
			f, err := t.fetch(ctx, req, p, t.readCap())
			if err != nil {
				return nil, nil, err
			}
			res, err := t.fileResult(in.Path, t.o.Client.BaseURL+p, f, in.StartLine, in.EndLine)
			return res, nil, err
		})

	mcp.AddTool(s, &mcp.Tool{Name: "edit_file", Annotations: changes("Edit a file", true),
		Description: "Change one piece of a text file of the space in place: old_text, which must occur exactly once (the answer says how often it does otherwise), becomes new_text. " +
			"For a notebook (.ipynb), give cell (its index, from 0) and new_source to replace that cell's source, or cell with old_text and new_text to edit within it; the notebook stays valid. " +
			"The file is written only if nobody changed it since it was read; returns a unified diff of the change."},
		func(ctx context.Context, req *mcp.CallToolRequest, in editFileInput) (*mcp.CallToolResult, any, error) {
			text, err := t.editFile(ctx, req, in)
			if err != nil {
				return nil, nil, err
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "read_artifact", Annotations: readOnly("Read an artifact"),
		Description: fmt.Sprintf("An artifact of a run: a text one (CSV, JSON, Markdown) as text, %d KiB at most; a binary one (a chart, a PDF, a spreadsheet) up to %s as content (an image as an image), a larger one as a link to download with your own credentials.",
			MaxText>>10, t.embedText())},
		func(ctx context.Context, req *mcp.CallToolRequest, in artifactInput) (*mcp.CallToolResult, any, error) {
			p := "/v1/spaces/" + seg(in.SpaceID) + "/runs/" + seg(in.RunID) + "/artifacts/" + filePath(in.Path)
			f, err := t.fetch(ctx, req, p, t.readCap())
			if err != nil {
				return nil, nil, err
			}
			res, err := t.fileResult(in.Path, t.o.Client.BaseURL+p, f, nil, nil)
			return res, nil, err
		})
}

// embedText says the embedding limit, for descriptions.
func (t *tools) embedText() string {
	if t.maxEmbed() == 0 {
		return "0 bytes (this server returns none)"
	}
	return bytesText(t.maxEmbed())
}

// bytesText is a size for people: 2 GiB, 512 MiB.
func bytesText(n int64) string {
	switch {
	case n >= 1<<30:
		return trimFloat(float64(n)/(1<<30)) + " GiB"
	case n >= 1<<20:
		return trimFloat(float64(n)/(1<<20)) + " MiB"
	case n >= 1<<10:
		return trimFloat(float64(n)/(1<<10)) + " KiB"
	}
	return fmt.Sprintf("%d bytes", n)
}

func trimFloat(f float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.1f", f), "0"), ".")
}

// fetched is a file from the API, or its start.
type fetched struct {
	body    []byte
	total   int64  // the whole file's size
	version string // its version (ETag), "" if not given
}

func (f fetched) partial() bool { return int64(len(f.body)) < f.total }

// fetch downloads a file, at most limit bytes of it (negative: all).
func (t *tools) fetch(ctx context.Context, req *mcp.CallToolRequest, p string, limit int64) (fetched, error) {
	who, err := t.who(ctx, req)
	if err != nil {
		return fetched{}, err
	}
	var h map[string]string
	if limit >= 0 {
		h = map[string]string{"Range": fmt.Sprintf("bytes=0-%d", max(limit-1, 0))}
	}
	r, err := t.o.Client.Do(ctx, who, "GET", p, nil, h)
	if err == nil && r.Code == http.StatusRequestedRangeNotSatisfiable {
		r, err = t.o.Client.Do(ctx, who, "GET", p, nil, nil) // an empty file has no range
	}
	if err != nil {
		return fetched{}, err
	}
	f := fetched{body: r.Body, total: int64(len(r.Body)), version: strings.Trim(strings.TrimPrefix(r.Header.Get("ETag"), "W/"), `"`)}
	switch r.Code {
	case http.StatusOK:
	case http.StatusPartialContent:
		// Content-Range: bytes 0-N/TOTAL
		cr := r.Header.Get("Content-Range")
		if i := strings.LastIndexByte(cr, '/'); i >= 0 {
			if n, err := strconv.ParseInt(cr[i+1:], 10, 64); err == nil {
				f.total = n
			}
		}
	default:
		return fetched{}, apiError(r)
	}
	return f, nil
}

// fileResult returns a file: text (by lines), or binary content.
func (t *tools) fileResult(name, uri string, f fetched, start, end *int) (*mcp.CallToolResult, error) {
	if body, ok := textOf(f.body, f.partial()); ok {
		content, err := textView(body, f, start, end)
		if err != nil {
			return nil, err
		}
		return &mcp.CallToolResult{Content: content}, nil
	}
	if start != nil || end != nil {
		return nil, fmt.Errorf("%s is a binary file: start_line and end_line are for text", name)
	}
	if f.partial() || f.total > t.maxEmbed() {
		return &mcp.CallToolResult{Content: linkContent(name, uri, f.total, t.maxEmbed())}, nil
	}
	return &mcp.CallToolResult{Content: blobContent(name, uri, f.body)}, nil
}

// textOf returns the body as text, if it is (UTF-8, no NUL bytes). A body
// cut short may end inside a character.
func textOf(b []byte, partial bool) (string, bool) {
	if partial {
		for k := 0; k < utf8.UTFMax && len(b) > 0 && !utf8.Valid(b); k++ {
			b = b[:len(b)-1]
		}
	}
	if !utf8.Valid(b) || bytes.IndexByte(b, 0) >= 0 {
		return "", false
	}
	return string(b), true
}

// splitLines splits text into lines, each with its "\n".
func splitLines(s string) []string {
	if s == "" {
		return nil
	}
	l := strings.SplitAfter(s, "\n")
	if l[len(l)-1] == "" {
		l = l[:len(l)-1]
	}
	return l
}

// textView returns lines start to end of a text (all by default), at most
// MaxText bytes of them, and a note saying which lines they are.
func textView(body string, f fetched, start, end *int) ([]mcp.Content, error) {
	lines := splitLines(body)
	n := len(lines)
	s, e := 1, n
	if start != nil {
		s = *start
	}
	if end != nil {
		e = min(*end, n)
	}
	switch {
	case s < 1:
		return nil, errors.New("start_line counts from 1")
	case n == 0 && (start != nil || end != nil) && s > 1:
		return nil, errors.New("the file is empty")
	case n > 0 && s > n:
		return nil, fmt.Errorf("start_line %d is past the end: the file has %d lines", s, n)
	case end != nil && *end < s:
		return nil, fmt.Errorf("end_line %d is before start_line %d", *end, s)
	}
	var b strings.Builder
	shown := s - 1
	for i := s - 1; i < e; i++ {
		if b.Len()+len(lines[i]) > MaxText {
			if b.Len() == 0 { // one very long line
				b.WriteString(cut(lines[i], MaxText, false))
				shown = i + 1
			}
			break
		}
		b.WriteString(lines[i])
		shown = i + 1
	}
	var note string
	switch {
	case n == 0:
		note = "[an empty file"
	case s == 1 && shown == n:
		note = fmt.Sprintf("[all %d lines", n)
	default:
		note = fmt.Sprintf("[lines %d-%d of %d", s, shown, n)
	}
	if shown < e {
		note += fmt.Sprintf("; the rest is over %d KiB: read on with start_line=%d", MaxText>>10, shown+1)
	}
	if f.partial() {
		note += fmt.Sprintf("; only the first %s of the file's %s were read, so later lines aren't counted", bytesText(int64(len(f.body))), bytesText(f.total))
	}
	if f.version != "" {
		note += "; version " + f.version
	}
	note += "]"
	return []mcp.Content{&mcp.TextContent{Text: b.String()}, &mcp.TextContent{Text: note}}, nil
}

// mimeTypes are the types of files notebooks commonly write; others come
// from the system's table, or are application/octet-stream.
var mimeTypes = map[string]string{
	".png":     "image/png",
	".jpg":     "image/jpeg",
	".jpeg":    "image/jpeg",
	".gif":     "image/gif",
	".webp":    "image/webp",
	".svg":     "image/svg+xml",
	".pdf":     "application/pdf",
	".zip":     "application/zip",
	".gz":      "application/gzip",
	".parquet": "application/vnd.apache.parquet",
	".xlsx":    "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
	".docx":    "application/vnd.openxmlformats-officedocument.wordprocessingml.document",
	".pptx":    "application/vnd.openxmlformats-officedocument.presentationml.presentation",
	".csv":     "text/csv",
	".json":    "application/json",
	".ipynb":   "application/x-ipynb+json",
	".txt":     "text/plain",
	".md":      "text/markdown",
	".html":    "text/html",
	".py":      "text/x-python",
}

func mimeType(name string) string {
	ext := strings.ToLower(path.Ext(name))
	if m, ok := mimeTypes[ext]; ok {
		return m
	}
	if m := mime.TypeByExtension(ext); m != "" {
		return m
	}
	return "application/octet-stream"
}

// images are the types returned as image content, for the model to see.
var images = map[string]bool{"image/png": true, "image/jpeg": true, "image/gif": true, "image/webp": true}

// blobContent returns a file: an image as image content, anything else as
// an embedded resource.
func blobContent(name, uri string, b []byte) []mcp.Content {
	m := mimeType(name)
	if images[m] {
		return []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s: an image (%s, %s)", name, m, bytesText(int64(len(b))))},
			&mcp.ImageContent{Data: b, MIMEType: m}}
	}
	return []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s: a binary file (%s, %s), returned as an embedded resource", name, m, bytesText(int64(len(b))))},
		&mcp.EmbeddedResource{Resource: &mcp.ResourceContents{URI: uri, MIMEType: m, Blob: b}}}
}

// linkContent links a file too large to return.
func linkContent(name, uri string, size, limit int64) []mcp.Content {
	return []mcp.Content{&mcp.TextContent{Text: fmt.Sprintf("%s: %s, over the %s this server returns: not returned. "+
		"Download it from %s with your own nbsandbox credentials (an Authorization header); the link carries none.", name, bytesText(size), bytesText(limit), uri)},
		&mcp.ResourceLink{URI: uri, Name: path.Base(name), MIMEType: mimeType(name), Size: &size}}
}

// editFile makes one edit and writes it if the file is still the version
// read. It returns a diff of the change.
func (t *tools) editFile(ctx context.Context, req *mcp.CallToolRequest, in editFileInput) (string, error) {
	p := "/v1/spaces/" + seg(in.SpaceID) + "/files/" + filePath(in.Path)
	isNotebook := strings.EqualFold(path.Ext(in.Path), ".ipynb")
	switch {
	case in.Cell != nil && !isNotebook:
		return "", errors.New("cell is for notebooks (.ipynb)")
	case in.NewSource != nil && in.Cell == nil:
		return "", errors.New("new_source needs cell, the index of the cell to replace")
	case in.NewSource != nil && in.OldText != "":
		return "", errors.New("give new_source (the whole cell) or old_text and new_text (a piece of it), not both")
	case in.NewSource == nil && in.OldText == "":
		return "", errors.New("old_text is required: the exact text to replace")
	}
	f, err := t.fetch(ctx, req, p, -1)
	if err != nil {
		return "", err
	}
	if f.version == "" {
		return "", errors.New("nbsandbox gave no version for the file: it can't be edited safely")
	}
	old, ok := textOf(f.body, false)
	if !ok {
		return "", fmt.Errorf("%s is a binary file: edit_file changes text", in.Path)
	}

	var updated, diff string
	if in.Cell == nil {
		at, err := findOnce(old, in.OldText, "the file")
		if err != nil {
			return "", err
		}
		updated = old[:at] + in.NewText + old[at+len(in.OldText):]
		if isNotebook && !json.Valid([]byte(updated)) {
			return "", errors.New("the edit would make the notebook invalid JSON: nothing was written. Edit a cell's source with cell instead")
		}
		diff = unifiedDiff(in.Path, in.Path, old, updated, at, len(in.OldText), len(in.NewText))
	} else {
		c, err := cellSource([]byte(old), *in.Cell)
		if err != nil {
			return "", err
		}
		src, at, oldLen, newLen := c.text, 0, len(c.text), 0
		var next string
		if in.NewSource != nil {
			next = *in.NewSource
			newLen = len(next)
		} else {
			at, err = findOnce(src, in.OldText, fmt.Sprintf("cell %d", *in.Cell))
			if err != nil {
				return "", err
			}
			next = src[:at] + in.NewText + src[at+len(in.OldText):]
			oldLen, newLen = len(in.OldText), len(in.NewText)
		}
		enc, err := encodeSource(next, c.raw, []byte(old), c.start)
		if err != nil {
			return "", err
		}
		updated = old[:c.start] + string(enc) + old[c.end:]
		if back, err := cellSource([]byte(updated), *in.Cell); err != nil || back.text != next {
			return "", fmt.Errorf("the edited notebook didn't read back as written (%w): nothing was written", err)
		}
		name := fmt.Sprintf("%s (cell %d, %s)", in.Path, *in.Cell, c.cellType)
		diff = unifiedDiff(name, name, src, next, at, oldLen, newLen)
	}
	if updated == old {
		return "no change: new_text is the same as old_text", nil
	}

	who, err := t.who(ctx, req)
	if err != nil {
		return "", err
	}
	r, err := t.o.Client.Do(ctx, who, "PUT", p, strings.NewReader(updated),
		map[string]string{"If-Match": `"` + f.version + `"`, "Content-Type": "application/octet-stream"})
	if err != nil {
		return "", err
	}
	switch r.Code {
	case http.StatusOK, http.StatusCreated:
	case http.StatusPreconditionFailed:
		return "", fmt.Errorf("%s changed since it was read (version %s, now %s): nothing was written. Read it again and redo the edit",
			in.Path, f.version, strings.Trim(r.Header.Get("ETag"), `"`))
	default:
		return "", apiError(r)
	}
	version := strings.Trim(r.Header.Get("ETag"), `"`)
	return diff + fmt.Sprintf("[written: %s is now version %s]", in.Path, version), nil
}

// findOnce returns where needle is in s, if it is there exactly once.
func findOnce(s, needle, where string) (int, error) {
	switch n := strings.Count(s, needle); n {
	case 1:
		return strings.Index(s, needle), nil
	case 0:
		return 0, fmt.Errorf("old_text isn't in %s (it must match exactly, whitespace and line ends included): nothing was written", where)
	default:
		return 0, fmt.Errorf("old_text occurs %d times in %s: it must occur exactly once. Include more of the lines around it: nothing was written", n, where)
	}
}

// cellInfo is one cell's source in a notebook's JSON.
type cellInfo struct {
	text       string          // the source
	raw        json.RawMessage // its JSON value (a string or a list of lines)
	start, end int             // where raw is in the notebook
	cellType   string
}

// cellSource finds cell i's source in a notebook's JSON, and where its
// value is, so an edit changes only it and the rest stays byte for byte.
func cellSource(nb []byte, i int) (cellInfo, error) {
	var v struct {
		NBFormat int `json:"nbformat"`
		Cells    []struct {
			CellType string          `json:"cell_type"`
			Source   json.RawMessage `json:"source"`
		} `json:"cells"`
	}
	if err := json.Unmarshal(nb, &v); err != nil {
		return cellInfo{}, fmt.Errorf("not a notebook's JSON: %w", err)
	}
	if v.NBFormat != 4 {
		return cellInfo{}, fmt.Errorf("not an nbformat 4 notebook (nbformat %d)", v.NBFormat)
	}
	if i < 0 || i >= len(v.Cells) {
		return cellInfo{}, fmt.Errorf("no cell %d: the notebook has %d cells (counted from 0)", i, len(v.Cells))
	}
	c := cellInfo{cellType: v.Cells[i].CellType}
	text, err := sourceText(v.Cells[i].Source)
	if err != nil {
		return cellInfo{}, fmt.Errorf("cell %d: %w", i, err)
	}
	c.text = text

	dec := json.NewDecoder(bytes.NewReader(nb))
	skip := func() error { var r json.RawMessage; return dec.Decode(&r) }
	if _, err := dec.Token(); err != nil { // {
		return cellInfo{}, err
	}
	for dec.More() {
		k, err := dec.Token()
		if err != nil {
			return cellInfo{}, err
		}
		if k != "cells" {
			if err := skip(); err != nil {
				return cellInfo{}, err
			}
			continue
		}
		if _, err := dec.Token(); err != nil { // [
			return cellInfo{}, err
		}
		for n := 0; n <= i; n++ {
			if n < i {
				if err := skip(); err != nil {
					return cellInfo{}, err
				}
				continue
			}
			if _, err := dec.Token(); err != nil { // {
				return cellInfo{}, err
			}
			for dec.More() {
				key, err := dec.Token()
				if err != nil {
					return cellInfo{}, err
				}
				var raw json.RawMessage
				if err := dec.Decode(&raw); err != nil {
					return cellInfo{}, err
				}
				if key == "source" {
					c.end = int(dec.InputOffset())
					c.start = c.end - len(raw)
					c.raw = raw
					if c.start < 0 || !bytes.Equal(nb[c.start:c.end], raw) {
						return cellInfo{}, errors.New("couldn't find the cell's source in the notebook's text")
					}
					return c, nil
				}
			}
			return cellInfo{}, fmt.Errorf("cell %d has no source", i)
		}
	}
	return cellInfo{}, errors.New("the notebook has no cells")
}

// sourceText is a cell's source: a string, or a list of lines.
func sourceText(raw json.RawMessage) (string, error) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var l []string
	if err := json.Unmarshal(raw, &l); err != nil {
		return "", errors.New("its source is neither text nor a list of lines")
	}
	return strings.Join(l, ""), nil
}

// encodeSource writes a cell's new source in the form and layout of the
// old one (a string, or a list of lines as nbformat writes them).
func encodeSource(src string, old json.RawMessage, nb []byte, start int) ([]byte, error) {
	str := func(s string) []byte {
		var b bytes.Buffer
		e := json.NewEncoder(&b)
		e.SetEscapeHTML(false)
		_ = e.Encode(s)
		return bytes.TrimRight(b.Bytes(), "\n")
	}
	if len(old) > 0 && old[0] == '"' {
		return str(src), nil
	}
	lines := splitLines(src)
	if len(lines) == 0 {
		return []byte("[]"), nil
	}
	enc := make([][]byte, len(lines))
	for i, l := range lines {
		enc[i] = str(l)
	}
	multiline := bytes.Equal(old, []byte("[]")) || bytes.Contains(old, []byte("\n"))
	if !multiline {
		return append(append([]byte("["), bytes.Join(enc, []byte(","))...), ']'), nil
	}
	// The indents: the old list's own, or one more than its key's line.
	lineStart := bytes.LastIndexByte(nb[:start], '\n') + 1
	closeIndent := leadingSpace(nb[lineStart:start])
	elemIndent := append(append([]byte{}, closeIndent...), ' ')
	if i := bytes.IndexByte(old, '\n'); i >= 0 {
		elemIndent = leadingSpace(old[i+1:])
		if j := bytes.LastIndexByte(old, '\n'); j >= 0 {
			closeIndent = leadingSpace(old[j+1:])
		}
	}
	var b bytes.Buffer
	b.WriteString("[\n")
	for i, e := range enc {
		b.Write(elemIndent)
		b.Write(e)
		if i < len(enc)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.Write(closeIndent)
	b.WriteByte(']')
	return b.Bytes(), nil
}

func leadingSpace(b []byte) []byte {
	n := 0
	for n < len(b) && (b[n] == ' ' || b[n] == '\t') {
		n++
	}
	return append([]byte{}, b[:n]...)
}

// unifiedDiff is a diff of one change: the oldLen bytes at "at" in old
// became newLen bytes in updated. Three lines of context, at most MaxText.
func unifiedDiff(oldName, newName, old, updated string, at, oldLen, newLen int) string {
	a, b := splitLines(old), splitLines(updated)
	lineOf := func(text string, pos, n int) int { return min(strings.Count(text[:pos], "\n"), n) }
	s := lineOf(old, at, len(a))
	ea := min(lineOf(old, at+oldLen, len(a))+1, len(a))
	eb := min(lineOf(updated, at+newLen, len(b))+1, len(b))
	s = min(s, ea, eb)
	// Trim lines that didn't change at either end.
	for s < ea && s < eb && a[s] == b[s] {
		s++
	}
	for ea > s && eb > s && a[ea-1] == b[eb-1] {
		ea--
		eb--
	}
	const ctx = 3
	from := max(s-ctx, 0)
	toA := min(ea+ctx, len(a))
	toB := eb + (toA - ea)
	var out strings.Builder
	fmt.Fprintf(&out, "--- %s\n+++ %s\n", oldName, newName)
	fmt.Fprintf(&out, "@@ -%s +%s @@\n", hunkRange(from, toA-from), hunkRange(from, toB-from))
	line := func(prefix, l string) {
		out.WriteString(prefix + strings.TrimSuffix(l, "\n") + "\n")
		if !strings.HasSuffix(l, "\n") {
			out.WriteString("\\ No newline at end of file\n")
		}
	}
	for _, l := range a[from:s] {
		line(" ", l)
	}
	for _, l := range a[s:ea] {
		line("-", l)
	}
	for _, l := range b[s:eb] {
		line("+", l)
	}
	for _, l := range a[ea:toA] {
		line(" ", l)
	}
	return cut(out.String(), MaxText, false) + "\n"
}

// hunkRange is a unified diff's "start,count" (start from 1; 0 if empty).
func hunkRange(from, n int) string {
	if n == 0 {
		return fmt.Sprintf("%d,0", from)
	}
	return fmt.Sprintf("%d,%d", from+1, n)
}
