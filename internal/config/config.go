// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package config

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/blob/azstore"
	"github.com/azbyluthfan/nbsandbox/internal/blob/s3store"
	"github.com/azbyluthfan/nbsandbox/internal/packages"
	"github.com/azbyluthfan/nbsandbox/internal/uiauth"
)

// Settings is the whole service configuration. Limits apply to every run and
// are never taken from requests.
type Settings struct {
	Listen  string `yaml:"listen"`
	DataDir string `yaml:"data_dir"`
	// Role is what this process does: "all" (default: one process does
	// everything), "api" (REST, gRPC and UI; never runs notebooks) or
	// "worker" (runs notebooks; serves only health and metrics). Several api
	// and worker processes share the database and object storage.
	Role string `yaml:"role"`
	// WorkerID names this worker in run leases (default: the host name).
	WorkerID string `yaml:"worker_id"`
	// DatabaseURL is the PostgreSQL database (postgres://user:pass@host:5432/db?sslmode=...).
	// It carries a password: prefer NBSANDBOX_DATABASE_URL, and it is never logged.
	DatabaseURL string `yaml:"database_url"`
	UsersFile   string `yaml:"users_file"`
	LogLevel    string `yaml:"log_level"`

	// Backend is what workers run notebooks with: "docker" (default) or
	// "kubernetes" (one Pod per run, in a cluster).
	Backend    string     `yaml:"backend"`
	Docker     Docker     `yaml:"docker"`
	Kubernetes Kubernetes `yaml:"kubernetes"`
	// Images are the runner images spaces may choose besides the default
	// (docs/project/plan-images.md).
	Images  Images  `yaml:"images"`
	Limits  Limits  `yaml:"limits"`
	Uploads Uploads `yaml:"uploads"`
	Quotas  Quotas  `yaml:"quotas"`
	Runs    Runs    `yaml:"runs"`
	// Spaces configures spaces' expiry (docs/use/spaces-and-files.md).
	Spaces Spaces `yaml:"spaces"`

	Functions Functions `yaml:"functions"`
	// Schedules start runs at set times (docs/use/schedules.md).
	Schedules Schedules `yaml:"schedules"`

	ShutdownGrace time.Duration `yaml:"shutdown_grace"`

	UI UI `yaml:"ui"`
	// Audit records who did what (docs/operate/audit-log.md).
	Audit Audit `yaml:"audit"`
	// Packages builds a space's requirements.txt into a package set its
	// runs import (docs/use/packages.md).
	Packages Packages `yaml:"packages"`
	// Sessions are interactive sessions: a notebook's live kernel
	// (docs/use/sessions.md).
	Sessions Sessions `yaml:"sessions"`
	// Connections are data sources users register, which notebooks read
	// where the data lives (docs/project/plan-data-access.md).
	Connections Connections `yaml:"connections"`

	Auth Auth `yaml:"auth"`

	Storage Storage `yaml:"storage"`
}

// Storage is where file contents live: an S3-compatible store or Azure Blob
// Storage. The file index is in the database; only contents go here.
type Storage struct {
	// Kind is s3 or azure.
	Kind  string         `yaml:"kind"`
	S3    s3store.Config `yaml:"s3"`
	Azure azstore.Config `yaml:"azure"`
}

// Auth chooses how callers authenticate: basic auth against users_file, bearer
// tokens from an OpenID Connect provider, or both.
type Auth struct {
	// Basic enables basic auth against users_file (default true).
	Basic *bool `yaml:"basic"`
	// OIDC enables bearer tokens; absent = off.
	OIDC *auth.OIDCConfig `yaml:"oidc"`
	// LoginLimit slows down password guessing against basic auth.
	LoginLimit LoginLimit `yaml:"login_limit"`
	// TrustedProxies are the proxies (addresses, CIDRs, or host names such
	// as the Compose service "caddy") whose X-Forwarded-For names the client:
	// Caddy, an ingress. Without them, the
	// connection's peer is the client, and behind a proxy the per-address
	// login limit sees only the proxy.
	TrustedProxies []string `yaml:"trusted_proxies"`
	// GroupsMaxAge: a caller's groups (auth.oidc.groups_claim, users.yaml)
	// are recorded as last seen on an authenticated request. Checks made
	// without a request (a schedule's fire, a run's write) use them while
	// they are at most this old (default 24h); older, roles through groups
	// lapse for such checks until the caller sends a request again.
	GroupsMaxAge time.Duration `yaml:"groups_max_age"`
}

// GroupProviders are the providers group principals may name: basic with
// users.yaml, the identity provider's id_prefix with its groups_claim.
func (s Settings) GroupProviders() []string {
	var out []string
	if s.NeedsUsers() {
		out = append(out, auth.BasicGroups)
	}
	if o := s.Auth.OIDC; o != nil && o.GroupsClaim != "" {
		out = append(out, o.IDPrefix)
	}
	return out
}

// LoginLimit: each username and each client address may fail to sign in
// Failures times; then one more failure is allowed per Refill, and attempts
// beyond get 429 without the password being checked. A successful sign-in
// restores the username's allowance. Failures 0 turns the limit off.
type LoginLimit struct {
	Failures *int          `yaml:"failures"`
	Refill   time.Duration `yaml:"refill"`
	// PerAddress also limits failures per client address (password
	// spraying). Default: on when trusted_proxies is set (then the address
	// is the client's), off otherwise, since behind an unnamed proxy every
	// client would share the proxy's address and one guesser would lock
	// everyone out. Set true for a server that clients reach directly.
	PerAddress *bool `yaml:"per_address"`
}

// ByAddress reports whether failures are also limited per client address.
func (a Auth) ByAddress() bool {
	if a.LoginLimit.PerAddress != nil {
		return *a.LoginLimit.PerAddress
	}
	return len(a.TrustedProxies) > 0
}

// Allowance is the configured failures (default 5) and refill (default 1m).
func (l LoginLimit) Allowance() (int, time.Duration) {
	f, r := 5, l.Refill
	if l.Failures != nil {
		f = *l.Failures
	}
	if r <= 0 {
		r = time.Minute
	}
	return f, r
}

// BasicEnabled reports whether basic auth is on (the default).
func (a Auth) BasicEnabled() bool { return a.Basic == nil || *a.Basic }

// UI is the optional web UI, on its own listener. Off by default. Without
// sign-in (auth: none) it acts as any users.yaml user without a password, a
// development tool that listens on loopback only; with auth basic or oidc,
// people sign in and it can be served to a network.
type UI struct {
	Enabled bool   `yaml:"enabled"`
	Listen  string `yaml:"listen"`
	// Auth is how people sign in: none, basic or oidc.
	Auth string `yaml:"auth"`
	// PublicURL is the address browsers open (required with basic or oidc).
	PublicURL string `yaml:"public_url"`
	// NoLoginBeyondLoopback lets auth: none listen beyond loopback. Only for
	// a container whose port is published on the host's loopback (the dev
	// Compose stack): anyone who reaches the port can act as any user.
	NoLoginBeyondLoopback bool      `yaml:"no_login_beyond_loopback"`
	Session               UISession `yaml:"session"`
	OIDC                  UIOIDC    `yaml:"oidc"`
}

// Packages configures custom packages per space.
// Sessions configures interactive sessions. A session runs with the run
// limits (limits:), for longer.
type Sessions struct {
	Enabled bool `yaml:"enabled"`
	// Idle ends a session nobody uses: no cell running and no browser
	// connected, for this long.
	Idle time.Duration `yaml:"idle"`
	// Max ends a session in any case, this long after it started.
	Max time.Duration `yaml:"max"`
	// PerUser bounds a user's open sessions (0: no limit).
	PerUser int `yaml:"per_user"`
	// PerWorker bounds the sessions a worker holds, beside runs.concurrency.
	PerWorker int `yaml:"per_worker"`
	// WriteBack is how often a read-write session's file changes are
	// written to the space (also on request, and when it ends).
	WriteBack time.Duration `yaml:"write_back"`
	// MaxMessage bounds one output a session sends (larger ones become a
	// notice).
	MaxMessage Size `yaml:"max_message"`
	// Retention keeps ended sessions' records this long.
	Retention time.Duration `yaml:"retention"`

	// With API and worker processes (role api or worker), API nodes reach
	// the worker holding a session on its internal listener.
	//
	// Listen is a worker's internal listener for API nodes (":8091").
	Listen string `yaml:"listen"`
	// Address is how API nodes reach this worker's Listen (host:port);
	// default: the worker's host name and Listen's port.
	Address string `yaml:"address"`
	// Secret authenticates API nodes to workers: the same long random value
	// on every process (NBSANDBOX_SESSIONS_SECRET). Never logged.
	Secret string `yaml:"secret"`
}

