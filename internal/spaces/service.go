// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package spaces

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/blob"
	"github.com/azbyluthfan/nbsandbox/internal/store"
)

// Domain errors. The API maps them to status codes; nothing here knows HTTP.
var (
	// ErrNotFound: missing, or owned by someone else.
	ErrNotFound = errors.New("not found")
	// ErrActiveRun: the space has a queued or running run.
	ErrActiveRun = errors.New("the space has an active run")
)

// InvalidError is a request the caller must fix (400).
type InvalidError struct{ Msg string }

func (e *InvalidError) Error() string { return e.Msg }

// LimitError is a size or count limit being exceeded (413).
type LimitError struct{ Msg string }

func (e *LimitError) Error() string { return e.Msg }

func invalid(format string, args ...any) error {
	return &InvalidError{Msg: fmt.Sprintf(format, args...)}
}

// MaxNameBytes limits a space's display name.
const MaxNameBytes = 100

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether id is a canonical lowercase UUID.
func ValidID(id string) bool { return uuidRE.MatchString(id) }

// NewID returns a random (version 4) UUID.
func NewID() string {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	h := hex.EncodeToString(b)
	return h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

// Config configures the service.
type Config struct {
	DataDir           string
	MaxFile           int64 // per uploaded file
	MaxSpace          int64 // per space, including run outputs
	MaxFilesPerUpload int   // parts in one upload request (default 100)
	// MaxSpaces bounds how many spaces one owner may have (0: no limit).
	MaxSpaces int
	// Owners overrides MaxSpaces and MaxSpace for particular owner IDs.
	Owners map[string]OwnerLimits
	// IdempotencyWindow is how long an Idempotency-Key on a space's creation
	// returns that space (runs.idempotency_window; default 24h).
	IdempotencyWindow time.Duration
	// Expiry: what a space created without expires_after gets
	// (spaces.default_expiry; 0: no expiry), the longest allowed
	// (spaces.max_expiry; default 8760h) and the shortest (default 1h; less
	// only in tests).
	DefaultExpiry, MaxExpiry, MinExpiry time.Duration
	// Groups finds a caller's groups for their role in a space (nil: only
	// a request's own groups count).
	Groups *auth.Groups
	// GroupProviders are the providers a group principal may name:
	// "basic" with users.yaml, and the identity provider's id_prefix with
	// its groups_claim. Empty: any well-formed group is accepted.
	GroupProviders []string
	// CheckImage checks a space's new image (a catalog name, "" default)
	// for the caller in ctx and returns the name to store ("" default);
	// nil: only "" and "default" are allowed.
	CheckImage func(ctx context.Context, name string) (string, error)
}

// OwnerLimits are one owner's limits; zero fields keep the defaults.
type OwnerLimits struct {
	MaxSpaces     int
	MaxSpaceBytes int64
}

// limitsFor is owner's space count limit and per-space quota.
func (s *Service) limitsFor(owner string) (maxSpaces int, maxSpaceBytes int64) {
	maxSpaces, maxSpaceBytes = s.cfg.MaxSpaces, s.cfg.MaxSpace
	if o, ok := s.cfg.Owners[owner]; ok {
		if o.MaxSpaces != 0 {
			maxSpaces = o.MaxSpaces
		}
		if o.MaxSpaceBytes != 0 {
			maxSpaceBytes = o.MaxSpaceBytes
		}
	}
	return maxSpaces, maxSpaceBytes
}

// quota is a space's quota: its owner's.
func (s *Service) quota(ctx context.Context, id string) int64 {
	if len(s.cfg.Owners) == 0 {
		return s.cfg.MaxSpace
	}
	owner, err := s.db.SpaceOwner(ctx, id)
	if err != nil {
		return s.cfg.MaxSpace
	}
	_, q := s.limitsFor(owner)
	return q
}

// Service owns spaces and their files. A space's files are entries in the
// file index (database) whose contents are in object storage; on this host
// it keeps only run outputs, published bundles, the working copies of
// active runs and temporary files.
type Service struct {
	cfg    Config
	db     *store.DB
	blobs  blob.Store
	log    *slog.Logger
	now    func() time.Time
	locks  sync.Map // space id -> *sync.Mutex: serialises writes within a space
	usageM sync.Mutex
	usage  map[string]usageEntry // cached usage per space
}

type usageEntry struct {
	bytes int64 // on this host: run outputs, bundles, what working copies add
}

// New creates the service and its directories.
func New(cfg Config, db *store.DB, blobs blob.Store, log *slog.Logger) (*Service, error) {
	if cfg.MaxFilesPerUpload == 0 {
		cfg.MaxFilesPerUpload = 100
	}
	if cfg.MaxExpiry == 0 {
		cfg.MaxExpiry = DefaultMaxExpiry
	}
	if cfg.MinExpiry == 0 {
		cfg.MinExpiry = MinExpiry
	}
	s := &Service{cfg: cfg, db: db, blobs: blobs, log: log, now: time.Now, usage: map[string]usageEntry{}}
	for _, d := range []string{s.spacesDir(), s.tmpDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return nil, fmt.Errorf("data dir: %w", err)
		}
	}
	return s, nil
}

