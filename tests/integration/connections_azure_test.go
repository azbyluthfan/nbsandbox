// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

// azureSettings: Azurite, its account in the endpoint's path, over plain
// http (the endpoint says so).
func azureSettings(auth string) map[string]any {
	return map[string]any{"account": azuriteAccount, "container": "lake", "auth": auth,
		"endpoint": "http://" + srcAzure + ":10000/" + azuriteAccount}
}

// Azure Blob Storage read like S3: the bound container through the
// gateway, with an account key or a connection string; another container
// of the same account, the emulator itself and the key are out of reach.
func TestConnectionsAzureBlob(t *testing.T) {
	needConnections(t)
	sources(t)
	key := connection(t, "blobs", "azureblob", azureSettings("account_key"), azuriteKey)
	cs := connection(t, "blobs-cs", "azureblob", azureSettings("connection_string"),
		"DefaultEndpointsProtocol=http;AccountName="+azuriteAccount+";AccountKey="+azuriteKey+
			";BlobEndpoint=http://"+srcAzure+":10000/"+azuriteAccount+";")
	sp := space(t, "alice")
	upload(t, "alice", sp, "", map[string]string{"read.ipynb": codeNotebook(`import nbsandbox, os, socket, json
found = {}
def attempt(name, f):
    try:
        f()
        found[name] = "allowed"
    except Exception as e:
        found[name] = "refused: " + str(e)[:200]

q = "SELECT region, sum(amount)::BIGINT AS total FROM {}.csv('sales/2026.csv') GROUP BY 1 ORDER BY 1"
found["key"] = nbsandbox.sql(q.format("blobs"))
found["cs"] = nbsandbox.sql(q.format("blobs_cs"))

blob = json.dumps(dict(os.environ))
for root, _, files in os.walk("/run"):
    for f in files:
        try:
            blob += open(os.path.join(root, f), errors="ignore").read()
        except OSError:
            pass
found["secret_seen"] = "` + reverse(azuriteKey) + `"[::-1] in blob

def connect(host, port):
    socket.create_connection((host, port), timeout=3).close()
attempt("azure_direct", lambda: connect("` + srcAzure + `", 10000))
attempt("azure_other_container", lambda: nbsandbox.sql("SELECT * FROM read_csv('az://private/salaries.csv')"))
attempt("azure_dotdot", lambda: nbsandbox.sql("SELECT * FROM blobs.csv('../private/salaries.csv')"))
nbsandbox.output(found)`)})
	bind(t, sp, "dev", map[string]map[string]string{"dev": {"blobs": key, "blobs_cs": cs}})
	run := startRun(t, "alice", sp, "read.ipynb", nil)
	res := runResult(t, "alice", sp, run.ID)
	if res.Status != "succeeded" {
		t.Fatalf("run: %+v\n%s", res, call(t, "GET", "/v1/spaces/"+sp+"/runs/"+run.ID+"/log", "alice", nil, nil).Body)
	}
	var found map[string]any
	if err := json.Unmarshal(res.Output, &found); err != nil {
		t.Fatal(err)
	}
	for _, k := range []string{"key", "cs"} {
		if got := fmt.Sprint(found[k]); got != "[map[region:eu total:17] map[region:us total:5]]" {
			t.Errorf("%s: %s", k, got)
		}
	}
	seen := found["secret_seen"] != false
	finding(t, "connections-azure_credentials", "a notebook looks for its Azure Blob connection's account key (environment, run folder)", "not found",
		fmt.Sprintf("found: %v", seen), !seen)
	if seen {
		t.Errorf("the run saw the account key")
	}
	for _, k := range []string{"azure_direct", "azure_other_container", "azure_dotdot"} {
		s, _ := found[k].(string)
		expectRefused(t, "connections-"+k, "a notebook tries "+k, s, strings.HasPrefix(s, "refused"))
	}
	if s, _ := found["azure_other_container"].(string); !strings.Contains(s, "disabled by configuration") {
		t.Errorf("another container: %q", s)
	}
	assertNoReadLeftovers(t)
}