// Connections configures connections: a user's data sources (a database,
// object storage, an API), named in their spaces and read where the data
// lives. Their credentials are kept by a secret provider, never in
// nbsandbox's own records.
type Connections struct {
	Enabled bool `yaml:"enabled"`
	// Allowed lists where connections may point: host names, "*.domain"
	// patterns and CIDR ranges. Empty: nowhere. Loopback, link-local (cloud
	// metadata) and unspecified addresses are refused whatever it says.
	Allowed []string `yaml:"allowed"`
	// Secrets is where connections' credentials are kept.
	Secrets ConnectionSecrets `yaml:"secrets"`
	// Gateway is the egress gateway: a run's fetcher reaches its sources
	// only through it (nbsandboxd gateway).
	Gateway Gateway `yaml:"gateway"`
	// FetcherImage is the fetcher's image: it holds a run's credentials
	// and reads its sources (make fetcher-image).
	FetcherImage string `yaml:"fetcher_image"`
	// FetcherMemory and FetcherCPUs are each fetcher's limits, beside its
	// run's (on Kubernetes also its reservation). DuckDB keeps under three
	// quarters of the memory and spills the rest to FetcherSpill.
	FetcherMemory Size    `yaml:"fetcher_memory"`
	FetcherCPUs   float64 `yaml:"fetcher_cpus"`
	// FetcherSpill bounds each SQL fetcher's spill: a directory on disk of
	// its own, removed with it (Docker: an anonymous volume; Kubernetes: an
	// emptyDir with a size limit, and ephemeral storage to match). DuckDB
	// stops a query that would spill more. 0: no disk; DuckDB spills to
	// the fetcher's /tmp, which is in memory.
	FetcherSpill Size `yaml:"fetcher_spill"`
	// FetcherHTTPMemory and FetcherHTTPCPUs are the limits of a fetcher
	// whose run reads only HTTP APIs: it loads neither DuckDB nor Arrow
	// Flight (docs/perf/fetchers.md, "A fetcher for HTTP APIs only").
	FetcherHTTPMemory Size    `yaml:"fetcher_http_memory"`
	FetcherHTTPCPUs   float64 `yaml:"fetcher_http_cpus"`
	// Defined are connections the operator defines for every space
	// (docs/project/plan-v0.6.md, V5): their URL is pinned here, they hold no
	// secret, and each run, session or call supplies its own credential.
	// A space's owner declares a name as one with the type "defined:<name>".
	Defined []DefinedConnection `yaml:"defined"`
	// Writes are runs' writes through writable connections
	// (docs/connect/writes.md).
	Writes ConnectionWrites `yaml:"writes"`
}

// ConnectionWrites configures writes to external sources: off for the
// whole nbsandbox, or capped per run. Nothing is writable until a
// connection's owner makes it read_write.
type ConnectionWrites struct {
	// Enabled: false refuses every write, whatever connections allow.
	Enabled bool `yaml:"enabled"`
	// MaxBytes caps what one run, session or function call may write,
	// counted as the Arrow bytes its fetcher receives; past it, writes are
	// refused for the rest of the run.
	MaxBytes Size `yaml:"max_bytes"`
}

// DefinedConnection is a connection the operator defines: an http one with
// credential per_run (checked when nbsandboxd starts).
type DefinedConnection struct {
	Name     string         `yaml:"name"`
	Type     string         `yaml:"type"`
	Settings map[string]any `yaml:"settings"`
}

// Gateway configures how runs reach the egress gateway.
type Gateway struct {
	// Address is where fetchers reach the gateway, host:port. On Docker,
	// host is also the gateway container's name, joined to each run's
	// network.
	Address string `yaml:"address"`
	// Key signs run tokens; the gateway verifies them with the same key
	// (NBSANDBOX_GATEWAY_KEY): 32 random bytes or more, base64. Never
	// logged.
	Key string `yaml:"key"`
}

// Secret providers for connections.
const (
	SecretsBuiltin    = "builtin"    // encrypted in nbsandbox's database; development only
	SecretsKubernetes = "kubernetes" // Kubernetes Secrets in the runs namespace
	SecretsVault      = "vault"      // Vault or OpenBao (KV v2); fetchers log in themselves
)

// ConnectionSecrets configures where connections' credentials are kept.
type ConnectionSecrets struct {
	// Provider is builtin (development), kubernetes or vault.
	Provider string `yaml:"provider"`
	// MasterKey encrypts the built-in store: 32 random bytes, base64
	// (NBSANDBOX_CONNECTIONS_MASTER_KEY). Never logged. Losing it loses
	// every stored secret.
	MasterKey string `yaml:"master_key"`
	// Namespace holds the Kubernetes Secrets nbsandbox writes, and those
	// connections refer to: the runs namespace by default, since a Pod can
	// mount only its own namespace's Secrets.
	Namespace string `yaml:"namespace"`
	// Vault is the vault provider's settings.
	Vault VaultSettings `yaml:"vault"`
}

// VaultSettings configure the vault provider (docs/connect/vault.md): where
// secrets live, and how nbsandboxd and fetchers log in (Kubernetes auth).
type VaultSettings struct {
	Address     string   `yaml:"address"`      // NBSANDBOX_VAULT_ADDRESS, e.g. https://vault.example:8200
	Mount       string   `yaml:"mount"`        // KV v2 mount (default secret)
	Prefix      string   `yaml:"prefix"`       // where nbsandbox writes managed secrets (default nbsandbox/connections)
	AuthMount   string   `yaml:"auth_mount"`   // Kubernetes auth mount (default kubernetes)
	Role        string   `yaml:"role"`         // nbsandboxd's role
	FetcherRole string   `yaml:"fetcher_role"` // the fetchers' role
	References  []string `yaml:"references"`   // path prefixes references may be under (empty: none)
	CAFile      string   `yaml:"ca_file"`      // the CA of Vault's certificate, if not a public one
	// Token is used instead of Kubernetes auth by nbsandboxd
	// (NBSANDBOX_VAULT_TOKEN; testing). Never logged.
	Token string `yaml:"token"`
	// FetcherServiceAccount is the fetchers' service account in the runs
	// namespace (the Vault role's bound service account).
	FetcherServiceAccount string `yaml:"fetcher_service_account"`
}

// GatewayKey decodes the gateway's signing key: 32 bytes or more, base64.
func GatewayKey(v string) ([]byte, error) {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v))
	if err != nil || len(k) < 32 {
		return nil, errors.New("32 random bytes or more, base64 (openssl rand -base64 32)")
	}
	return k, nil
}

// PublicDevKey reports whether a base64 key is one of the repository's
// development keys (the dev and kind stacks' master and gateway keys, which
// decode to "dev-only-…"): public, so never to be deployed.
func PublicDevKey(v string) bool {
	k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(v))
	return err == nil && strings.HasPrefix(string(k), "dev-only-")
}

// SessionsOn reports whether this process runs interactive sessions:
// turned on, and, with API and worker processes, given the secret they
// share.
func (s Settings) SessionsOn() bool {
	return s.Sessions.Enabled && (s.Role == RoleAll || s.Role == "" || s.Sessions.Secret != "")
}

// SessionAddress is where API nodes reach this worker's sessions.
func (s Sessions) SessionAddress(host string) string {
	if s.Address != "" {
		return s.Address
	}
	_, port, err := net.SplitHostPort(s.Listen)
	if err != nil || port == "" {
		return ""
	}
	return net.JoinHostPort(host, port)
}

type Packages struct {
	Enabled bool `yaml:"enabled"`
	// IndexURL is the package index builds use (pip's --index-url).
	IndexURL string `yaml:"index_url"`
	// Allowed lists the distributions spaces may install (dependencies
	// included); empty allows any.
	Allowed []string `yaml:"allowed"`
	// MaxSize bounds a set, unpacked.
	MaxSize Size `yaml:"max_size"`
	// BuildTimeout bounds one build.
	BuildTimeout time.Duration `yaml:"build_timeout"`
	// Retention removes sets nobody used for this long.
	Retention time.Duration `yaml:"retention"`
	// CacheSize bounds the sets a worker keeps unpacked on its disk.
	CacheSize Size `yaml:"cache_size"`
	// BuilderImage has the runner's packages and pip (make runner-image).
	BuilderImage string `yaml:"builder_image"`
	// Network is the Docker network of build containers: the only
	// containers with network access.
	Network string `yaml:"network"`
	// Hosts are the hosts a Kubernetes build may reach besides index_url's,
	// through the egress gateway (where a mirror keeps its files). With
	// public PyPI, files.pythonhosted.org is added.
	Hosts []string `yaml:"hosts"`
}

// BuildHosts are the host:port endpoints a Kubernetes package build may
// reach through the gateway: index_url's, files.pythonhosted.org beside
// pypi.org, and packages.hosts.
func (p Packages) BuildHosts() []string {
	var out []string
	if u, err := url.Parse(p.IndexURL); err == nil && u.Hostname() != "" {
		port := u.Port()
		if port == "" {
			port = "443"
		}
		out = append(out, net.JoinHostPort(strings.ToLower(u.Hostname()), port))
		if strings.EqualFold(u.Hostname(), "pypi.org") {
			out = append(out, "files.pythonhosted.org:443")
		}
	}
	for _, h := range p.Hosts {
		if _, _, err := net.SplitHostPort(h); err != nil {
			h = net.JoinHostPort(h, "443")
		}
		out = append(out, strings.ToLower(h))
	}
	return out
}

// Audit configures the audit log.
type Audit struct {
	Enabled   bool          `yaml:"enabled"`
	Retention time.Duration `yaml:"retention"`
	Downloads bool          `yaml:"downloads"` // also record downloads of files and run outputs
}