// tmpDir holds files being uploaded or downloaded (never mounted into runs).
func (s *Service) tmpDir() string { return filepath.Join(s.cfg.DataDir, "tmp") }

func (s *Service) spacesDir() string { return filepath.Join(s.cfg.DataDir, "spaces") }

// Dir returns a space's directory on the host.
func (s *Service) Dir(id string) string { return filepath.Join(s.spacesDir(), id) }

// WorkPath is the working copy of the space for one run (mounted at /space
// for that run): written before it starts, read back after it ends.
func (s *Service) WorkPath(spaceID, runID string) string {
	return filepath.Join(s.Dir(spaceID), WorkDir, runID)
}

// RunPath returns the host folder holding one run's outputs (mounted at /run
// for that run only).
func (s *Service) RunPath(spaceID, runID string) string {
	return filepath.Join(s.Dir(spaceID), RunsDir, runID)
}

func (s *Service) lock(id string) func() {
	m, _ := s.locks.LoadOrStore(id, &sync.Mutex{})
	mu, _ := m.(*sync.Mutex) // only *sync.Mutex values are stored
	mu.Lock()
	return mu.Unlock
}

// Space is a space with its usage.
type Space struct {
	ID        string
	Name      string
	Owner     string // its creator and account: whose quotas its files count toward
	Role      Role   // the caller's role in it ("" in administrators' views)
	CreatedAt time.Time
	UpdatedAt time.Time
	Usage     Usage
	// ExpiresAfter is how long the space may go unused before it is
	// deleted (0: never); ExpiresAt when that is now (zero: never).
	ExpiresAfter time.Duration
	ExpiresAt    time.Time
	// Image is the runner image its runs and sessions use: a catalog name
	// ("" the runner image, default).
	Image string
}

// Role is what a caller may do in a space (docs/project/plan-shared-spaces.md).
type Role string

// Roles, lowest first.
const (
	RoleRead  Role = store.RoleRead
	RoleWrite Role = store.RoleWrite
	RoleOwner Role = store.RoleOwner
)

func (r Role) rank() int {
	switch r {
	case RoleRead:
		return 1
	case RoleWrite:
		return 2
	case RoleOwner:
		return 3
	}
	return 0
}

// Allows reports whether r is need or above.
func (r Role) Allows(need Role) bool { return r.rank() >= need.rank() && need.rank() > 0 }

// ValidRole reports whether r is a role.
func ValidRole(r Role) bool { return r.rank() > 0 }

// ForbiddenError is a request the caller's role in the space doesn't allow
// (they can see the space: one they can't see is ErrNotFound).
type ForbiddenError struct {
	Need Role
	Msg  string // instead of the default message
}

func (e *ForbiddenError) Error() string {
	if e.Msg != "" {
		return e.Msg
	}
	return fmt.Sprintf("this needs the %s role in the space", e.Need)
}

// Usage is what a space holds.
type Usage struct {
	BytesUsed  int64 // user files, run outputs, published versions, and what active runs have added
	QuotaBytes int64
	FileCount  int64 // user files only
	RunCount   int
}

