// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

// Package ui serves the optional web UI's static files: plain HTML, CSS and JavaScript embedded in the binary, with no
// build step and no external resources.
package ui

import (
	"crypto/rand"
	"embed"
	"encoding/base64"
	"io"
	"io/fs"
	"net/http"
	"strings"
)

//go:embed web
var webFS embed.FS

// ContentSecurityPolicy for the UI's files: scripts and styles from this
// origin only, notebook images and image previews as data: URLs, nothing
// else. The only frames are a session's HTML outputs, as data: documents
// (sandboxed, without scripts, with a policy of their own that allows no
// network), and a PDF preview, a blob: URL the UI's own script makes from
// bytes it fetched and checked, typed application/pdf, so the browser's PDF
// viewer shows it (a blob: URL can only be made by script, and the page runs
// none but its own). The rendered notebook of a run opens in its own tab
// under its own sandbox CSP.
const ContentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-src data: blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// pageCSP is the policy for the page itself: as above, plus styles that
// carry this response's nonce. The editor (CodeMirror) adds its base styles
// as a <style> element; it reads the nonce from the page's
// <meta name="csp-nonce"> and tags the element with it. No 'unsafe-inline'.
func pageCSP(nonce string) string {
	return strings.Replace(ContentSecurityPolicy, "style-src 'self'", "style-src 'self' 'nonce-"+nonce+"'", 1)
}

const nonceMeta = `<meta name="csp-nonce" content="">`

// Static returns the handler for the UI's files.
func Static() http.Handler {
	sub, err := fs.Sub(webFS, "web")
	if err != nil {
		panic(err) // the embedded tree is fixed at build time
	}
	index, err := fs.ReadFile(sub, "index.html")
	if err != nil || !strings.Contains(string(index), nonceMeta) {
		panic("web/index.html must contain " + nonceMeta)
	}
	files := http.FileServerFS(sub)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		// same-origin, not no-referrer: under no-referrer a browser sends
		// "Origin: null" on its own POSTs (the Fetch standard), and the
		// sign-in form and the UI's writes are refused for not coming from
		// the UI. same-origin still sends nothing to other sites.
		h.Set("Referrer-Policy", "same-origin")
		h.Set("Cache-Control", "no-cache")
		if r.URL.Path == "/" || r.URL.Path == "/index.html" {
			nonce := newNonce()
			h.Set("Content-Security-Policy", pageCSP(nonce))
			h.Set("Content-Type", "text/html; charset=utf-8")
			h.Set("Cache-Control", "no-store") // a fresh nonce on every load
			page := strings.Replace(string(index), nonceMeta, `<meta name="csp-nonce" content="`+nonce+`">`, 1)
			_, _ = io.WriteString(w, page)
			return
		}
		h.Set("Content-Security-Policy", ContentSecurityPolicy)
		files.ServeHTTP(w, r)
	})
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