// UISession bounds a signed-in session.
type UISession struct {
	Idle time.Duration `yaml:"idle"` // without a request
	Max  time.Duration `yaml:"max"`  // in any case
}

// UIOIDC is the UI's client at the identity provider (auth.oidc).
type UIOIDC struct {
	ClientID     string   `yaml:"client_id"`
	ClientSecret string   `yaml:"client_secret"`
	Scopes       []string `yaml:"scopes"`
}

// SignIn is the UI's sign-in configuration.
func (u UI) SignIn() uiauth.Config {
	return uiauth.Config{Mode: uiauth.Mode(u.Auth), PublicURL: u.PublicURL, Idle: u.Session.Idle, Max: u.Session.Max,
		ClientID: u.OIDC.ClientID, ClientSecret: u.OIDC.ClientSecret, Scopes: u.OIDC.Scopes}
}

// IsLoopback reports whether a listen address is on loopback only.
func IsLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Docker configures how nbsandboxd reaches Docker and what it runs.
type Docker struct {
	// Host is the Docker API address, e.g. unix:///var/run/docker.sock or
	// tcp://socket-proxy:2375. Empty means DOCKER_HOST, then the default socket.
	Host string `yaml:"host"`
	// Runtime is "" (Docker's default, runc) or "runsc" (gVisor). Never falls back.
	Runtime string `yaml:"runtime"`
	// Image is the runner image reference.
	Image string `yaml:"image"`
}

// Images is the catalog of runner images (docs/operate/images.md): each
// built FROM the runner image, pinned by digest, chosen by name per space.
// The default image (docker.image) is always in it, as "default".
type Images struct {
	// AllowedRegistries: every catalog ref must start with one of these
	// (e.g. "ghcr.io/acme/").
	AllowedRegistries []string `yaml:"allowed_registries"`
	// Catalog is the images by name.
	Catalog map[string]CatalogImage `yaml:"catalog"`
}

// CatalogImage is one image of the catalog.
type CatalogImage struct {
	// Ref is repo@sha256:<digest>: pinned, never a tag alone.
	Ref         string `yaml:"ref"`
	Description string `yaml:"description"`
	// Scope, if set, is a scope a caller needs to use the image: to start
	// a run, open a session or call a function in a space using it, and
	// to set it as a space's image.
	Scope string `yaml:"scope"`
	// Trusted lets the image run under runc (no gVisor, no sandbox
	// RuntimeClass): the operator vouches for what it adds.
	Trusted bool `yaml:"trusted"`
}

// DefaultImage is the catalog name of the runner image (docker.image).
const DefaultImage = "default"

// digestRef is a reference pinned by digest.
var digestRef = regexp.MustCompile(`^[a-z0-9][a-z0-9._/:-]*@sha256:[a-f0-9]{64}$`)

// validateImages checks the catalog (docs/project/plan-images.md, I1 and
// I3): names, refs pinned by digest from an allowed registry, and a sandbox
// for each image that isn't trusted.
func (s Settings) validateImages(add func(string, ...any)) {
	for _, r := range s.Images.AllowedRegistries {
		if strings.TrimSpace(r) == "" {
			add("images.allowed_registries: an entry is empty")
		}
	}
	sandboxed := s.sandboxed()
	for _, name := range s.ImageNames() {
		img := s.Images.Catalog[name]
		switch {
		case name == DefaultImage:
			add("images.catalog: %q is reserved for the runner image (docker.image)", name)
			continue
		case !sizeName.MatchString(name):
			add("images.catalog: an image's name has only a-z, 0-9, _ and -, starting with a letter, got %q", name)
			continue
		}
		switch {
		case !digestRef.MatchString(img.Ref):
			add("images.catalog.%s.ref: must be pinned by digest (repo@sha256:<64 hex>), got %q", name, img.Ref)
		case !s.allowedRegistry(img.Ref):
			add("images.catalog.%s.ref: %q is not in images.allowed_registries %v", name, img.Ref, s.Images.AllowedRegistries)
		}
		if img.Scope != "" && strings.ContainsAny(img.Scope, " \t\n") {
			add("images.catalog.%s.scope: one scope, without spaces, got %q", name, img.Scope)
		}
		if !img.Trusted && !sandboxed {
			add("images.catalog.%s: an image other than default runs only under gVisor (docker.runtime: runsc) or a sandbox "+
				"RuntimeClass (kubernetes.runtime_class), unless trusted: true", name)
		}
	}
}

// sandboxed: runs have a sandbox of their own beyond runc's namespaces
// (gVisor on Docker, a RuntimeClass on Kubernetes).
func (s Settings) sandboxed() bool {
	if s.Backend == "kubernetes" {
		return s.Kubernetes.RuntimeClass != ""
	}
	return s.Docker.Runtime == "runsc"
}

func (s Settings) allowedRegistry(ref string) bool {
	for _, r := range s.Images.AllowedRegistries {
		if r = strings.TrimSpace(r); r != "" && underPath(ref, r) {
			return true
		}
	}
	return false
}

// underPath reports whether ref is in the registry or repository path r:
// r itself, or below it at a path boundary, so ghcr.io/acme covers
// ghcr.io/acme/x and ghcr.io/acme@sha256:… but never ghcr.io/acme-evil/x.
func underPath(ref, r string) bool {
	if !strings.HasPrefix(ref, r) {
		return false
	}
	if strings.HasSuffix(r, "/") {
		return true
	}
	rest := ref[len(r):]
	return strings.HasPrefix(rest, "/") || strings.HasPrefix(rest, "@")
}

