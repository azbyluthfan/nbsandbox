// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"bytes"
	"encoding/json"
	"errors"
	"path"
	"strings"
	"unicode/utf8"
)

// Tags of the cells ScriptNotebook adds around a script.
const (
	ScriptPreludeTag = "nbsandbox-script"        // sets __file__, sys.argv and sys.path
	ScriptSourceTag  = "nbsandbox-script-source" // the script, verbatim
)

// IsScript reports whether p names a Python script (.py), which runs as
// a notebook would: see ScriptNotebook.
func IsScript(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), ".py")
}

// IsRunnable reports whether p names a file a run executes: a notebook
// (.ipynb) or a Python script (.py).
func IsRunnable(p string) bool {
	return strings.HasSuffix(strings.ToLower(p), ".ipynb") || IsScript(p)
}

// ScriptNotebook wraps the Python script at p (its path in the space) as
// the nbformat 4 notebook a run executes, so a script runs exactly where a
// notebook does:
//
//  1. an empty code cell tagged parameters: papermill puts the run's
//     parameters, as globals, after it;
//  2. a prelude tagged nbsandbox-script: __file__ is /space/<p>, sys.argv is
//     [__file__], and the script's folder is first on sys.path, as for
//     python <p>;
//  3. the script, verbatim, in one cell tagged nbsandbox-script-source: a
//     traceback's line in that cell is the script's line.
//
// metadata.nbsandbox.script names the script, for the runner to report a
// failure by its line. The source must be UTF-8 (a leading byte-order mark
// is dropped).
func ScriptNotebook(p string, src []byte) ([]byte, error) {
	src = bytes.TrimPrefix(src, []byte("\xef\xbb\xbf"))
	if !utf8.Valid(src) {
		return nil, errors.New("a Python script must be UTF-8 text")
	}
	file := "/space/" + p
	quote := func(s string) string {
		b, _ := json.Marshal(s) // a JSON string is a valid Python string literal
		return string(b)
	}
	prelude := strings.Join([]string{
		"# nbsandbox runs " + strings.ReplaceAll(p, "\n", " ") + " as a script",
		"__file__ = " + quote(file),
		"__import__(\"sys\").argv = [__file__]", // no import statement: no name left behind, none for checkers to read
		"__import__(\"sys\").path.insert(0, " + quote(path.Dir(file)) + ")",
	}, "\n")
	type cell struct {
		CellType       string `json:"cell_type"`
		ExecutionCount *int   `json:"execution_count"`
		ID             string `json:"id"`
		Metadata       struct {
			Tags []string `json:"tags"`
		} `json:"metadata"`
		Outputs []any  `json:"outputs"`
		Source  string `json:"source"`
	}
	code := func(id, tag, source string) cell {
		c := cell{CellType: "code", ID: id, Outputs: []any{}, Source: source}
		c.Metadata.Tags = []string{tag}
		return c
	}
	nb := map[string]any{
		"cells": []cell{
			code("parameters", "parameters", ""),
			code("nbsandbox-script", ScriptPreludeTag, prelude),
			code("script", ScriptSourceTag, string(src)),
		},
		"metadata": map[string]any{
			"kernelspec":    map[string]string{"display_name": "Python 3", "language": "python", "name": "python3"},
			"language_info": map[string]string{"name": "python"},
			"nbsandbox":     map[string]string{"script": p},
		},
		"nbformat":       4,
		"nbformat_minor": 5,
	}
	return json.Marshal(nb)
}
