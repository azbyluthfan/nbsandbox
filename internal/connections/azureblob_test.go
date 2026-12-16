// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package connections

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/gateway"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

func azure(name string, settings map[string]any, secret *string) Input {
	in := Input{Name: name, Type: TypeAzureBlob, Settings: settings}
	if secret != nil {
		in.Secret = SecretInput{Value: secret}
	}
	return in
}

func TestAzureBlobSettings(t *testing.T) {
	ctx := context.Background()
	s, _, _ := newService(t)
	ca := testCAPEM(t)
	for name, in := range map[string]Input{
		"an unknown auth":         azure("a", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal", "auth": "entra"}, ptr("k")),
		"no secret":               azure("b", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal"}, nil),
		"a secret with auth none": azure("c", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal", "auth": "none"}, ptr("k")),
		"an account name":         azure("d", map[string]any{"account": "My_Account", "container": "lake", "endpoint": "https://x.blob.internal"}, ptr("k")),
		"a container name":        azure("e", map[string]any{"account": "acct", "container": "Lake/../x", "endpoint": "https://acct.blob.internal"}, ptr("k")),
		"a double hyphen":         azure("f", map[string]any{"account": "acct", "container": "la--ke", "endpoint": "https://acct.blob.internal"}, ptr("k")),
		"not a URL":               azure("g", map[string]any{"account": "acct", "container": "lake", "endpoint": "acct.blob.internal"}, ptr("k")),
		"credentials in the URL":  azure("h", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://u:p@acct.blob.internal"}, ptr("k")),
		"a query (a SAS) in it":   azure("i", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal/?sig=x"}, ptr("k")),
		"another account's path":  azure("j", map[string]any{"account": "acct", "container": "lake", "endpoint": "http://azurite.internal:10000/other"}, ptr("k")),
		"a container in the path": azure("k", map[string]any{"account": "acct", "container": "lake", "endpoint": "http://azurite.internal:10000/acct/lake"}, ptr("k")),
		"ca with plain http":      azure("l", map[string]any{"account": "acct", "container": "lake", "endpoint": "http://azurite.internal:10000/acct", "ca": ca}, ptr("k")),
		"a host not allowed":      azure("m", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.elsewhere.com"}, ptr("k")),
		"Azure, not allowed":      azure("n", map[string]any{"account": "acct", "container": "lake"}, ptr("k")),
		"loopback":                azure("o", map[string]any{"account": "acct", "container": "lake", "endpoint": "http://127.0.0.1:10000/acct"}, ptr("k")),
	} {
		if _, err := s.Create(ctx, "alice", in); !isInvalid(err) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Both shapes: the account in the host name, or in the path (Azurite).
	for name, in := range map[string]Input{
		"host":       azure("by-host", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal/", "ca": ca, "auth": "account_key"}, ptr("k")),
		"path":       azure("by-path", map[string]any{"account": "devstoreaccount1", "container": "lake", "endpoint": "http://azurite.internal:10000/devstoreaccount1", "auth": "sas"}, ptr("?sv=x&sig=y")),
		"public":     azure("public", map[string]any{"account": "acct", "container": "open-data", "endpoint": "https://acct.blob.internal", "auth": "none"}, nil),
		"by default": azure("conn-string", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.internal"}, ptr("AccountName=acct;AccountKey=k")),
	} {
		v, err := s.Create(ctx, "alice", in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if name == "by default" && v.Settings["auth"] != AzureConnectionString {
			t.Errorf("auth's default: %v", v.Settings["auth"])
		}
	}
}

func TestAzureBlobFetcher(t *testing.T) {
	ctx := context.Background()
	s, db, _ := newService(t)
	s.d.Allowed = NewAllowed([]string{"*.internal", "acct.blob.core.windows.net"})
	s.d.Fetcher = FetcherSettings{Image: "fetcher:1", GatewayAddress: "nbsandbox-gateway:3128", GatewayKey: gwKey}
	now := time.Now()
	if err := db.CreateSpace(ctx, store.Space{ID: "s1", Owner: "alice", Name: "s1", CreatedAt: now, UpdatedAt: now}); err != nil {
		t.Fatal(err)
	}
	ids := map[string]string{}
	for name, in := range map[string]Input{
		"cloud":   azure("cloud", map[string]any{"account": "acct", "container": "lake"}, ptr("AccountName=acct;AccountKey=k")),
		"azurite": azure("azurite", map[string]any{"account": "devstoreaccount1", "container": "lake", "endpoint": "http://azurite.internal:10000/devstoreaccount1", "auth": "account_key"}, ptr("KEY")),
		"sov":     azure("sov", map[string]any{"account": "acct", "container": "lake", "endpoint": "https://acct.blob.sovereign.internal", "auth": "sas"}, ptr("sv=1&sig=2")),
	} {
		v, err := s.Create(ctx, "alice", in)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		ids[name] = v.ID
	}
	exp := now.Add(time.Hour)
	f, err := s.Fetcher(ctx, "run1", "alice", ids, exp, Scope{})
	if err != nil || f == nil {
		t.Fatalf("fetcher: %v", err)
	}
	var cfg fetcherConfig
	if err := json.Unmarshal(f.Config, &cfg); err != nil {
		t.Fatal(err)
	}
	secretsOf := map[string]string{}
	for _, src := range cfg.Sources {
		if src.Type != TypeAzureBlob {
			t.Errorf("%s: type %s", src.Name, src.Type)
		}
		secretsOf[src.Name] = src.Secret
	}
	if secretsOf["azurite"] != "KEY" || secretsOf["sov"] != "sv=1&sig=2" || cfg.HTTPOnly {
		t.Fatalf("sources: %+v", cfg)
	}
	// Each account's endpoint, and only that: Azure's on 443, an emulator's
	// own port, plain http only where its URL says so.
	c, err := gateway.Verify(gwKey, cfg.Gateway.Token, now)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"azurite.internal:10000", "acct.blob.core.windows.net:443", "acct.blob.sovereign.internal:443"}
	if !reflect.DeepEqual(c.Allow, want) {
		t.Fatalf("allowed endpoints: %v, want %v", c.Allow, want)
	}

	// An endpoint the operator no longer allows: the run can't have it.
	s.d.Allowed = NewAllowed([]string{"*.internal"})
	if _, err := s.Fetcher(ctx, "run2", "alice", map[string]string{"cloud": ids["cloud"]}, exp, Scope{}); err == nil {
		t.Fatal("a fetcher for an endpoint no longer allowed")
	}
}

func TestAzureBlobTargets(t *testing.T) {
	for name, tc := range map[string]struct {
		settings map[string]any
		want     string
	}{
		"Azure":        {map[string]any{"account": "acct", "container": "c"}, "acct.blob.core.windows.net:443"},
		"Azurite":      {map[string]any{"account": "devstoreaccount1", "container": "c", "endpoint": "http://Azurite:10000/devstoreaccount1"}, "azurite:10000"},
		"plain http":   {map[string]any{"account": "acct", "container": "c", "endpoint": "http://blob.internal"}, "blob.internal:80"},
		"https":        {map[string]any{"account": "acct", "container": "c", "endpoint": "https://acct.blob.internal/acct/"}, "acct.blob.internal:443"},
		"its own port": {map[string]any{"account": "acct", "container": "c", "endpoint": "https://10.0.0.5:8443"}, "10.0.0.5:8443"},
		"an IPv6 host": {map[string]any{"account": "acct", "container": "c", "endpoint": "http://[fd00::5]:10000/acct"}, "[fd00::5]:10000"},
	} {
		if got := targets(TypeAzureBlob, tc.settings); len(got) != 1 || got[0] != tc.want {
			t.Errorf("%s: %v, want %s", name, got, tc.want)
		}
	}
}