// ImageNames are the catalog's names (without default), sorted.
func (s Settings) ImageNames() []string {
	names := make([]string, 0, len(s.Images.Catalog))
	for n := range s.Images.Catalog {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// ImageWarnings are what the settings check logs: each trusted image that
// runs under runc.
func (s Settings) ImageWarnings() []string {
	if s.sandboxed() {
		return nil
	}
	var out []string
	for _, name := range s.ImageNames() {
		if s.Images.Catalog[name].Trusted {
			out = append(out, fmt.Sprintf("image %q is trusted and runs under runc, without gVisor or a sandbox RuntimeClass: "+
				"what it adds runs next to users' code with only runc's isolation", name))
		}
	}
	return out
}

// Kubernetes configures the kubernetes backend: where run Pods go and how.
// The runner image is docker.image.
type Kubernetes struct {
	// Namespace holds the run Pods (it must exist, with a deny-all
	// NetworkPolicy for them; the Helm chart creates both).
	Namespace string `yaml:"namespace"`
	// RuntimeClass, if set, runs Pods with that RuntimeClass (e.g. kata or
	// gvisor); it must exist, and is never replaced by the default.
	RuntimeClass string            `yaml:"runtime_class"`
	NodeSelector map[string]string `yaml:"node_selector"`
	// Tolerations let run Pods onto tainted nodes (a node pool kept for runs).
	Tolerations []Toleration `yaml:"tolerations"`
	// Kubeconfig, if set, is used instead of the Pod's own service account
	// (running a worker outside the cluster, e.g. for local tests).
	Kubeconfig string `yaml:"kubeconfig"`
	// ProbeTargets are host:port pairs a run Pod must not reach, besides the
	// API server and the internet (the Helm chart adds the worker itself).
	ProbeTargets []string `yaml:"probe_targets"`
	// ImagePullSecrets name Secrets in Namespace that run and session Pods
	// (and the one-off Pods reading an image's manifest) pull their image
	// with: a private registry's catalog images (the Helm chart's
	// imagePullSecrets).
	ImagePullSecrets []string `yaml:"image_pull_secrets"`
}

// Toleration is a Kubernetes toleration for run Pods.
type Toleration struct {
	Key      string `yaml:"key"`
	Operator string `yaml:"operator"` // Equal (default) or Exists
	Value    string `yaml:"value"`
	Effect   string `yaml:"effect"` // NoSchedule, PreferNoSchedule, NoExecute, or "" for all
}

// Limits are the per-run resource limits.
type Limits struct {
	Memory  Size          `yaml:"memory"`
	CPUs    float64       `yaml:"cpus"`
	PIDs    int64         `yaml:"pids"`
	TmpSize Size          `yaml:"tmp_size"`
	ShmSize Size          `yaml:"shm_size"`
	LogCap  Size          `yaml:"log_cap"`
	Timeout time.Duration `yaml:"timeout"`
	// Sizes are what a run may choose per run (docs/project/plan-v0.6.md, V9): each
	// overrides some of the limits above. Empty: one size, these limits.
	Sizes map[string]RunSize `yaml:"sizes"`
	// DefaultSize is the size of a run that names none, and of every
	// session; it needs no scope. Required with sizes.
	DefaultSize string `yaml:"default_size"`
}

// RunSize is one of limits.sizes: what it leaves out comes from limits.
type RunSize struct {
	Memory  Size          `yaml:"memory"`
	CPUs    float64       `yaml:"cpus"`
	PIDs    int64         `yaml:"pids"`
	TmpSize Size          `yaml:"tmp_size"`
	ShmSize Size          `yaml:"shm_size"`
	Timeout time.Duration `yaml:"timeout"`
}

// Uploads are the storage limits.
type Uploads struct {
	MaxFile  Size `yaml:"max_file"`
	MaxSpace Size `yaml:"max_space"`
}

// Quotas are per-owner limits. An owner is a caller ID: a basic user's name,
// or a token's "<prefix>:<claim>..." (see auth.Principal).
type Quotas struct {
	// MaxSpaces bounds how many spaces one owner may have (0: no limit).
	MaxSpaces int `yaml:"max_spaces"`
	// MaxRuns bounds the runs queued or running in the spaces one creator
	// owns, whoever started them, function calls aside (0: no limit).
	MaxRuns int `yaml:"max_runs"`
	// MaxCalls bounds the function calls queued or running that one caller
	// started, across every function (0: no limit).
	MaxCalls int `yaml:"max_calls"`
	// Owners raise or lower the limits for particular owners; a zero field
	// keeps the default (max_spaces, uploads.max_space, max_runs, max_calls).
	Owners []OwnerQuota `yaml:"owners"`
}

// OwnerQuota is one owner's limits.
type OwnerQuota struct {
	Owner         string `yaml:"owner"`
	MaxSpaces     int    `yaml:"max_spaces"`
	MaxSpaceBytes Size   `yaml:"max_space"`
	MaxRuns       int    `yaml:"max_runs"`
	MaxCalls      int    `yaml:"max_calls"`
}

// Runs configures the run queue and lifecycle.
type Runs struct {
	Concurrency int `yaml:"concurrency"`
	// WorkerMemory is the memory a Docker worker's runs may have together,
	// by their sizes' limits: a run starts only if its size fits in what is
	// left (default 0: runs.concurrency runs of the default size, and at
	// least the largest size). Not used on Kubernetes, where the scheduler
	// reserves each Pod's memory.
	WorkerMemory    Size          `yaml:"worker_memory"`
	Retention       time.Duration `yaml:"retention"`
	StopGrace       time.Duration `yaml:"stop_grace"`
	DependencyCheck string        `yaml:"dependency_check"` // warn | reject
	MaxParameters   Size          `yaml:"max_parameters"`   // a run's parameters, as JSON
	MaxOutput       Size          `yaml:"max_output"`       // the value a notebook returns with nbsandbox.output
	EventRetention  time.Duration `yaml:"event_retention"`  // how long status events can be replayed
	// IdempotencyWindow is how long an Idempotency-Key returns the original
	// run (default 24h).
	IdempotencyWindow time.Duration `yaml:"idempotency_window"`
	// Lease is how long a worker's hold on a run lasts unless renewed (every
	// third of it); a run whose worker went away is taken over after this
	// (default 30s).
	Lease time.Duration `yaml:"lease"`
	// CleanupEvery is how often finished runs, events and keys past their
	// retention are removed (default 1h). Tests shorten it with the
	// retention settings so every cleanup path runs many times.
	CleanupEvery time.Duration `yaml:"cleanup_every"`
}

// The roles a process can have.
const (
	RoleAll    = "all"
	RoleAPI    = "api"
	RoleWorker = "worker"
)

// Executes reports whether this process runs notebooks.
func (s Settings) Executes() bool { return s.Role != RoleAPI }

// Serves reports whether this process serves the API and UI.
func (s Settings) Serves() bool { return s.Role != RoleWorker }

// Functions configures publishing notebooks as functions.
type Functions struct {
	// RequireSchemas refuses to publish a function whose contract lacks
	// input and output schemas (default false: the contract may be inferred).
	RequireSchemas bool `yaml:"require_schemas"`
}

// Spaces configures spaces' expiry: a space with one is deleted by the
// cleanup (runs.cleanup_every) once it has gone unused that long.
type Spaces struct {
	// DefaultExpiry is the expiry of a space created without expires_after
	// (default 0: none). Set, every new space expires: a caller may choose
	// another expiry, but not none.
	DefaultExpiry time.Duration `yaml:"default_expiry"`
	// MaxExpiry is the longest expiry a caller may choose (default 8760h, a
	// year); it bounds default_expiry too.
	MaxExpiry time.Duration `yaml:"max_expiry"`
	// MinExpiry is the shortest (default 1h). For tests only
	// (NBSANDBOX_SPACES_MIN_EXPIRY): it is not a settings-file key.
	MinExpiry time.Duration `yaml:"-"`
}

// Schedules configures scheduled runs (docs/project/plan-scheduled-runs.md).
type Schedules struct {
	// Enabled: API nodes fire schedules, and schedules can be created
	// (default true). Off, the API still lists and deletes them; nothing fires.
	Enabled bool `yaml:"enabled"`
	// MinInterval is the shortest time allowed between two fires of a
	// schedule (default 5m; at least 1m, cron's resolution).
	MinInterval time.Duration `yaml:"min_interval"`
	// MaxPerSpace and MaxPerCreator bound the schedules of one space and of
	// one creator, across spaces (0: no limit).
	MaxPerSpace   int `yaml:"max_per_space"`
	MaxPerCreator int `yaml:"max_per_creator"`
	// Poll is how often an API node looks for due schedules (default 15s).
	// For tests only (NBSANDBOX_SCHEDULES_POLL): it is not a settings-file
	// key, and a waiting fire retries every two polls.
	Poll time.Duration `yaml:"-"`
}

// Default returns the built-in defaults.
func Default() Settings {
	return Settings{
		Listen:      ":8080",
		Role:        "all",
		Backend:     "docker",
		DataDir:     "/srv/nbsandbox",
		DatabaseURL: "postgres://nbsandbox@localhost:5432/nbsandbox?sslmode=disable",
		Storage:     Storage{Kind: "s3", S3: s3store.Config{Endpoint: "localhost:9000", Bucket: "nbsandbox"}},
		UsersFile:   "/etc/nbsandbox/users.yaml",
		LogLevel:    "info",
		Docker:      Docker{Image: "nbsandbox-runner:dev"},
		Limits: Limits{
			Sizes:   map[string]RunSize{},
			Memory:  2 * GiB,
			CPUs:    1,
			PIDs:    256,
			TmpSize: 256 * MiB,
			ShmSize: 64 * MiB,
			LogCap:  10 * MiB,
			Timeout: 10 * time.Minute,
		},
		Uploads: Uploads{MaxFile: 50 * MiB, MaxSpace: 500 * MiB},
		Runs: Runs{
			Concurrency:       2,
			Retention:         30 * 24 * time.Hour,
			StopGrace:         5 * time.Second,
			DependencyCheck:   "warn",
			MaxParameters:     1 * MiB,
			MaxOutput:         1 * MiB,
			EventRetention:    24 * time.Hour,
			IdempotencyWindow: 24 * time.Hour,
			CleanupEvery:      time.Hour,
			Lease:             30 * time.Second,
		},
		Schedules:     Schedules{Enabled: true, MinInterval: 5 * time.Minute, MaxPerSpace: 20, MaxPerCreator: 100, Poll: 15 * time.Second},
		Spaces:        Spaces{MaxExpiry: 8760 * time.Hour, MinExpiry: time.Hour},
		ShutdownGrace: 60 * time.Second,
		Audit:         Audit{Enabled: true, Retention: 90 * 24 * time.Hour, Downloads: true},
		Packages: Packages{Enabled: false, IndexURL: "https://pypi.org/simple", Allowed: []string{}, Hosts: []string{}, MaxSize: GiB,
			BuildTimeout: 10 * time.Minute, Retention: 30 * 24 * time.Hour, CacheSize: 20 * GiB,
			BuilderImage: "nbsandbox-runner-builder:dev", Network: "bridge"},
		Sessions: Sessions{Enabled: true, Idle: 30 * time.Minute, Max: 8 * time.Hour, PerUser: 2, PerWorker: 4,
			WriteBack: 5 * time.Minute, MaxMessage: 2 * MiB, Retention: 7 * 24 * time.Hour, Listen: ":8091"},
		Connections: Connections{Enabled: false, Allowed: []string{}, Secrets: ConnectionSecrets{Provider: SecretsBuiltin,
			Vault: VaultSettings{Mount: "secret", Prefix: "nbsandbox/connections", AuthMount: "kubernetes", References: []string{}}},
			Gateway: Gateway{Address: "nbsandbox-gateway:3128"}, FetcherImage: "nbsandbox-fetcher:dev", FetcherMemory: 512 * MiB, FetcherCPUs: 1, FetcherSpill: 4 * GiB,
			FetcherHTTPMemory: 128 * MiB, FetcherHTTPCPUs: 0.25,
			Defined: []DefinedConnection{}, Writes: ConnectionWrites{Enabled: true, MaxBytes: GiB}},
		UI: UI{Enabled: false, Listen: "127.0.0.1:8090", Auth: "none",
			Session: UISession{Idle: time.Hour, Max: 12 * time.Hour},
			OIDC: UIOIDC{Scopes: []string{"openid", "profile", auth.ScopeRead, auth.ScopeSpacesWrite, auth.ScopeFilesWrite,
				auth.ScopeRuns, auth.ScopeSessions, auth.ScopeFunctionsInvoke, auth.ScopeFunctionsPublish, auth.ScopeConnections}}},
		Auth: Auth{LoginLimit: LoginLimit{Failures: new5(), Refill: time.Minute}, TrustedProxies: []string{}, GroupsMaxAge: auth.DefaultGroupsMaxAge},
	}
}

func new5() *int { n := 5; return &n }

// Load reads the YAML file at path (if path is not empty) over the defaults,
// applies environment overrides, and validates the result. All validation
// problems are returned together.
func Load(path string, getenv func(string) string) (Settings, error) {
	s := Default()
	if path != "" {
		b, err := os.ReadFile(path) //nolint:gosec // path comes from the operator
		if err != nil {
			return s, fmt.Errorf("read settings: %w", err)
		}
		dec := yaml.NewDecoder(bytes.NewReader(b))
		dec.KnownFields(true) // a misspelled key is an error, not silently ignored
		// An empty file decodes to io.EOF and means "all defaults".
		if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) {
			return s, fmt.Errorf("parse settings %s: %w", path, err)
		}
	}
	if err := applyAuthEnv(&s, getenv); err != nil {
		return s, err
	}
	if err := applyEnv(&s, getenv); err != nil {
		return s, err
	}
	// The data folder (and the users file, often inside it) is bind-mounted
	// at the same path in containers, and Docker cleans a mount's path:
	// ".../work/../data" is mounted at ".../data". Use the same, clean paths.
	for _, p := range []*string{&s.DataDir, &s.UsersFile} {
		if *p != "" {
			*p = filepath.Clean(*p)
		}
	}
	return s, s.Validate()
}

// Authentication overrides: NBSANDBOX_AUTH_BASIC (true/false),
// NBSANDBOX_TRUSTED_PROXIES (comma separated), NBSANDBOX_LOGIN_LIMIT_FAILURES,
// and NBSANDBOX_OIDC_ISSUER, _AUDIENCE, _JWKS_URL, _ID_PREFIX, _ID_CLAIMS
// (comma separated), _GROUPS_CLAIM, _INTROSPECTION_CLIENT_ID,
// _INTROSPECTION_CLIENT_SECRET, _INTROSPECTION_CACHE, and
// NBSANDBOX_AUTH_GROUPS_MAX_AGE. Setting the issuer turns OIDC on.
func applyAuthEnv(s *Settings, getenv func(string) string) error {
	if v := getenv("NBSANDBOX_AUTH_BASIC"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_AUTH_BASIC: %w", err)
		}
		s.Auth.Basic = &b
	}
	if v := getenv("NBSANDBOX_OIDC_ISSUER"); v != "" && s.Auth.OIDC == nil {
		s.Auth.OIDC = &auth.OIDCConfig{}
	}
	if v := getenv("NBSANDBOX_TRUSTED_PROXIES"); v != "" {
		s.Auth.TrustedProxies = strings.Split(v, ",")
	}
	if v := getenv("NBSANDBOX_LOGIN_LIMIT_FAILURES"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_LOGIN_LIMIT_FAILURES: %w", err)
		}
		s.Auth.LoginLimit.Failures = &n
	}
	if v := getenv("NBSANDBOX_AUTH_GROUPS_MAX_AGE"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_AUTH_GROUPS_MAX_AGE: %w", err)
		}
		s.Auth.GroupsMaxAge = d
	}
	o := s.Auth.OIDC
	if o == nil {
		return nil
	}
	if v := getenv("NBSANDBOX_OIDC_INTROSPECTION_CLIENT_SECRET"); v != "" {
		if o.Introspection == nil {
			o.Introspection = &auth.IntrospectionConfig{}
		}
		o.Introspection.ClientSecret = v
	}
	if v := getenv("NBSANDBOX_OIDC_INTROSPECTION_CLIENT_ID"); v != "" {
		if o.Introspection == nil {
			o.Introspection = &auth.IntrospectionConfig{}
		}
		o.Introspection.ClientID = v
	}
	if v := getenv("NBSANDBOX_OIDC_INTROSPECTION_CACHE"); v != "" && o.Introspection != nil {
		d, err := time.ParseDuration(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_OIDC_INTROSPECTION_CACHE: %w", err)
		}
		o.Introspection.Cache = d
	}
	for name, p := range map[string]*string{
		"NBSANDBOX_OIDC_ISSUER": &o.Issuer, "NBSANDBOX_OIDC_AUDIENCE": &o.Audience,
		"NBSANDBOX_OIDC_JWKS_URL": &o.JWKSURL, "NBSANDBOX_OIDC_ID_PREFIX": &o.IDPrefix,
		"NBSANDBOX_OIDC_GROUPS_CLAIM": &o.GroupsClaim,
	} {
		if v := getenv(name); v != "" {
			*p = v
		}
	}
	if v := getenv("NBSANDBOX_OIDC_ID_CLAIMS"); v != "" {
		o.IDClaims = nil
		for _, c := range strings.Split(v, ",") {
			if c = strings.TrimSpace(c); c != "" {
				o.IDClaims = append(o.IDClaims, c)
			}
		}
	}
	return nil
}

