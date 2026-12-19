// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"encoding/json"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// Bring your own image end to end (docs/use/images.md). make test-images
// builds the derived test image (tests/images/derived: humanize and jq on
// top of the runner image) and restarts the dev stack with it in the
// catalog as "derived".

func needImages(t *testing.T) {
	t.Helper()
	if os.Getenv("NBSANDBOX_TEST_IMAGES") == "" {
		t.Skip("the derived test image in the catalog: make test-images")
	}
}

// imagesProbe imports the derived image's package and runs its tool.
var imagesProbe = codeNotebook(
	"import subprocess, humanize, nbsandbox\n"+
		"jq = subprocess.run(['jq', '--version'], capture_output=True, text=True).stdout.strip()\n"+
		"nbsandbox.output({'jq': jq, 'big': humanize.intcomma(1234567)})")

func imageSpace(t *testing.T, user, image string) string {
	t.Helper()
	sp := space(t, user)
	if image != "" {
		r := jsonCall(t, "PATCH", "/v1/spaces/"+sp, user, map[string]string{"image": image}, nil)
		if r.Code != http.StatusOK || !strings.Contains(string(r.Body), `"image":"`+image+`"`) {
			t.Fatalf("set image: %d %s", r.Code, r.Body)
		}
	}
	upload(t, user, sp, "", map[string]string{"probe.ipynb": imagesProbe})
	return sp
}

// A space on the derived image imports its package and runs its tool; its
// result names the image; one on default can't; requirements.txt is
// refused; GET /v1/runtime?image= describes it.
func TestImagesRunInTheSpaceImage(t *testing.T) {
	needImages(t)
	waitImageReady(t, "derived")
	sp := imageSpace(t, "alice", "derived")
	run := startRun(t, "alice", sp, "probe.ipynb", nil)
	res := runResult(t, "alice", sp, run.ID)
	if res.Status != "succeeded" || !strings.Contains(string(res.Output), `"big":"1,234,567"`) || !strings.Contains(string(res.Output), `jq-1.`) {
		t.Fatalf("derived: %s %s", res.Status, res.Output)
	}
	var full struct {
		Result struct {
			Image struct{ Name, Ref, ID string } `json:"image"`
		} `json:"result"`
	}
	r := call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID, "alice", nil, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("run: %d %s", r.Code, r.Body)
	}
	r.json(t, &full)
	if full.Result.Image.Name != "derived" || !strings.Contains(full.Result.Image.Ref, "@sha256:") {
		t.Fatalf("result image: %+v", full.Result.Image)
	}

	def := imageSpace(t, "alice", "")
	run = startRun(t, "alice", def, "probe.ipynb", nil)
	if res := runResult(t, "alice", def, run.ID); res.Status != "failed" || res.Error == nil || res.Error.ExceptionType != "ModuleNotFoundError" {
		t.Fatalf("default: %s %+v", res.Status, res.Error)
	}

	upload(t, "alice", sp, "", map[string]string{"requirements.txt": "requests\n"})
	r = jsonCall(t, "POST", "/v1/spaces/"+sp+"/runs", "alice", map[string]any{"notebook": "probe.ipynb"}, nil)
	if r.Code != http.StatusBadRequest || !strings.Contains(string(r.Body), "requirements.txt") || !strings.Contains(string(r.Body), "derived") {
		t.Fatalf("requirements.txt: %d %s", r.Code, r.Body)
	}
	r = jsonCall(t, "POST", "/v1/spaces/"+sp+"/sessions", "alice", map[string]string{"notebook": "probe.ipynb"}, nil)
	if r.Code != http.StatusBadRequest || !strings.Contains(string(r.Body), "requirements.txt") {
		t.Fatalf("session with requirements.txt: %d %s", r.Code, r.Body)
	}

	var info struct {
		Image    struct{ Name, Ref string } `json:"image"`
		Packages map[string]string          `json:"packages"`
	}
	r = call(t, "GET", "/v1/runtime?image=derived", "alice", nil, nil)
	if r.Code != http.StatusOK {
		t.Fatalf("runtime: %d %s", r.Code, r.Body)
	}
	r.json(t, &info)
	if info.Image.Name != "derived" || info.Packages["humanize"] == "" {
		t.Fatalf("runtime: %s", r.Body)
	}
	if r := call(t, "GET", "/v1/runtime?image=nope", "alice", nil, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown image: %d %s", r.Code, r.Body)
	}
	if r := jsonCall(t, "PATCH", "/v1/spaces/"+def, "alice", map[string]string{"image": "nope"}, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("unknown image on a space: %d %s", r.Code, r.Body)
	}
}

// A session runs in its space's image.
func TestImagesSessionUsesTheSpaceImage(t *testing.T) {
	needImages(t)
	waitImageReady(t, "derived")
	sp := imageSpace(t, "alice", "derived")
	s := openSession(t, "alice", sp, "probe.ipynb", "read-write")
	k := connectSession(t, "alice", sp, s.ID)
	out, _ := k.run("import humanize, subprocess\nprint(humanize.intcomma(1000), subprocess.run(['jq','--version'],capture_output=True,text=True).stdout)")
	if !strings.Contains(out, "1,000") || !strings.Contains(out, "jq-1.") {
		t.Fatalf("session: %q", out)
	}
}

// waitImageReady waits until the workers have the image ready (pulled,
// its manifest read).
func waitImageReady(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for {
		r := call(t, "GET", "/v1/runtime?image="+name, "alice", nil, nil)
		if r.Code == http.StatusOK {
			return
		}
		if time.Now().After(deadline) {
			var e struct{ Error struct{ Message string } }
			_ = json.Unmarshal(r.Body, &e)
			t.Fatalf("image %s not ready: %d %s", name, r.Code, e.Error.Message)
		}
		time.Sleep(2 * time.Second)
	}
}
