// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A shared space, end to end (make test-connections): alice declares crm
// and binds her connection; bob, a member with write, reads with his own
// (docs/project/plan-shared-spaces.md).
func TestConnectionsSharedSpace(t *testing.T) {
	needConnections(t)
	sp := readerSpace(t, codeNotebook(`import nbsandbox
n = int(nbsandbox.sql("SELECT count(*) AS n FROM crm.orders").n.iloc[0])
nbsandbox.output({"n": n})`))
	if r := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/members/bob", "alice", map[string]string{"role": "write"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant: %d %s", r.Code, r.Body)
	}
	// Before binding: refused when submitted, saying which name to bind;
	// alice's connections aren't his to bind.
	r := jsonCall(t, "POST", "/v1/spaces/"+sp+"/runs", "bob", map[string]any{"notebook": "read.ipynb"}, nil)
	expectRefused(t, "connections-shared_unbound", "a member runs a notebook without binding their own connections (the owner's are bound)",
		fmt.Sprintf("HTTP %d %s", r.Code, strings.TrimSpace(string(r.Body))), r.Code == http.StatusBadRequest && strings.Contains(string(r.Body), "crm"))
	var names struct {
		Bound map[string]map[string][]string `json:"bound"`
	}
	var aliceSpace struct {
		Environments map[string]map[string]struct{ ID string } `json:"environments"`
	}
	call(t, "GET", "/v1/spaces/"+sp+"/connections", "alice", nil, nil).json(t, &aliceSpace)
	steal := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/connections", "bob", map[string]any{"environments": map[string]any{
		"dev": map[string]string{"crm": aliceSpace.Environments["dev"]["crm"].ID}}}, nil)
	expectRefused(t, "connections-shared_others_connection", "a member binds another member's connection to a name",
		fmt.Sprintf("HTTP %d", steal.Code), steal.Code == http.StatusBadRequest)
	// bob's own connection (a wrong password in prod, like alice's), bound to crm.
	var c, lake struct{ ID string }
	cr := jsonCall(t, "POST", "/v1/connections", "bob", map[string]any{"name": "bobs-crm", "type": "postgresql", "settings": pgSettings(),
		"secret": map[string]any{"value": readerPass}}, nil)
	if cr.Code != http.StatusCreated {
		t.Fatalf("bob's connection: %d %s", cr.Code, cr.Body)
	}
	cr.json(t, &c)
	lr := jsonCall(t, "POST", "/v1/connections", "bob", map[string]any{"name": "bobs-lake", "type": "s3", "settings": s3Settings(),
		"secret": map[string]any{"value": s3Secret}}, nil)
	if lr.Code != http.StatusCreated {
		t.Fatalf("bob's lake: %d %s", lr.Code, lr.Body)
	}
	lr.json(t, &lake)
	if br := jsonCall(t, "PUT", "/v1/spaces/"+sp+"/connections", "bob", map[string]any{"environments": map[string]any{
		"dev": map[string]string{"crm": "bobs-crm", "lake": "bobs-lake"}}}, nil); br.Code != http.StatusOK {
		t.Fatalf("bob binds: %d %s", br.Code, br.Body)
	}
	t.Cleanup(func() {
		call(t, "DELETE", "/v1/spaces/"+sp+"/members/bob", "alice", nil, nil) // drops his bindings
		call(t, "DELETE", "/v1/connections/"+c.ID, "bob", nil, nil)
		call(t, "DELETE", "/v1/connections/"+lake.ID, "bob", nil, nil)
	})
	run := startRun(t, "bob", sp, "read.ipynb", nil)
	res := runResult(t, "bob", sp, run.ID)
	if res.Status != "succeeded" {
		t.Fatalf("bob's run: %+v", res)
	}
	var out struct{ N int }
	_ = json.Unmarshal(res.Output, &out)
	if out.N != 1000 {
		t.Errorf("bob read %d orders", out.N)
	}
	// alice sees bob's run, and that he has bound crm and lake in dev.
	call(t, "GET", "/v1/spaces/"+sp+"/names", "alice", nil, nil).json(t, &names)
	if strings.Join(names.Bound["bob"]["dev"], ",") != "crm,lake" {
		t.Errorf("bob's bound names: %+v", names.Bound)
	}
	if g := call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID, "alice", nil, nil); g.Code != http.StatusOK || !strings.Contains(string(g.Body), `"owner":"bob"`) {
		t.Errorf("alice reads bob's run: %d %s", g.Code, g.Body)
	}
}