// Environment overrides. DOCKER_HOST is honoured when docker.host is unset.
func applyEnv(s *Settings, getenv func(string) string) error {
	str := map[string]*string{
		"NBSANDBOX_LISTEN":                  &s.Listen,
		"NBSANDBOX_DATA_DIR":                &s.DataDir,
		"NBSANDBOX_DATABASE_URL":            &s.DatabaseURL,
		"NBSANDBOX_STORAGE":                 &s.Storage.Kind,
		"NBSANDBOX_S3_ENDPOINT":             &s.Storage.S3.Endpoint,
		"NBSANDBOX_S3_BUCKET":               &s.Storage.S3.Bucket,
		"NBSANDBOX_S3_REGION":               &s.Storage.S3.Region,
		"NBSANDBOX_S3_PREFIX":               &s.Storage.S3.Prefix,
		"NBSANDBOX_S3_ACCESS_KEY":           &s.Storage.S3.AccessKey,
		"NBSANDBOX_S3_SECRET_KEY":           &s.Storage.S3.SecretKey,
		"NBSANDBOX_AZURE_ACCOUNT_URL":       &s.Storage.Azure.AccountURL,
		"NBSANDBOX_AZURE_CONNECTION_STRING": &s.Storage.Azure.ConnectionString,
		"NBSANDBOX_AZURE_CONTAINER":         &s.Storage.Azure.Container,
		"NBSANDBOX_AZURE_PREFIX":            &s.Storage.Azure.Prefix,
		"NBSANDBOX_USERS_FILE":              &s.UsersFile,
		"NBSANDBOX_LOG_LEVEL":               &s.LogLevel,
		"NBSANDBOX_ROLE":                    &s.Role,
		"NBSANDBOX_BACKEND":                 &s.Backend,
		"NBSANDBOX_K8S_NAMESPACE":           &s.Kubernetes.Namespace,
		"NBSANDBOX_K8S_RUNTIME_CLASS":       &s.Kubernetes.RuntimeClass,
		"NBSANDBOX_KUBECONFIG":              &s.Kubernetes.Kubeconfig,
		"NBSANDBOX_WORKER_ID":               &s.WorkerID,
		"NBSANDBOX_DOCKER_HOST":             &s.Docker.Host,
		"NBSANDBOX_DOCKER_RUNTIME":          &s.Docker.Runtime,
		"NBSANDBOX_RUNNER_IMAGE":            &s.Docker.Image,
		"NBSANDBOX_UI_LISTEN":               &s.UI.Listen,
		"NBSANDBOX_UI_AUTH":                 &s.UI.Auth,
		"NBSANDBOX_PACKAGES_INDEX_URL":      &s.Packages.IndexURL,
		"NBSANDBOX_PACKAGES_BUILDER_IMAGE":  &s.Packages.BuilderImage,
		"NBSANDBOX_PACKAGES_NETWORK":        &s.Packages.Network,
		"NBSANDBOX_UI_PUBLIC_URL":           &s.UI.PublicURL,
		"NBSANDBOX_UI_OIDC_CLIENT_ID":       &s.UI.OIDC.ClientID,
		"NBSANDBOX_UI_OIDC_CLIENT_SECRET":   &s.UI.OIDC.ClientSecret,
		"NBSANDBOX_SESSIONS_LISTEN":         &s.Sessions.Listen,
		"NBSANDBOX_SESSIONS_ADDRESS":        &s.Sessions.Address,
		"NBSANDBOX_SESSIONS_SECRET":         &s.Sessions.Secret,
		"NBSANDBOX_CONNECTIONS_PROVIDER":    &s.Connections.Secrets.Provider,
		"NBSANDBOX_CONNECTIONS_MASTER_KEY":  &s.Connections.Secrets.MasterKey,
		"NBSANDBOX_CONNECTIONS_NAMESPACE":   &s.Connections.Secrets.Namespace,
		"NBSANDBOX_GATEWAY_ADDRESS":         &s.Connections.Gateway.Address,
		"NBSANDBOX_GATEWAY_KEY":             &s.Connections.Gateway.Key,
		"NBSANDBOX_FETCHER_IMAGE":           &s.Connections.FetcherImage,
		"NBSANDBOX_VAULT_ADDRESS":           &s.Connections.Secrets.Vault.Address,
		"NBSANDBOX_VAULT_TOKEN":             &s.Connections.Secrets.Vault.Token,
	}
	for k, p := range str {
		if v := getenv(k); v != "" {
			*p = v
		}
	}
	if s.Docker.Host == "" {
		s.Docker.Host = getenv("DOCKER_HOST")
	}
	if v := getenv("NBSANDBOX_UI_ENABLED"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_UI_ENABLED: %w", err)
		}
		s.UI.Enabled = b
	}
	if v := getenv("NBSANDBOX_UI_NO_LOGIN_BEYOND_LOOPBACK"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_UI_NO_LOGIN_BEYOND_LOOPBACK: %w", err)
		}
		s.UI.NoLoginBeyondLoopback = b
	}
	if v := getenv("NBSANDBOX_CONNECTIONS_ALLOWED"); v != "" {
		s.Connections.Allowed = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	if v := getenv("NBSANDBOX_PACKAGES_ALLOWED"); v != "" {
		s.Packages.Allowed = strings.FieldsFunc(v, func(r rune) bool { return r == ',' || r == ' ' })
	}
	if v := getenv("NBSANDBOX_UI_OIDC_SCOPES"); v != "" {
		s.UI.OIDC.Scopes = strings.Fields(strings.ReplaceAll(v, ",", " "))
	}
	durations := map[string]*time.Duration{
		"NBSANDBOX_RUN_TIMEOUT":            &s.Limits.Timeout,
		"NBSANDBOX_UI_SESSION_IDLE":        &s.UI.Session.Idle,
		"NBSANDBOX_AUDIT_RETENTION":        &s.Audit.Retention,
		"NBSANDBOX_PACKAGES_TIMEOUT":       &s.Packages.BuildTimeout,
		"NBSANDBOX_UI_SESSION_MAX":         &s.UI.Session.Max,
		"NBSANDBOX_SHUTDOWN_GRACE":         &s.ShutdownGrace,
		"NBSANDBOX_RUN_RETENTION":          &s.Runs.Retention,
		"NBSANDBOX_RUN_LEASE":              &s.Runs.Lease,
		"NBSANDBOX_EVENT_RETENTION":        &s.Runs.EventRetention,
		"NBSANDBOX_IDEMPOTENCY_WINDOW":     &s.Runs.IdempotencyWindow,
		"NBSANDBOX_CLEANUP_EVERY":          &s.Runs.CleanupEvery,
		"NBSANDBOX_SESSIONS_IDLE":          &s.Sessions.Idle,
		"NBSANDBOX_SESSIONS_MAX":           &s.Sessions.Max,
		"NBSANDBOX_SCHEDULES_MIN_INTERVAL": &s.Schedules.MinInterval,
		"NBSANDBOX_SCHEDULES_POLL":         &s.Schedules.Poll,
		"NBSANDBOX_SPACES_DEFAULT_EXPIRY":  &s.Spaces.DefaultExpiry,
		"NBSANDBOX_SPACES_MAX_EXPIRY":      &s.Spaces.MaxExpiry,
		"NBSANDBOX_SPACES_MIN_EXPIRY":      &s.Spaces.MinExpiry,
	}
	for k, p := range durations {
		if v := getenv(k); v != "" {
			d, err := time.ParseDuration(v)
			if err != nil {
				return fmt.Errorf("%s: %w", k, err)
			}
			*p = d
		}
	}
	for name, p := range map[string]*bool{
		"NBSANDBOX_S3_TLS":                     &s.Storage.S3.TLS,
		"NBSANDBOX_S3_CREATE_BUCKET":           &s.Storage.S3.CreateBucket,
		"NBSANDBOX_AZURE_CREATE_CONTAINER":     &s.Storage.Azure.CreateContainer,
		"NBSANDBOX_REQUIRE_SCHEMAS":            &s.Functions.RequireSchemas,
		"NBSANDBOX_AUDIT_ENABLED":              &s.Audit.Enabled,
		"NBSANDBOX_PACKAGES_ENABLED":           &s.Packages.Enabled,
		"NBSANDBOX_AUDIT_DOWNLOADS":            &s.Audit.Downloads,
		"NBSANDBOX_SESSIONS_ENABLED":           &s.Sessions.Enabled,
		"NBSANDBOX_CONNECTIONS_ENABLED":        &s.Connections.Enabled,
		"NBSANDBOX_CONNECTIONS_WRITES_ENABLED": &s.Connections.Writes.Enabled,
		"NBSANDBOX_SCHEDULES_ENABLED":          &s.Schedules.Enabled,
	} {
		if v := getenv(name); v != "" {
			b, err := strconv.ParseBool(v)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			*p = b
		}
	}
	if v := getenv("NBSANDBOX_K8S_PROBE_TARGETS"); v != "" {
		s.Kubernetes.ProbeTargets = strings.Split(v, ",")
	}
	for name, p := range map[string]*int{
		"NBSANDBOX_SESSIONS_PER_USER":         &s.Sessions.PerUser,
		"NBSANDBOX_SESSIONS_PER_WORKER":       &s.Sessions.PerWorker,
		"NBSANDBOX_SCHEDULES_MAX_PER_SPACE":   &s.Schedules.MaxPerSpace,
		"NBSANDBOX_SCHEDULES_MAX_PER_CREATOR": &s.Schedules.MaxPerCreator,
	} {
		if v := getenv(name); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			*p = n
		}
	}
	if v := getenv("NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES"); v != "" {
		z, err := ParseSize(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_CONNECTIONS_WRITES_MAX_BYTES: %w", err)
		}
		s.Connections.Writes.MaxBytes = z
	}
	if v := getenv("NBSANDBOX_RUN_WORKER_MEMORY"); v != "" {
		z, err := ParseSize(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_RUN_WORKER_MEMORY: %w", err)
		}
		s.Runs.WorkerMemory = z
	}
	if v := getenv("NBSANDBOX_RUN_CONCURRENCY"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil {
			return fmt.Errorf("NBSANDBOX_RUN_CONCURRENCY: %w", err)
		}
		s.Runs.Concurrency = n
	}
	return nil
}