func validName(name string) error {
	switch {
	case len(name) > MaxNameBytes:
		return invalid("name is longer than %d bytes", MaxNameBytes)
	case !utf8.ValidString(name):
		return invalid("name is not valid UTF-8")
	case strings.IndexFunc(name, unicode.IsControl) >= 0:
		return invalid("name contains a control character")
	}
	return nil
}

// Create makes a new, empty space owned by owner.
func (s *Service) Create(ctx context.Context, owner, name string) (Space, error) {
	sp, _, err := s.CreateWith(ctx, owner, CreateRequest{Name: name})
	return sp, err
}

// MaxCreateMembers is the most roles a space's creation may grant.
const MaxCreateMembers = 100

// Grant is a role granted when a space is created.
type Grant struct {
	Principal string `json:"principal"`
	Role      Role   `json:"role"`
}

// CreateRequest is a space to create (docs/project/plan-v0.6.md, V2): its name, the
// roles it grants in the same transaction, and an optional idempotency key.
type CreateRequest struct {
	Name           string
	Members        []Grant
	IdempotencyKey string
	// ExpiresAfter: nil, the default (spaces.default_expiry); 0, no expiry
	// (only while there is no default).
	ExpiresAfter *time.Duration
	// Image is a catalog name ("" or "default": the runner image).
	Image string
}

// ErrIdempotencyMismatch: the Idempotency-Key was used with another request.
var ErrIdempotencyMismatch = errors.New("Idempotency-Key was already used with another request")

// CreateWith makes a new, empty space owned by owner, granting req.Members
// their roles in the same transaction: the space never exists without them.
// The creator is an owner whatever the list says (an entry for them is
// ignored). With an IdempotencyKey seen within the window it returns the
// space that key created (replay true).
func (s *Service) CreateWith(ctx context.Context, owner string, req CreateRequest) (Space, bool, error) {
	name := strings.TrimSpace(req.Name)
	if err := validName(name); err != nil {
		return Space{}, false, err
	}
	if len(req.Members) > MaxCreateMembers {
		return Space{}, false, invalid("a space's creation grants at most %d roles", MaxCreateMembers)
	}
	expiry := s.cfg.DefaultExpiry
	if req.ExpiresAfter != nil {
		expiry = *req.ExpiresAfter
	}
	if err := s.validExpiry(expiry); err != nil {
		return Space{}, false, err
	}
	image, err := s.checkImage(ctx, req.Image)
	if err != nil {
		return Space{}, false, err
	}
	now := s.now()
	var members []store.Member
	seen := map[string]bool{}
	for _, g := range req.Members {
		if err := s.validPrincipal(g.Principal); err != nil {
			return Space{}, false, err
		}
		if !ValidRole(g.Role) {
			return Space{}, false, invalid("%s: role must be read, write or owner", g.Principal)
		}
		if seen[g.Principal] {
			return Space{}, false, invalid("%s is listed twice", g.Principal)
		}
		seen[g.Principal] = true
		if g.Principal == owner {
			continue
		}
		members = append(members, store.Member{Principal: g.Principal, Role: string(g.Role), GrantedBy: owner, GrantedAt: now})
	}
	var idem *store.Idempotency
	if req.IdempotencyKey != "" {
		if len(req.IdempotencyKey) > 255 {
			return Space{}, false, invalid("Idempotency-Key is at most 255 characters")
		}
		window := s.cfg.IdempotencyWindow
		if window <= 0 {
			window = 24 * time.Hour
		}
		idem = &store.Idempotency{Owner: owner, Key: req.IdempotencyKey, BodyHash: createHash(name, members, req.ExpiresAfter, image), Since: now.Add(-window)}
	}
	id := NewID()
	dir := s.Dir(id)
	if err := os.Mkdir(dir, 0o700); err != nil {
		return Space{}, false, fmt.Errorf("create space dir: %w", err)
	}
	for _, sub := range []string{RunsDir, WorkDir} {
		if err := os.Mkdir(filepath.Join(dir, sub), 0o700); err != nil {
			_ = os.RemoveAll(dir)
			return Space{}, false, fmt.Errorf("create %s dir: %w", sub, err)
		}
	}
	maxSpaces, quota := s.limitsFor(owner)
	got, replay, err := s.db.CreateSpaceWith(ctx, store.Space{ID: id, Owner: owner, Name: name, CreatedAt: now, UpdatedAt: now,
		ExpiresAfter: expiry, Image: image}, maxSpaces, members, idem)
	if err != nil || replay {
		_ = os.RemoveAll(dir)
	}
	switch {
	case errors.Is(err, store.ErrSpaceLimit):
		return Space{}, false, &LimitError{Msg: fmt.Sprintf("you already have %d spaces, the most allowed; delete one first", maxSpaces)}
	case errors.Is(err, store.ErrIdempotencyMismatch):
		return Space{}, false, ErrIdempotencyMismatch
	case err != nil:
		return Space{}, false, err
	case replay:
		sp, err := s.Get(ctx, owner, got)
		return sp, true, err
	}
	out := Space{ID: id, Name: name, Owner: owner, Role: RoleOwner, CreatedAt: now, UpdatedAt: now, Usage: Usage{QuotaBytes: quota},
		ExpiresAfter: expiry, Image: image}
	if expiry > 0 {
		out.ExpiresAt = now.Add(expiry)
	}
	return out, false, nil
}