// What a member of a shared space can't do, whatever their role, for the
// isolation report (docs/use/sharing.md).
func TestSharedSpaceAccess(t *testing.T) {
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"nb.ipynb": codeNotebook("import time; time.sleep(30)")})
	base := "/v1/spaces/" + sp
	code := func(method, path, user string, body any) int {
		t.Helper()
		if body == nil {
			return call(t, method, path, user, nil, nil).Code
		}
		return jsonCall(t, method, path, user, body, nil).Code
	}

	got := code("GET", base, "bob", nil)
	expectRefused(t, "shared-no-role", "a caller without a role reads a space", fmt.Sprintf("HTTP %d", got), got == http.StatusNotFound)

	if c := code("PUT", base+"/members/bob", "alice", map[string]string{"role": "read"}); c != http.StatusOK {
		t.Fatalf("grant: %d", c)
	}
	up := call(t, "POST", base+"/files", "bob", strings.NewReader("--x--\r\n"), map[string]string{"Content-Type": "multipart/form-data; boundary=x"}).Code
	run := code("POST", base+"/runs", "bob", map[string]string{"notebook": "nb.ipynb"})
	expectRefused(t, "shared-read-writes", "a member with read uploads a file and starts a run",
		fmt.Sprintf("upload HTTP %d, run HTTP %d", up, run), up == http.StatusForbidden && run == http.StatusForbidden)

	// write: their own runs and sessions; not another member's.
	if c := code("PUT", base+"/members/bob", "alice", map[string]string{"role": "write"}); c != http.StatusOK {
		t.Fatalf("grant write: %d", c)
	}
	alices := startRun(t, "alice", sp, "nb.ipynb", map[string]any{})
	cancel := code("POST", base+"/runs/"+alices.ID+"/cancel", "bob", map[string]string{})
	expectRefused(t, "shared-others-run", "a member with write cancels another member's run",
		fmt.Sprintf("HTTP %d", cancel), cancel == http.StatusForbidden)
	call(t, "POST", base+"/runs/"+alices.ID+"/cancel", "alice", nil, nil)

	r := jsonCall(t, "POST", base+"/sessions", "alice", map[string]string{"notebook": "nb.ipynb", "mode": "read-only"}, nil)
	if r.Code != http.StatusCreated && r.Code != http.StatusOK {
		t.Fatalf("alice's session: %d %s", r.Code, r.Body)
	}
	var s struct{ ID string }
	r.json(t, &s)
	t.Cleanup(func() { call(t, "DELETE", base+"/sessions/"+s.ID, "alice", nil, nil) })
	// bob's own; alice's list (an owner's) has both, each saying whose.
	r = jsonCall(t, "POST", base+"/sessions", "bob", map[string]string{"notebook": "nb.ipynb", "mode": "read-only"}, nil)
	if r.Code != http.StatusCreated && r.Code != http.StatusOK {
		t.Fatalf("bob's session: %d %s", r.Code, r.Body)
	}
	var bobs struct{ ID string }
	r.json(t, &bobs)
	t.Cleanup(func() { call(t, "DELETE", base+"/sessions/"+bobs.ID, "bob", nil, nil) })
	var open struct{ Items []struct{ ID, Owner string } }
	call(t, "GET", base+"/sessions", "alice", nil, nil).json(t, &open)
	owners := map[string]string{}
	for _, it := range open.Items {
		owners[it.ID] = it.Owner
	}
	if len(open.Items) != 2 || owners[s.ID] != "alice" || owners[bobs.ID] != "bob" {
		t.Fatalf("alice's list of open sessions: %+v", open.Items)
	}
	peek := code("GET", base+"/sessions/"+s.ID, "bob", nil)
	interrupt := code("POST", base+"/sessions/"+s.ID+"/interrupt", "bob", nil)
	expectRefused(t, "shared-others-session", "a member reads and interrupts another member's session",
		fmt.Sprintf("get HTTP %d, interrupt HTTP %d", peek, interrupt), peek == http.StatusNotFound && interrupt == http.StatusNotFound)

	// Revoked: the space is gone for them again.
	if c := code("DELETE", base+"/members/bob", "alice", nil); c != http.StatusNoContent {
		t.Fatalf("revoke: %d", c)
	}
	after := code("GET", base+"/runs", "bob", nil)
	expectRefused(t, "shared-revoked", "a revoked member lists the space's runs", fmt.Sprintf("HTTP %d", after), after == http.StatusNotFound)
}