// Validate returns every problem at once, joined.
// NeedsUsers reports whether users.yaml is used: for basic auth on the API,
// or the web UI's own sign-in form (ui.auth basic) and its no-sign-in mode
// (auth none). A web UI signing in with OIDC needs none.
func (s Settings) NeedsUsers() bool {
	return s.Auth.BasicEnabled() || (s.UI.Enabled && s.UI.Auth != string(uiauth.ModeOIDC))
}

func (s Settings) Validate() error {
	var errs []error
	add := func(format string, args ...any) { errs = append(errs, fmt.Errorf(format, args...)) }

	if s.Listen == "" {
		add("listen: must not be empty")
	}
	switch s.Role {
	case RoleAll, RoleAPI, RoleWorker:
	default:
		add("role: must be all, api or worker, got %q", s.Role)
	}
	switch s.Backend {
	case "docker":
	case "kubernetes":
		if s.Kubernetes.Namespace == "" {
			add("kubernetes.namespace: required with backend kubernetes")
		}
		if s.Docker.Runtime != "" {
			add("docker.runtime: not used with backend kubernetes; set kubernetes.runtime_class")
		}
	default:
		add("backend: must be docker or kubernetes, got %q", s.Backend)
	}
	if s.Runs.Lease < 3*time.Second || s.Runs.Lease > 10*time.Minute {
		add("runs.lease: must be between 3s and 10m, got %s", s.Runs.Lease)
	}
	if u, err := url.Parse(s.DatabaseURL); s.DatabaseURL == "" || err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") || u.Host == "" {
		add("database_url: must be a postgres:// URL with a host (set NBSANDBOX_DATABASE_URL)")
	}
	switch s.Storage.Kind {
	case "s3":
		if s.Storage.S3.Endpoint == "" || s.Storage.S3.Bucket == "" {
			add("storage.s3: endpoint and bucket are required")
		}
	case "azure":
		if s.Storage.Azure.Container == "" || (s.Storage.Azure.AccountURL == "" && s.Storage.Azure.ConnectionString == "") {
			add("storage.azure: container and account_url (or connection_string) are required")
		}
	default:
		add("storage.kind: must be s3 or azure, got %q", s.Storage.Kind)
	}
	if !filepath.IsAbs(s.DataDir) {
		add("data_dir: must be an absolute path, got %q", s.DataDir)
	}
	if s.UsersFile == "" && s.NeedsUsers() {
		add("users_file: must not be empty while basic auth or the web UI is on")
	}
	if _, err := auth.NewTrustedProxies(s.Auth.TrustedProxies); err != nil {
		add("auth.trusted_proxies: %v", err)
	}
	if f, _ := s.Auth.LoginLimit.Allowance(); f < 0 {
		add("auth.login_limit.failures: must not be negative (0 turns the limit off)")
	}
	if !s.Auth.BasicEnabled() && s.Auth.OIDC == nil {
		add("auth: basic auth is off and no OIDC provider is set: nobody could sign in")
	}
	if s.Auth.GroupsMaxAge < time.Second || s.Auth.GroupsMaxAge > 30*24*time.Hour {
		add("auth.groups_max_age: must be between 1s and 720h, got %s", s.Auth.GroupsMaxAge)
	}
	if s.Auth.OIDC != nil {
		if err := s.Auth.OIDC.Validate(); err != nil {
			errs = append(errs, err)
		}
	}
	switch s.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		add("log_level: must be debug, info, warn or error, got %q", s.LogLevel)
	}
	switch s.Docker.Runtime {
	case "", "runsc":
	default:
		add("docker.runtime: must be empty (runc) or \"runsc\", got %q", s.Docker.Runtime)
	}
	if s.Docker.Image == "" {
		add("docker.image: must not be empty")
	}
	s.validateImages(add)
	if s.Docker.Host != "" {
		u, err := url.Parse(s.Docker.Host)
		if err != nil || (u.Scheme != "unix" && u.Scheme != "tcp" && u.Scheme != "npipe") {
			add("docker.host: must be a unix://, tcp:// or npipe:// URL, got %q", s.Docker.Host)
		}
	}
	if s.Limits.Memory < 128*MiB {
		add("limits.memory: must be at least 128MiB, got %s", s.Limits.Memory)
	}
	if s.Limits.CPUs <= 0 {
		add("limits.cpus: must be positive, got %v", s.Limits.CPUs)
	}
	if s.Limits.PIDs < 16 {
		add("limits.pids: must be at least 16, got %d", s.Limits.PIDs)
	}
	if s.Limits.TmpSize <= 0 || s.Limits.TmpSize >= s.Limits.Memory {
		add("limits.tmp_size: must be positive and below limits.memory (tmpfs counts toward memory), got %s", s.Limits.TmpSize)
	}
	if s.Limits.ShmSize <= 0 {
		add("limits.shm_size: must be positive, got %s", s.Limits.ShmSize)
	}
	if s.Limits.LogCap < 64*KiB {
		add("limits.log_cap: must be at least 64KiB, got %s", s.Limits.LogCap)
	}
	if s.Limits.Timeout < time.Second {
		add("limits.timeout: must be at least 1s, got %s", s.Limits.Timeout)
	}
	switch {
	case len(s.Limits.Sizes) == 0 && s.Limits.DefaultSize != "":
		add("limits.default_size: there are no limits.sizes, got %q", s.Limits.DefaultSize)
	case len(s.Limits.Sizes) > 0:
		if _, ok := s.Limits.Sizes[s.Limits.DefaultSize]; !ok {
			add("limits.default_size: must be one of limits.sizes, got %q", s.Limits.DefaultSize)
		}
		for name, z := range s.Limits.Sizes {
			eff := s.Limits.Of(name)
			switch {
			case !sizeName.MatchString(name):
				add("limits.sizes: a size's name has only a-z, 0-9, _ and -, starting with a letter (it is a scope's suffix), got %q", name)
			case z.Memory < 0 || z.CPUs < 0 || z.PIDs < 0 || z.TmpSize < 0 || z.ShmSize < 0 || z.Timeout < 0:
				add("limits.sizes.%s: limits can't be negative", name)
			case eff.Memory < 128*MiB || eff.TmpSize >= eff.Memory || (z.Timeout != 0 && z.Timeout < time.Second):
				add("limits.sizes.%s: memory at least 128MiB, tmp_size below it, timeout at least 1s", name)
			}
		}
	}
	if s.Uploads.MaxFile <= 0 || s.Uploads.MaxSpace < s.Uploads.MaxFile {
		add("uploads: max_file must be positive and max_space at least max_file, got %s / %s", s.Uploads.MaxFile, s.Uploads.MaxSpace)
	}
	if s.Quotas.MaxSpaces < 0 {
		add("quotas.max_spaces: must be 0 (no limit) or more, got %d", s.Quotas.MaxSpaces)
	}
	if s.Quotas.MaxRuns < 0 || s.Quotas.MaxCalls < 0 {
		add("quotas.max_runs and quotas.max_calls: must be 0 (no limit) or more, got %d and %d", s.Quotas.MaxRuns, s.Quotas.MaxCalls)
	}
	seen := map[string]bool{}
	for i, o := range s.Quotas.Owners {
		switch {
		case o.Owner == "":
			add("quotas.owners[%d]: owner is required", i)
		case seen[o.Owner]:
			add("quotas.owners[%d]: owner %q is listed twice", i, o.Owner)
		case o.MaxSpaces < 0 || o.MaxSpaceBytes < 0 || (o.MaxSpaceBytes > 0 && o.MaxSpaceBytes < s.Uploads.MaxFile):
			add("quotas.owners[%d]: max_spaces must not be negative, and max_space must be 0 or at least uploads.max_file", i)
		case o.MaxRuns < 0 || o.MaxCalls < 0:
			add("quotas.owners[%d]: max_runs and max_calls must not be negative", i)
		}
		seen[o.Owner] = true
	}
	if s.Runs.Concurrency < 1 {
		add("runs.concurrency: must be at least 1, got %d", s.Runs.Concurrency)
	}
	switch largest := s.Limits.Largest(); {
	case s.Runs.WorkerMemory < 0:
		add("runs.worker_memory: must not be negative, got %s", s.Runs.WorkerMemory)
	case s.Runs.WorkerMemory > 0 && s.Backend == "kubernetes":
		add("runs.worker_memory: not used with backend kubernetes (the scheduler reserves each run's memory)")
	case s.Runs.WorkerMemory > 0 && s.Runs.WorkerMemory < largest:
		add("runs.worker_memory: must be at least the largest size's memory (%s), got %s", largest, s.Runs.WorkerMemory)
	}
	if s.Runs.Retention < time.Minute {
		add("runs.retention: must be at least 1m, got %s", s.Runs.Retention)
	}
	if s.Runs.StopGrace < 0 || s.Runs.StopGrace > time.Minute {
		add("runs.stop_grace: must be between 0 and 1m, got %s", s.Runs.StopGrace)
	}
	if s.Runs.MaxParameters < 1*KiB || s.Runs.MaxParameters > 16*MiB {
		add("runs.max_parameters: must be between 1KiB and 16MiB, got %s", s.Runs.MaxParameters)
	}
	if s.Runs.MaxOutput < 1*KiB || s.Runs.MaxOutput > 64*MiB {
		add("runs.max_output: must be between 1KiB and 64MiB, got %s", s.Runs.MaxOutput)
	}
	if s.Runs.EventRetention < time.Minute {
		add("runs.event_retention: must be at least 1m, got %s", s.Runs.EventRetention)
	}
	if s.Runs.IdempotencyWindow < time.Minute {
		add("runs.idempotency_window: must be at least 1m, got %s", s.Runs.IdempotencyWindow)
	}
	if s.Runs.CleanupEvery < 10*time.Second || s.Runs.CleanupEvery > 24*time.Hour {
		add("runs.cleanup_every: must be between 10s and 24h, got %s", s.Runs.CleanupEvery)
	}
	if sc := s.Schedules; sc.MinInterval < time.Minute || sc.MinInterval > 24*time.Hour {
		add("schedules.min_interval: must be between 1m and 24h, got %s", sc.MinInterval)
	}
	switch sp := s.Spaces; {
	case sp.MinExpiry <= 0:
		add("spaces: the shortest expiry (NBSANDBOX_SPACES_MIN_EXPIRY) must be positive, got %s", sp.MinExpiry)
	case sp.MaxExpiry < sp.MinExpiry:
		add("spaces.max_expiry: must be at least %s, got %s", sp.MinExpiry, sp.MaxExpiry)
	case sp.DefaultExpiry != 0 && (sp.DefaultExpiry < sp.MinExpiry || sp.DefaultExpiry > sp.MaxExpiry):
		add("spaces.default_expiry: must be 0 (no expiry) or between %s and spaces.max_expiry (%s), got %s",
			sp.MinExpiry, sp.MaxExpiry, sp.DefaultExpiry)
	}
	if sc := s.Schedules; sc.MaxPerSpace < 0 || sc.MaxPerCreator < 0 {
		add("schedules.max_per_space and max_per_creator: must be 0 (no limit) or more, got %d and %d", sc.MaxPerSpace, sc.MaxPerCreator)
	}
	if p := s.Schedules.Poll; p < time.Second || p > time.Minute {
		add("NBSANDBOX_SCHEDULES_POLL: must be between 1s and 1m, got %s", p)
	}
	switch s.Runs.DependencyCheck {
	case "warn", "reject":
	default:
		add("runs.dependency_check: must be warn or reject, got %q", s.Runs.DependencyCheck)
	}
	if ss := s.Sessions; ss.Enabled {
		if ss.Idle < 10*time.Second || ss.Max < ss.Idle || ss.Max > 7*24*time.Hour {
			add("sessions: idle must be at least 10s, and max between idle and 168h, got %s and %s", ss.Idle, ss.Max)
		}
		if ss.PerUser < 0 || ss.PerWorker < 1 {
			add("sessions: per_user must be 0 (no limit) or more, and per_worker at least 1, got %d and %d", ss.PerUser, ss.PerWorker)
		}
		if ss.WriteBack < 10*time.Second || ss.WriteBack > time.Hour {
			add("sessions.write_back: must be between 10s and 1h, got %s", ss.WriteBack)
		}
		if ss.MaxMessage < 64*KiB || ss.MaxMessage > 64*MiB {
			add("sessions.max_message: must be between 64KiB and 64MiB, got %s", ss.MaxMessage)
		}
		if ss.Retention < time.Minute {
			add("sessions.retention: must be at least 1m, got %s", ss.Retention)
		}
		if s.Role == RoleAPI || s.Role == RoleWorker {
			// No secret: sessions stay off on this process (SessionsOn), so a
			// cluster upgraded without one still starts.
			if ss.Secret != "" && len(ss.Secret) < 16 {
				add("sessions.secret: must be at least 16 characters (the same long random value on every process)")
			}
			if _, _, err := net.SplitHostPort(ss.Listen); s.Role == RoleWorker && err != nil {
				add("sessions.listen: a worker's internal listener for API nodes, host:port or :port, got %q", ss.Listen)
			}
		}
	}
	if c := s.Connections; c.Enabled {
		switch c.Secrets.Provider {
		case SecretsBuiltin:
			if k, err := base64.StdEncoding.DecodeString(c.Secrets.MasterKey); err != nil || len(k) != 32 {
				add("connections.secrets.master_key: the built-in secret store needs 32 random bytes, base64 (openssl rand -base64 32)")
			}
		case SecretsKubernetes:
			if s.Backend != "kubernetes" {
				add("connections.secrets.provider: kubernetes needs the Kubernetes backend")
			}
		case SecretsVault:
			v := c.Secrets.Vault
			if s.Backend != "kubernetes" {
				add("connections.secrets.provider: vault needs the Kubernetes backend (fetchers log in with their service account)")
			}
			if u, err := url.Parse(v.Address); err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
				add("connections.secrets.vault.address: an http(s) URL, got %q", v.Address)
			}
			if v.FetcherRole == "" || v.FetcherServiceAccount == "" || (v.Role == "" && v.Token == "") {
				add("connections.secrets.vault: fetcher_role, fetcher_service_account, and role (or token) are needed")
			}
		default:
			add("connections.secrets.provider: must be %s, %s or %s, got %q", SecretsBuiltin, SecretsKubernetes, SecretsVault, c.Secrets.Provider)
		}
		if _, err := GatewayKey(c.Gateway.Key); err != nil {
			add("connections.gateway.key: %v", err)
		}
		if h, _, err := net.SplitHostPort(c.Gateway.Address); err != nil || h == "" {
			add("connections.gateway.address: host:port, got %q", c.Gateway.Address)
		}
		if strings.TrimSpace(c.FetcherImage) == "" {
			add("connections.fetcher_image must be set")
		}
		if c.FetcherMemory < 256*MiB || c.FetcherCPUs <= 0 {
			add("connections: fetcher_memory must be at least 256MiB and fetcher_cpus positive (got %s, %v)", c.FetcherMemory, c.FetcherCPUs)
		}
		if c.FetcherSpill != 0 && c.FetcherSpill < 256*MiB {
			add("connections.fetcher_spill: 0 (spill to /tmp, in memory) or at least 256MiB, got %s", c.FetcherSpill)
		}
		if c.FetcherHTTPMemory < 64*MiB || c.FetcherHTTPCPUs <= 0 {
			add("connections: fetcher_http_memory must be at least 64MiB and fetcher_http_cpus positive (got %s, %v)", c.FetcherHTTPMemory, c.FetcherHTTPCPUs)
		}
		if c.Writes.MaxBytes < MiB {
			add("connections.writes.max_bytes: at least 1MiB (what one run may write), got %s", c.Writes.MaxBytes)
		}
		for _, a := range c.Allowed {
			if err := ValidAllowedEntry(a); err != nil {
				add("connections.allowed: %v", err)
			}
		}
	}
	if p := s.Packages; p.Enabled {
		if s.Backend == "kubernetes" && !s.Connections.Enabled {
			add("packages.enabled: on Kubernetes, builds reach the package index through the egress gateway: turn connections on (connections.enabled)")
		}
		if u, err := url.Parse(p.IndexURL); err != nil || u.Scheme != "https" || u.Host == "" {
			add("packages.index_url: must be an https URL, got %q", p.IndexURL)
		}
		if strings.TrimSpace(p.BuilderImage) == "" || strings.TrimSpace(p.Network) == "" {
			add("packages: builder_image and network must be set")
		}
	}
	if p := s.Packages; p.MaxSize < MiB || p.MaxSize > 50*GiB || p.CacheSize < p.MaxSize {
		add("packages: max_size must be between 1MiB and 50GiB, and cache_size at least max_size (got %s, %s)", p.MaxSize, p.CacheSize)
	}
	if p := s.Packages; p.BuildTimeout < time.Minute || p.BuildTimeout > 2*time.Hour || p.Retention < 24*time.Hour {
		add("packages: build_timeout must be between 1m and 2h, and retention at least 24h (got %s, %s)", p.BuildTimeout, p.Retention)
	}
	for _, a := range s.Packages.Allowed {
		if _, err := packages.Parse([]byte(a)); err != nil || strings.ContainsAny(a, "=<>!~;[ ") {
			add("packages.allowed: %q is not a distribution name", a)
		}
	}
	if s.Audit.Retention < 24*time.Hour || s.Audit.Retention > 10*365*24*time.Hour {
		add("audit.retention: must be between 24h and 87600h (10 years), got %s", s.Audit.Retention)
	}
	if s.UI.Enabled && s.UI.Listen == "" {
		add("ui.listen: must not be empty when ui.enabled is true")
	}
	if s.UI.Enabled && s.UI.Listen == s.Listen {
		add("ui.listen: must differ from listen (the UI needs its own port)")
	}
	if s.UI.Enabled {
		if err := s.UI.SignIn().Validate("ui"); err != nil {
			errs = append(errs, err)
		}
		switch uiauth.Mode(s.UI.Auth) {
		case uiauth.ModeNone:
			if !IsLoopback(s.UI.Listen) && !s.UI.NoLoginBeyondLoopback {
				add("ui.listen: without sign-in (ui.auth: none) anyone who reaches the UI acts as any user, so it listens on loopback only, "+
					"got %q; set ui.auth to basic or oidc", s.UI.Listen)
			}
		case uiauth.ModeOIDC:
			if s.Auth.OIDC == nil {
				add("ui.auth: oidc signs in with the identity provider in auth.oidc, which is not set")
			}
		}
	}
	if s.ShutdownGrace < 0 {
		add("shutdown_grace: must not be negative, got %s", s.ShutdownGrace)
	}
	return errors.Join(errs...)
}

