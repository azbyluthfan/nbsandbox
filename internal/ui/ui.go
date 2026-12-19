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
// else. The frames are a session's HTML outputs, as data: documents
// (sandboxed, without scripts, with a policy of their own that allows no
// network); a PDF preview, a blob: URL the UI's own script makes from bytes
// it fetched and checked, typed application/pdf, so the browser's PDF viewer
// shows it (a blob: URL can only be made by script, and the page runs none
// but its own); and the preview frame (frame/preview.html, the only file
// that may be framed: see framePolicy). The rendered notebook of a run opens
// in its own tab under its own sandbox CSP.
const ContentSecurityPolicy = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; " +
	"connect-src 'self'; frame-src 'self' data: blob:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// pageCSP is the policy for the page itself: as above, plus styles that
// carry this response's nonce. The editor (CodeMirror) adds its base styles
// as a <style> element; it reads the nonce from the page's
// <meta name="csp-nonce"> and tags the element with it. No 'unsafe-inline'.
func pageCSP(nonce string) string {
	return strings.Replace(ContentSecurityPolicy, "style-src 'self'", "style-src 'self' 'nonce-"+nonce+"'", 1)
}

// framePolicy is the policy for the preview frame (web/frame/), which shows a
// Markdown or HTML file rendered. It is a sandbox: the frame gets a unique
// origin, so it can't reach the UI's page, its cookies or the API. Scripts
// run (an HTML file's charts need them, inline and evaluating code, as Vega
// does), but nothing can be fetched or sent: no connections, no forms, no
// frames, images and fonts only as data:. The frame's own scripts and styles
// come from the UI's files; they are named by this server's address as well
// as 'self', since in a sandbox the document's own origin is opaque and
// 'self' may match nothing (an http: source also matches https:). Only the
// UI may frame it, named the same way.
func framePolicy(host string) string {
	self := "'self'"
	if validHost(host) {
		self += " http://" + host
	}
	return "sandbox allow-scripts; default-src 'none'; " +
		"script-src " + self + " 'unsafe-inline' 'unsafe-eval'; style-src " + self + " 'unsafe-inline'; " +
		"img-src data: blob:; font-src data:; connect-src 'none'; frame-src 'none'; " +
		"form-action 'none'; base-uri 'none'; frame-ancestors " + self
}

// validHost reports whether a request's Host can go into a policy: a name or
// address and a port, nothing that could end the directive.
func validHost(h string) bool {
	if h == "" || len(h) > 255 {
		return false
	}
	for _, c := range h {
		alnum := c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9'
		if !alnum && !strings.ContainsRune(".-:[]", c) {
			return false
		}
	}
	return true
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
		if strings.HasPrefix(r.URL.Path, "/frame/") {
			h.Set("Content-Security-Policy", framePolicy(r.Host))
		} else {
			h.Set("Content-Security-Policy", ContentSecurityPolicy)
		}
		files.ServeHTTP(w, r)
	})
}

func newNonce() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)
}