// withGroups rewrites the stack's users.yaml with these groups per user and
// restarts nbsandboxd (it reads the file at start); the file goes back, and
// nbsandboxd restarts again, when the test ends. setGroups changes them
// again during the test.
func withGroups(t *testing.T, groups map[string][]string) (setGroups func(map[string][]string)) {
	t.Helper()
	needCompose(t)
	if clustered {
		t.Skip("restarts the single nbsandboxd")
	}
	dir := os.Getenv("NBSANDBOX_DATA_DIR")
	if dir == "" {
		t.Skip("NBSANDBOX_DATA_DIR names the stack's users.yaml (make sets it)")
	}
	path := filepath.Join(dir, "users.yaml")
	orig, err := os.ReadFile(path) //nolint:gosec // the test stack's file
	if err != nil {
		t.Skipf("the stack's users.yaml: %v", err)
	}
	write := func(b []byte) {
		t.Helper()
		if err := os.WriteFile(path, b, 0o600); err != nil {
			t.Fatal(err)
		}
		compose(t, "restart", "nbsandboxd")
		if err := waitReady(2 * time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	set := func(g map[string][]string) {
		t.Helper()
		b := string(orig)
		for user, gs := range g {
			line := "- username: " + user + "\n"
			if !strings.Contains(b, line) {
				t.Fatalf("users.yaml has no %s", user)
			}
			b = strings.Replace(b, line, line+"    groups: ["+strings.Join(gs, ", ")+"]\n", 1)
		}
		write([]byte(b))
	}
	set(groups)
	t.Cleanup(func() { write(orig) })
	return set
}

// Groups in shared spaces (docs/use/sharing.md#groups), with users.yaml's
// groups: a grant to a group gives its members the role; revoking it, or a
// member leaving the group, takes it away.
func TestSharedSpaceGroups(t *testing.T) {
	setGroups := withGroups(t, map[string][]string{"bob": {"analysts"}})
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"nb.ipynb": codeNotebook("1")})
	base := "/v1/spaces/" + sp
	group := base + "/members/" + url.PathEscape("group:basic:analysts")

	if c := call(t, "GET", base, "bob", nil, nil).Code; c != http.StatusNotFound {
		t.Fatalf("before the grant: %d", c)
	}
	if r := jsonCall(t, "PUT", group, "alice", map[string]string{"role": "write"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant the group: %d %s", r.Code, r.Body)
	}
	var got struct{ Role string }
	call(t, "GET", base, "bob", nil, nil).json(t, &got)
	var list struct{ Items []struct{ ID, Role string } }
	call(t, "GET", "/v1/spaces", "bob", nil, nil).json(t, &list)
	listed := false
	for _, it := range list.Items {
		listed = listed || (it.ID == sp && it.Role == "write")
	}
	run := startRun(t, "bob", sp, "nb.ipynb", map[string]any{})
	done := waitRun(t, "bob", sp, run.ID, 2*time.Minute)
	ok := got.Role == "write" && listed && done.Status == "succeeded" && done.Owner == "bob"
	finding(t, "shared-group-grant", "alice grants the group analysts write; bob, in it, reads the space and runs a notebook",
		"bob has write through the group; the run is his", fmt.Sprintf("role %q, listed %v, run %s by %s", got.Role, listed, done.Status, done.Owner), ok)
	if !ok {
		t.Fatalf("bob through the group: role %q listed %v run %+v", got.Role, listed, done)
	}
	var members struct {
		Items []struct{ Principal, Role string }
	}
	call(t, "GET", base+"/members", "bob", nil, nil).json(t, &members)
	if len(members.Items) != 2 || members.Items[1].Principal != "group:basic:analysts" {
		t.Fatalf("members: %+v", members.Items)
	}
	if r := jsonCall(t, "POST", base+"/transfer", "alice", map[string]string{"to": "group:basic:analysts"}, nil); r.Code != http.StatusBadRequest {
		t.Fatalf("hand over to a group: %d %s", r.Code, r.Body)
	}

	// Revoked: gone for bob again.
	if c := call(t, "DELETE", group, "alice", nil, nil).Code; c != http.StatusNoContent {
		t.Fatalf("revoke: %d", c)
	}
	after := call(t, "GET", base+"/runs", "bob", nil, nil).Code
	expectRefused(t, "shared-group-revoked", "a member through a revoked group lists the space's runs", fmt.Sprintf("HTTP %d", after), after == http.StatusNotFound)

	// bob leaves the group (users.yaml, read at nbsandboxd's restart).
	if r := jsonCall(t, "PUT", group, "alice", map[string]string{"role": "read"}, nil); r.Code != http.StatusOK {
		t.Fatalf("grant again: %d", r.Code)
	}
	if c := call(t, "GET", base, "bob", nil, nil).Code; c != http.StatusOK {
		t.Fatalf("granted again: %d", c)
	}
	setGroups(map[string][]string{"bob": {"other"}})
	left := call(t, "GET", base, "bob", nil, nil).Code
	expectRefused(t, "shared-group-left", "a caller who left the group reads the space", fmt.Sprintf("HTTP %d", left), left == http.StatusNotFound)
}
