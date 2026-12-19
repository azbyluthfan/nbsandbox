// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package ui

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStaticServesEmbeddedApp(t *testing.T) {
	h := Static()
	for _, name := range []string{"index.html", "app.css", "app.js", "api.js", "dom.js", "viewers.js", "run.js", "previews.js", "zip.js"} {
		if _, err := fs.Stat(webFS, "web/"+name); err != nil {
			t.Errorf("%s not embedded", name)
		}
	}
	// The page: a fresh nonce on every load, the same in its CSP and its
	// <meta>, and nothing else loosened.
	nonces := map[string]bool{}
	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
		csp := rec.Header().Get("Content-Security-Policy")
		_, after, ok := strings.Cut(csp, "'nonce-")
		nonce, _, _ := strings.Cut(after, "'")
		if rec.Code != http.StatusOK || !ok || len(nonce) < 20 || rec.Header().Get("Referrer-Policy") != "same-origin" ||
			!strings.Contains(rec.Body.String(), `<meta name="csp-nonce" content="`+nonce+`">`) ||
			strings.Contains(csp, "unsafe") || csp != pageCSP(nonce) {
			t.Fatalf("index: %d %v", rec.Code, rec.Header())
		}
		nonces[nonce] = true
	}
	if len(nonces) != 2 {
		t.Fatal("the nonce must change on every load")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/app.js", nil))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != ContentSecurityPolicy {
		t.Fatalf("app.js: %d %v", rec.Code, rec.Header())
	}
}

// The page loads nothing from other origins and runs no inline script or
// style, so the strict CSP holds. The vendored editor bundle is checked
// separately (TestVendoredBundle).
func TestNoExternalOrInlineCode(t *testing.T) {
	_ = fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		// The vendored bundles, and the preview frame's own files, which
		// run only under framePolicy (TestPreviewFrame).
		if strings.HasPrefix(p, "web/vendor/") || strings.HasPrefix(p, "web/frame/") {
			return nil
		}
		b, _ := fs.ReadFile(webFS, p)
		// The SVG namespace is an XML name, never fetched: icons and charts
		// (createElementNS) need it.
		s := strings.ReplaceAll(string(b), `"http://www.w3.org/2000/svg"`, "")
		for _, bad := range []string{"http://", "https://", "innerHTML", "outerHTML", "insertAdjacentHTML", "eval(", "style=\"", "onclick=\""} {
			if strings.Contains(s, bad) {
				t.Errorf("%s contains %q", p, bad)
			}
		}
		return nil
	})
}

// The vendored editor bundle is exactly what make ui-vendor produced (its
// SHA256SUMS match), and contains nothing that evaluates strings as code or
// writes HTML.
func TestVendoredBundle(t *testing.T) {
	sums, err := fs.ReadFile(webFS, "web/vendor/SHA256SUMS")
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, line := range strings.Split(strings.TrimSpace(string(sums)), "\n") {
		want, name, ok := strings.Cut(line, "  ")
		if !ok {
			t.Fatalf("bad SHA256SUMS line %q", line)
		}
		b, err := fs.ReadFile(webFS, "web/vendor/"+name)
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(b)); got != want {
			t.Errorf("%s: checksum %s, SHA256SUMS says %s (rebuild with make ui-vendor)", name, got, want)
		}
		n++
	}
	if n < 2 {
		t.Fatal("SHA256SUMS lists too few files")
	}
	b, _ := fs.ReadFile(webFS, "web/vendor/codemirror.js")
	for _, bad := range []string{"eval(", "new Function", "innerHTML", "outerHTML", "insertAdjacentHTML", "document.write", "fetch(", "XMLHttpRequest", "WebSocket"} {
		if strings.Contains(string(b), bad) {
			t.Errorf("the editor bundle contains %q", bad)
		}
	}
}

// The preview frame is served sandboxed, with scripts but no network, and
// only the UI may frame it; nothing else is framable. The UI's own page code
// never loads the frame's libraries.
func TestPreviewFrame(t *testing.T) {
	h := Static()
	for _, path := range []string{"/frame/preview.html", "/frame/preview.js"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Host = "nbsandbox.example.com:8090"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		csp := rec.Header().Get("Content-Security-Policy")
		if rec.Code != http.StatusOK || !strings.HasPrefix(csp, "sandbox allow-scripts;") ||
			!strings.Contains(csp, "connect-src 'none'") || !strings.Contains(csp, "default-src 'none'") ||
			!strings.Contains(csp, "form-action 'none'") || !strings.HasSuffix(csp, "frame-ancestors 'self' http://nbsandbox.example.com:8090") ||
			!strings.Contains(csp, "script-src 'self' http://nbsandbox.example.com:8090 ") || strings.Contains(csp, "allow-same-origin") {
			t.Fatalf("%s: %d %q", path, rec.Code, csp)
		}
	}
	// A Host that could end a directive is left out.
	if p := framePolicy("evil.com; script-src *"); strings.Contains(p, "evil") {
		t.Fatalf("bad host in policy: %q", p)
	}
	// Every other file keeps frame-ancestors 'none'.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/vendor/preview.js", nil))
	if !strings.Contains(rec.Header().Get("Content-Security-Policy"), "frame-ancestors 'none'") {
		t.Fatal("vendor files must not be framable")
	}
	_ = fs.WalkDir(webFS, "web", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(p, "web/frame/") || strings.HasPrefix(p, "web/vendor/") {
			return err
		}
		b, _ := fs.ReadFile(webFS, p)
		for _, lib := range []string{"vendor/preview.js", "vendor/mermaid.js"} {
			if strings.Contains(string(b), lib) {
				t.Errorf("%s loads %s, which may run only in the preview frame", p, lib)
			}
		}
		return nil
	})
}