// ValidAllowedEntry checks one connections.allowed entry: a CIDR range
// ("10.0.0.0/8"), a host name ("db.internal") or a "*.domain" pattern.
func ValidAllowedEntry(e string) error {
	if strings.Contains(e, "/") {
		if _, err := netip.ParsePrefix(e); err != nil {
			return fmt.Errorf("%q is not a CIDR range", e)
		}
		return nil
	}
	h := strings.TrimPrefix(e, "*.")
	if h == "" || strings.ContainsAny(h, "*/:@ ") || strings.HasPrefix(h, ".") || strings.HasSuffix(h, ".") {
		return fmt.Errorf("%q is not a host name, *.domain pattern or CIDR range", e)
	}
	return nil
}

// sizeName is a run size's name: a scope's suffix (nbsandbox.size.<name>).
var sizeName = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

// Largest is the largest memory a run can have: of the largest size, or
// limits.memory without sizes.
func (l Limits) Largest() Size {
	m := l.Memory
	if len(l.Sizes) > 0 {
		m = 0
	}
	for name := range l.Sizes {
		m = max(m, l.Of(name).Memory)
	}
	return m
}

// WorkerMemory is the memory a worker's runs may have together
// (runs.worker_memory): the setting, or runs.concurrency runs of the
// default size and at least the largest size. 0 on Kubernetes, where
// runs are counted only (the scheduler reserves each Pod's memory).
func (s Settings) WorkerMemory() int64 {
	if s.Backend == "kubernetes" {
		return 0
	}
	if s.Runs.WorkerMemory > 0 {
		return int64(s.Runs.WorkerMemory)
	}
	def := s.Limits.Of(s.Limits.DefaultSize).Memory
	return int64(max(Size(s.Runs.Concurrency)*def, s.Limits.Largest()))
}

// Of returns the limits of a size: limits, with what the size sets
// instead. An unknown or empty name returns limits as they are.
func (l Limits) Of(size string) Limits {
	z, ok := l.Sizes[size]
	if !ok {
		return l
	}
	out := l
	if z.Memory != 0 {
		out.Memory = z.Memory
	}
	if z.CPUs != 0 {
		out.CPUs = z.CPUs
	}
	if z.PIDs != 0 {
		out.PIDs = z.PIDs
	}
	if z.TmpSize != 0 {
		out.TmpSize = z.TmpSize
	}
	if z.ShmSize != 0 {
		out.ShmSize = z.ShmSize
	}
	if z.Timeout != 0 {
		out.Timeout = z.Timeout
	}
	return out
}