// createHash identifies a creation's body for its idempotency key: the name
// and the roles, in a fixed order, the expiry if one was asked for, and the
// image unless default.
func createHash(name string, members []store.Member, expiry *time.Duration, image string) string {
	ms := make([]string, 0, len(members))
	for _, m := range members {
		ms = append(ms, m.Principal+"\x00"+m.Role)
	}
	sort.Strings(ms)
	body := name + "\x01" + strings.Join(ms, "\x01")
	if expiry != nil {
		body += "\x02" + expiry.String()
	}
	if image != "" {
		body += "\x03" + image
	}
	h := sha256.Sum256([]byte(body))
	return hex.EncodeToString(h[:])
}

// Get returns a space caller has any role in, with its usage.
func (s *Service) Get(ctx context.Context, owner, id string) (Space, error) {
	sp, err := s.access(ctx, owner, id, RoleRead)
	if err != nil {
		return Space{}, err
	}
	u, err := s.Usage(ctx, id)
	if err != nil {
		return Space{}, err
	}
	out := fromStore(sp)
	out.Usage = u
	return out, nil
}

// access returns the space if caller's role in it is need or above:
// ErrNotFound if they have none (as for a missing space), a ForbiddenError
// if it is lower.
func (s *Service) access(ctx context.Context, caller, id string, need Role) (store.Space, error) {
	if !ValidID(id) {
		return store.Space{}, ErrNotFound // the API rejects malformed IDs with 400 before this
	}
	groups, err := s.cfg.Groups.Of(ctx, caller)
	if err != nil {
		return store.Space{}, err
	}
	sp, err := s.db.SpaceAccess(ctx, caller, groups, id)
	if errors.Is(err, store.ErrNotFound) {
		return store.Space{}, ErrNotFound
	}
	if err != nil {
		return store.Space{}, err
	}
	if !Role(sp.Role).Allows(need) {
		return store.Space{}, &ForbiddenError{Need: need}
	}
	return sp, nil
}

// Allowed returns nil if caller's role in the space is need or above;
// ErrNotFound if they have none, a ForbiddenError if it is lower.
func (s *Service) Allowed(ctx context.Context, caller, id string, need Role) error {
	_, err := s.access(ctx, caller, id, need)
	return err
}

// Groups is the service's finder of callers' groups (nil: only a
// request's own count).
func (s *Service) Groups() *auth.Groups {
	if s == nil {
		return nil
	}
	return s.cfg.Groups
}

// GroupsLapsed reports whether caller's role in a space may have lapsed
// because their groups were last seen longer ago than auth.groups_max_age
// (a check without a request), and when they were seen.
func (s *Service) GroupsLapsed(ctx context.Context, caller string) (time.Time, bool) {
	return s.cfg.Groups.Lapsed(ctx, caller)
}

// RoleIn returns caller's role in the space; ErrNotFound if none.
func (s *Service) RoleIn(ctx context.Context, caller, id string) (Role, error) {
	sp, err := s.access(ctx, caller, id, RoleRead)
	return Role(sp.Role), err
}

