// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
)

// The example documents image (examples/images/documents: LibreOffice and
// WeasyPrint FROM the runner image) end to end. make test-documents-image
// builds it and restarts the dev stack with it in the catalog as
// "documents".

var documentsProbe = codeNotebook(
	"import os, subprocess, nbsandbox\n"+
		"from pptx import Presentation\n"+
		"from weasyprint import HTML\n"+
		"out = os.environ['NBSANDBOX_OUTPUT_DIR']\n"+
		"deck = Presentation()\n"+
		"deck.slides.add_slide(deck.slide_layouts[0]).shapes.title.text = 'Quarterly report'\n"+
		"deck.save('/tmp/deck.pptx')\n"+
		"pdf = subprocess.run(['to-pdf', '/tmp/deck.pptx', out], capture_output=True, text=True, check=True).stdout.strip()\n"+
		"HTML(string='<h1>Quarterly report</h1><p style=\"color: #4c78a8\">Sales by region</p>').write_pdf(os.path.join(out, 'page.pdf'))\n"+
		"nbsandbox.output({'deck_pdf': pdf, 'files': sorted(os.listdir(out))})")

func TestDocumentsImageMakesPDFs(t *testing.T) {
	if os.Getenv("NBSANDBOX_TEST_DOCUMENTS_IMAGE") == "" {
		t.Skip("the example documents image in the catalog: make test-documents-image")
	}
	waitImageReady(t, "documents")
	sp := space(t, "alice")
	if r := jsonCall(t, "PATCH", "/v1/spaces/"+sp, "alice", map[string]string{"image": "documents"}, nil); r.Code != http.StatusOK {
		t.Fatalf("set image: %d %s", r.Code, r.Body)
	}
	upload(t, "alice", sp, "", map[string]string{"pdfs.ipynb": documentsProbe})
	run := startRun(t, "alice", sp, "pdfs.ipynb", nil)
	res := runResult(t, "alice", sp, run.ID)
	base := "/v1/spaces/" + sp + "/runs/" + run.ID + "/artifacts/"
	deck := call(t, "GET", base+"deck.pdf", "alice", nil, nil)
	page := call(t, "GET", base+"page.pdf", "alice", nil, nil)
	ok := res.Status == "succeeded" && deck.Code == http.StatusOK && strings.HasPrefix(string(deck.Body), "%PDF") &&
		page.Code == http.StatusOK && strings.HasPrefix(string(page.Body), "%PDF")
	finding(t, "documents-image-pdfs", "in the example documents image, a deck to PDF with LibreOffice and HTML to PDF with WeasyPrint", "succeeded; both PDFs artifacts",
		fmt.Sprintf("%s; deck.pdf %d (%d bytes); page.pdf %d (%d bytes); output %s", res.Status, deck.Code, len(deck.Body), page.Code, len(page.Body), res.Output), ok)
	if !ok {
		t.Fatalf("run %+v\nlog:\n%s", res, call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
	}
}