func fromStore(sp store.Space) Space {
	return Space{ID: sp.ID, Name: sp.Name, Owner: sp.Owner, Role: Role(sp.Role), CreatedAt: sp.CreatedAt, UpdatedAt: sp.UpdatedAt,
		ExpiresAfter: sp.ExpiresAfter, ExpiresAt: sp.ExpiresAt, Image: sp.Image}
}

// checkImage checks a space's new image and returns the name to store.
func (s *Service) checkImage(ctx context.Context, name string) (string, error) {
	if s.cfg.CheckImage != nil {
		return s.cfg.CheckImage(ctx, name)
	}
	if name != "" && name != "default" {
		return "", invalid("image %q is not in this nbsandbox's catalog (only default)", name)
	}
	return "", nil
}

// List returns one page of the spaces caller has a role in (only role, if
// not ""), without usage.
func (s *Service) List(ctx context.Context, owner string, role Role, cursor string, limit int) ([]Space, string, error) {
	if role != "" && !ValidRole(role) {
		return nil, "", invalid("role must be read, write or owner")
	}
	groups, err := s.cfg.Groups.Of(ctx, owner)
	if err != nil {
		return nil, "", err
	}
	page, err := s.db.ListSpaces(ctx, owner, groups, string(role), cursor, limit)
	if errors.Is(err, store.ErrBadCursor) {
		return nil, "", invalid("invalid cursor")
	}
	if err != nil {
		return nil, "", err
	}
	out := make([]Space, 0, len(page.Items))
	for _, sp := range page.Items {
		out = append(out, fromStore(sp))
	}
	return out, page.NextCursor, nil
}

// Rename changes the display name.
func (s *Service) Rename(ctx context.Context, owner, id, name string) (Space, error) {
	return s.Update(ctx, owner, id, UpdateRequest{Name: &name})
}

// UpdateRequest is a change to a space (owners): nil fields stay as they
// are.
type UpdateRequest struct {
	Name *string
	// ExpiresAfter: the new expiry, counted from now; 0 removes it (only
	// while spaces.default_expiry is off).
	ExpiresAfter *time.Duration
	// Image: the new image, a catalog name ("" or "default": the runner
	// image). Runs and sessions that start afterwards use it.
	Image *string
}

// Update changes a space's name, its expiry, its image (owners).
func (s *Service) Update(ctx context.Context, caller, id string, req UpdateRequest) (Space, error) {
	if req.Name == nil && req.ExpiresAfter == nil && req.Image == nil {
		return Space{}, invalid("nothing to change: give name, expires_after or image")
	}
	var name string
	if req.Name != nil {
		name = strings.TrimSpace(*req.Name)
		if err := validName(name); err != nil {
			return Space{}, err
		}
	}
	if req.ExpiresAfter != nil {
		if err := s.validExpiry(*req.ExpiresAfter); err != nil {
			return Space{}, err
		}
	}
	sp, err := s.access(ctx, caller, id, RoleOwner)
	if err != nil {
		return Space{}, err
	}
	var image string
	if req.Image != nil {
		if image, err = s.checkImage(ctx, *req.Image); err != nil {
			return Space{}, err
		}
	}
	now := s.now()
	if req.Name != nil {
		err = s.db.RenameSpace(ctx, sp.Owner, id, name, now)
	}
	if err == nil && req.ExpiresAfter != nil {
		err = s.db.SetSpaceExpiry(ctx, id, *req.ExpiresAfter, now)
	}
	if err == nil && req.Image != nil {
		err = s.db.SetSpaceImage(ctx, id, image, now)
	}
	if errors.Is(err, store.ErrNotFound) {
		return Space{}, ErrNotFound
	}
	if err != nil {
		return Space{}, err
	}
	return s.Get(ctx, caller, id)
}

// Delete removes the space with all files and runs. It
// refuses while a run is active. The database row goes first, in one
// statement with the active-run check; the directory is then moved aside
// and removed. A crash in between leaves only a directory without a row,
// which the startup consistency check removes.
func (s *Service) Delete(ctx context.Context, owner, id string) error {
	sp, err := s.access(ctx, owner, id, RoleOwner)
	if err != nil {
		return err
	}
	unlock := s.lock(id)
	defer unlock()
	switch err := s.db.DeleteSpace(ctx, sp.Owner, id); {
	case errors.Is(err, store.ErrNotFound):
		return ErrNotFound
	case errors.Is(err, store.ErrActiveRun):
		return ErrActiveRun
	case err != nil:
		return err
	}
	s.removeDeleted(id)
	return nil
}

// removeDeleted removes what is left on this host of a space whose row is
// gone: its folder is moved aside, then removed. Its files' contents in
// object storage go with the cleanup (CollectGarbage) once nothing refers
// to them.
func (s *Service) removeDeleted(id string) {
	trash := filepath.Join(s.spacesDir(), ".trash-"+id)
	if err := os.Rename(s.Dir(id), trash); err != nil && !errors.Is(err, fs.ErrNotExist) {
		s.log.Error("move deleted space to trash", "space_id", id, "error", err)
		return // the row is gone; the consistency check finishes the job
	}
	if err := os.RemoveAll(trash); err != nil {
		s.log.Error("remove deleted space", "space_id", id, "error", err)
	}
	s.forgetUsage(id)
}

// Usage returns a space's usage: the file index's bytes, plus what is on
// this host (run outputs, published bundles, and what active runs have added
// to their working copies). The host part is cached until the next write.
func (s *Service) Usage(ctx context.Context, id string) (Usage, error) {
	u := Usage{QuotaBytes: s.quota(ctx, id)}
	runs, err := s.db.CountRuns(ctx, id)
	if err != nil {
		return u, err
	}
	u.RunCount = runs
	fb, fc, err := s.db.SpaceFileStats(ctx, id)
	if err != nil {
		return u, err
	}
	rb, err := s.db.SpaceRunBytes(ctx, id)
	if err != nil {
		return u, err
	}
	fb += rb + s.publishedBytes(ctx, id)
	e, err := s.usageOf(id)
	if err != nil {
		return u, err
	}
	u.BytesUsed, u.FileCount = fb+e.bytes, fc
	return u, nil
}

// fileQuota is how many bytes the space's indexed files may take: the quota
// less what is on this host.
func (s *Service) fileQuota(ctx context.Context, id string) int64 {
	q := s.quota(ctx, id)
	e, err := s.usageOf(id)
	if err != nil {
		return q
	}
	return max(q-e.bytes, 1)
}

// usageOf walks the space's folder on this host without following links. A
// run's working copy counts only what it adds to the copy it started with.
func (s *Service) usageOf(id string) (usageEntry, error) {
	s.usageM.Lock()
	e, ok := s.usage[id]
	s.usageM.Unlock()
	if ok {
		return e, nil
	}
	root, err := os.OpenRoot(s.Dir(id))
	if errors.Is(err, fs.ErrNotExist) {
		return usageEntry{}, nil
	}
	if err != nil {
		return usageEntry{}, err
	}
	defer func() { _ = root.Close() }()
	err = fs.WalkDir(root.FS(), ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil // a file removed mid-walk is not an error
		}
		if !d.Type().IsRegular() {
			return nil
		}
		if path.Dir(p) == WorkDir && strings.HasSuffix(p, ".json") {
			return nil // a working copy's record, not the space's data
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		e.bytes += info.Size()
		return nil
	})
	if err != nil {
		return usageEntry{}, err
	}
	e.bytes -= s.checkedOutBytes(id)
	s.usageM.Lock()
	s.usage[id] = e
	s.usageM.Unlock()
	return e, nil
}

// ForgetUsage drops the cached usage (call after a run writes outputs).
func (s *Service) forgetUsage(id string) {
	s.usageM.Lock()
	delete(s.usage, id)
	s.usageM.Unlock()
}

// InvalidateUsage is called by other packages (runs) after writing to a space.
func (s *Service) InvalidateUsage(id string) { s.forgetUsage(id) }

// publishedBytes is the size of the space's published function versions.
func (s *Service) publishedBytes(ctx context.Context, id string) int64 {
	n, err := s.db.SpacePublishedBytes(ctx, id)
	if err != nil {
		s.log.Warn("usage: published versions", "space_id", id, "error", err)
	}
	return n
}
