// Copyright 2026 The nbsandbox Authors
// SPDX-License-Identifier: Apache-2.0

package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"mime"
	"mime/multipart"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/azbyluthfan/nbsandbox/internal/audit"
	"github.com/azbyluthfan/nbsandbox/internal/auth"
	"github.com/azbyluthfan/nbsandbox/internal/images"
	"github.com/azbyluthfan/nbsandbox/internal/obs"
	"github.com/azbyluthfan/nbsandbox/internal/spaces"
)

// Paging limits for list endpoints.
const (
	DefaultPageSize = 50
	MaxPageSize     = 200
)

type spaceJSON struct {
	ID        string     `json:"id"`
	Name      string     `json:"name"`
	Owner     string     `json:"owner,omitempty"` // its creator and account
	Role      string     `json:"role,omitempty"`  // the caller's role in it
	CreatedAt time.Time  `json:"created_at"`
	UpdatedAt time.Time  `json:"updated_at"`
	Usage     *usageJSON `json:"usage,omitempty"`
	// ExpiresAfter is how long the space may go unused before it is
	// deleted, ExpiresAt when that is now: both null when it never expires.
	ExpiresAfter *string    `json:"expires_after"`
	ExpiresAt    *time.Time `json:"expires_at"`
	// Image is the runner image its runs and sessions use: a name from the
	// GET /v1/images ("default": the runner image).
	Image string `json:"image"`
}

type usageJSON struct {
	BytesUsed  int64 `json:"bytes_used"`
	QuotaBytes int64 `json:"quota_bytes"`
	FileCount  int64 `json:"file_count"`
	RunCount   int   `json:"run_count"`
}

func toSpaceJSON(sp spaces.Space, withUsage bool) spaceJSON {
	out := spaceJSON{ID: sp.ID, Name: sp.Name, Owner: sp.Owner, Role: string(sp.Role), CreatedAt: sp.CreatedAt.UTC(), UpdatedAt: sp.UpdatedAt.UTC(),
		Image: images.Name(sp.Image)}
	if sp.ExpiresAfter > 0 {
		after, at := spaces.FormatExpiry(sp.ExpiresAfter), sp.ExpiresAt.UTC()
		out.ExpiresAfter, out.ExpiresAt = &after, &at
	}
	if withUsage {
		out.Usage = &usageJSON{BytesUsed: sp.Usage.BytesUsed, QuotaBytes: sp.Usage.QuotaBytes,
			FileCount: sp.Usage.FileCount, RunCount: sp.Usage.RunCount}
	}
	return out
}

func user(r *http.Request) string {
	u, _ := auth.User(r.Context())
	return u
}

// writeDomainError maps service errors to HTTP. Unknown errors are logged
// and become a 500 without details.
func writeDomainError(w http.ResponseWriter, r *http.Request, err error) {
	var (
		pe  *spaces.PathError
		fe  *spaces.ForbiddenError
		ie  *spaces.InvalidError
		le  *spaces.LimitError
		ve  *spaces.VersionError
		mbe *http.MaxBytesError
		iu  *images.UnknownError
		ir  *images.RetiredError
		is  *images.ScopeError
		irq *images.RequirementsError
		ia  *images.UnavailableError
	)
	switch {
	case errors.As(err, &ia):
		w.Header().Set("Retry-After", strconv.Itoa(images.RetryAfter))
		WriteError(w, http.StatusServiceUnavailable, CodeImageUnavailable, err.Error())
	case errors.As(err, &is):
		w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+is.Scope+`"`)
		WriteError(w, http.StatusForbidden, CodeForbidden, err.Error())
	case errors.As(err, &ir):
		WriteError(w, http.StatusConflict, CodeConflict, err.Error())
	case errors.As(err, &iu), errors.As(err, &irq):
		WriteError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
	case errors.Is(err, spaces.ErrNotFound):
		WriteError(w, http.StatusNotFound, CodeNotFound, "not found")
	case errors.As(err, &fe):
		WriteError(w, http.StatusForbidden, CodeForbidden, fe.Error())
	case errors.Is(err, spaces.ErrActiveRun), errors.Is(err, spaces.ErrExists), errors.Is(err, spaces.ErrNotEmpty):
		WriteError(w, http.StatusConflict, CodeConflict, err.Error())
	case errors.Is(err, spaces.ErrIdempotencyMismatch):
		WriteError(w, http.StatusUnprocessableEntity, CodeUnprocessable, err.Error())
	case errors.As(err, &ve):
		status, code := http.StatusPreconditionFailed, CodeVersionMismatch
		if ve.Required {
			status, code = http.StatusPreconditionRequired, CodeVersionRequired
		}
		if ve.Current != "" {
			w.Header().Set("ETag", etag(ve.Current))
		}
		WriteJSON(w, status, map[string]any{
			"error":           ErrorDetail{Code: code, Message: ve.Error()},
			"current_version": ve.Current,
		})
	case errors.As(err, &pe), errors.As(err, &ie):
		WriteError(w, http.StatusBadRequest, CodeBadRequest, err.Error())
	case errors.As(err, &le):
		WriteError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge, err.Error())
	case errors.As(err, &mbe):
		WriteError(w, http.StatusRequestEntityTooLarge, CodePayloadTooLarge,
			fmt.Sprintf("request body larger than %d bytes", mbe.Limit))
	default:
		obs.Logger(r.Context()).Error("request failed", "error", err)
		WriteError(w, http.StatusInternalServerError, CodeInternal, "internal error")
	}
}

// decodeJSON reads a small JSON body strictly (unknown fields are errors).
// An empty body decodes to the zero value when allowEmpty is set.
func decodeJSON(r *http.Request, v any, allowEmpty bool) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		if errors.Is(err, io.EOF) && allowEmpty {
			return nil
		}
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return err
		}
		return &spaces.InvalidError{Msg: "invalid JSON body: " + err.Error()}
	}
	if dec.More() {
		return &spaces.InvalidError{Msg: "invalid JSON body: trailing data"}
	}
	return nil
}

func (a *API) createSpace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         string          `json:"name"`
		Members      []spaces.Grant  `json:"members"`
		ExpiresAfter json.RawMessage `json:"expires_after"`
		Image        string          `json:"image"`
	}
	if err := decodeJSON(r, &body, true); err != nil {
		writeDomainError(w, r, err)
		return
	}
	expiry, err := ExpiryParam(body.ExpiresAfter, false)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	sp, replay, err := a.d.Spaces.CreateWith(r.Context(), user(r), spaces.CreateRequest{
		Name: body.Name, Members: body.Members, IdempotencyKey: r.Header.Get("Idempotency-Key"), ExpiresAfter: expiry,
		Image: body.Image})
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	audit.SetSpace(r.Context(), sp.ID)
	audit.SetDetail(r.Context(), CreateDetail(sp, body.Members, replay))
	w.Header().Set("Location", "/v1/spaces/"+sp.ID)
	code := http.StatusCreated
	if replay {
		code = http.StatusOK // the same Idempotency-Key and body: the space it created
	}
	WriteJSON(w, code, toSpaceJSON(sp, true))
}

// CreateDetail is a space creation's audit detail: its name, the roles it
// granted, so each grant is in the audit log, and its expiry.
func CreateDetail(sp spaces.Space, members []spaces.Grant, replay bool) string {
	d := "name " + sp.Name
	if sp.ExpiresAfter > 0 {
		d += "; expires after " + spaces.FormatExpiry(sp.ExpiresAfter) + " unused"
	}
	if sp.Image != "" {
		d += "; image " + sp.Image
	}
	if len(members) > 0 {
		gs := make([]string, 0, len(members))
		for _, m := range members {
			gs = append(gs, m.Principal+" "+string(m.Role))
		}
		d += "; granted " + strings.Join(gs, ", ")
	}
	if replay {
		d += "; replayed (Idempotency-Key)"
	}
	return d
}

func pageParams(r *http.Request) (string, int, error) {
	limit := DefaultPageSize
	if v := r.URL.Query().Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 1 || n > MaxPageSize {
			return "", 0, &spaces.InvalidError{Msg: fmt.Sprintf("limit must be between 1 and %d", MaxPageSize)}
		}
		limit = n
	}
	return r.URL.Query().Get("cursor"), limit, nil
}

func (a *API) listSpaces(w http.ResponseWriter, r *http.Request) {
	cursor, limit, err := pageParams(r)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	list, next, err := a.d.Spaces.List(r.Context(), user(r), spaces.Role(r.URL.Query().Get("role")), cursor, limit)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	items := make([]spaceJSON, 0, len(list))
	for _, sp := range list {
		items = append(items, toSpaceJSON(sp, false))
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": items, "next_cursor": next})
}

func (a *API) getSpace(w http.ResponseWriter, r *http.Request) {
	sp, err := a.d.Spaces.Get(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, toSpaceJSON(sp, true))
}

func (a *API) patchSpace(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name         *string         `json:"name"`
		ExpiresAfter json.RawMessage `json:"expires_after"`
		Image        *string         `json:"image"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		writeDomainError(w, r, err)
		return
	}
	expiry, err := ExpiryParam(body.ExpiresAfter, true)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	if body.Name == nil && expiry == nil && body.Image == nil {
		writeDomainError(w, r, &spaces.InvalidError{Msg: "give name, expires_after, image or several"})
		return
	}
	sp, err := a.d.Spaces.Update(r.Context(), user(r), r.PathValue("id"), spaces.UpdateRequest{Name: body.Name, ExpiresAfter: expiry,
		Image: body.Image})
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	audit.SetDetail(r.Context(), UpdateDetail(body.Name, expiry, body.Image))
	WriteJSON(w, http.StatusOK, toSpaceJSON(sp, true))
}

// ExpiryParam reads expires_after from a JSON body: a duration ("72h",
// "90m"), a number of seconds, or "0" or 0 for none. Absent, it is nil;
// null is nil too when creating (the default applies), and none when
// changing a space (removeOnNull).
func ExpiryParam(raw json.RawMessage, removeOnNull bool) (*time.Duration, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var none time.Duration
	if string(raw) == "null" {
		if removeOnNull {
			return &none, nil
		}
		return nil, nil
	}
	var str string
	if err := json.Unmarshal(raw, &str); err == nil {
		d, err := spaces.ParseExpiry(str)
		return &d, err
	}
	var secs int64
	if err := json.Unmarshal(raw, &secs); err != nil || secs < 0 || secs > int64(math.MaxInt64/time.Second) {
		return nil, &spaces.InvalidError{Msg: "expires_after must be a duration such as \"72h\" or \"90m\", a number of seconds, or 0 or null for none"}
	}
	d := time.Duration(secs) * time.Second
	return &d, nil
}

// UpdateDetail is a space change's audit detail: its new name, its new
// expiry, its new image.
func UpdateDetail(name *string, expiry *time.Duration, image *string) string {
	var ds []string
	if name != nil {
		ds = append(ds, "name "+*name)
	}
	switch {
	case expiry == nil:
	case *expiry == 0:
		ds = append(ds, "expiry removed")
	default:
		ds = append(ds, "expires after "+spaces.FormatExpiry(*expiry)+" unused")
	}
	if image != nil {
		ds = append(ds, "image "+images.Name(*image))
	}
	return strings.Join(ds, "; ")
}

func (a *API) deleteSpace(w http.ResponseWriter, r *http.Request) {
	if err := a.endSpaceSessions(r, user(r)); err != nil {
		writeDomainError(w, r, err)
		return
	}
	if err := a.d.Spaces.Delete(r.Context(), user(r), r.PathValue("id")); err != nil {
		writeDomainError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// uploadFiles stores one or more files sent as multipart/form-data, each in
// a part named "file". ?folder= puts them in a folder. The original filename is
// checked as sent: one with a folder or ".." in it is rejected (400), not
// silently shortened.
func (a *API) uploadFiles(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Has("dir") {
		// The old name: refuse it rather than upload to the top level.
		writeDomainError(w, r, &spaces.InvalidError{Msg: "the destination parameter is ?folder=, not ?dir="})
		return
	}
	mr, err := r.MultipartReader()
	if err != nil {
		writeDomainError(w, r, &spaces.InvalidError{Msg: "body must be multipart/form-data with parts named \"file\""})
		return
	}
	next := func() (*spaces.UploadPart, error) {
		part, err := mr.NextPart()
		if err != nil {
			if errors.Is(err, io.EOF) {
				return nil, io.EOF
			}
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				return nil, err
			}
			return nil, &spaces.InvalidError{Msg: "malformed multipart body: " + err.Error()}
		}
		name, ok := rawFileName(part)
		if part.FormName() != "file" || !ok {
			return nil, &spaces.InvalidError{Msg: fmt.Sprintf("unexpected part %q: send files as parts named \"file\" with a filename", part.FormName())}
		}
		return &spaces.UploadPart{Name: name, Body: part}, nil
	}
	files, err := a.d.Spaces.Upload(r.Context(), user(r), r.PathValue("id"), r.URL.Query().Get("folder"), next)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	names := make([]string, 0, len(files))
	for _, f := range files {
		names = append(names, f.Path)
	}
	audit.SetDetail(r.Context(), clip(strings.Join(names, ", ")))
	WriteJSON(w, http.StatusCreated, map[string]any{"files": files})
}

// rawFileName returns the filename exactly as the client sent it.
// multipart.Part.FileName strips folders, which would hide traversal
// attempts instead of rejecting them.
func rawFileName(p *multipart.Part) (string, bool) {
	_, params, err := mime.ParseMediaType(p.Header.Get("Content-Disposition"))
	if err != nil {
		return "", false
	}
	name, ok := params["filename"]
	// A name with / or \ is passed through so the service rejects it with a
	// clear message.
	return name, ok && name != ""
}

func (a *API) listFiles(w http.ResponseWriter, r *http.Request) {
	files, err := a.d.Spaces.ListFiles(r.Context(), user(r), r.PathValue("id"))
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	if files == nil {
		files = []spaces.File{}
	}
	WriteJSON(w, http.StatusOK, map[string]any{"items": files})
}

// getFile downloads a file. Content is the user's, so it is always sent as an
// attachment with sniffing disabled: a stored .html file must never run as a
// page on the API's origin.
func (a *API) getFile(w http.ResponseWriter, r *http.Request) {
	f, info, err := a.d.Spaces.OpenFile(r.Context(), user(r), r.PathValue("id"), r.PathValue("path"))
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
	name := path.Base(r.PathValue("path"))
	// The version the editor works on: send it back in If-Match to save.
	w.Header().Set("ETag", etag(info.Version))
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "private, no-cache")
	http.ServeContent(w, r, name, info.Modified, f)
}

// deleteFile deletes a file, or a folder: an empty one, or with
// ?recursive=true everything in it.
func (a *API) deleteFile(w http.ResponseWriter, r *http.Request) {
	recursive := false
	switch q := r.URL.Query().Get("recursive"); q {
	case "", "false":
	case "true":
		recursive = true
	default:
		writeDomainError(w, r, &spaces.InvalidError{Msg: "recursive must be true or false"})
		return
	}
	if err := a.d.Spaces.DeletePath(r.Context(), user(r), r.PathValue("id"), r.PathValue("path"), recursive); err != nil {
		writeDomainError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// etag quotes a file version for the ETag header; parseETag undoes it.
func etag(version string) string { return `"` + version + `"` }

func parseETag(h string) string {
	h = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(h), "W/"))
	return strings.Trim(h, `"`)
}

// putFile creates or replaces one file with the raw request body. Replacing
// needs If-Match with the version being replaced; If-None-Match: * creates
// only. 412 when the file changed meanwhile (the body says the current
// version), 428 when If-Match is missing for an existing file.
func (a *API) putFile(w http.ResponseWriter, r *http.Request) {
	req := spaces.WriteRequest{Path: r.PathValue("path"), Body: r.Body,
		IfMatch: parseETag(r.Header.Get("If-Match")), IfNoneMatch: strings.TrimSpace(r.Header.Get("If-None-Match")) == "*"}
	if req.IfMatch == "*" {
		writeDomainError(w, r, &spaces.InvalidError{Msg: "If-Match must name a version, not *"})
		return
	}
	existed := false
	if _, err := a.d.Spaces.Stat(r.Context(), user(r), r.PathValue("id"), req.Path); err == nil {
		existed = true
	}
	f, err := a.d.Spaces.WriteFile(r.Context(), user(r), r.PathValue("id"), req)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	w.Header().Set("ETag", etag(f.Version))
	code := http.StatusCreated
	if existed {
		code = http.StatusOK
	}
	WriteJSON(w, code, f)
}

// patchFile renames or moves a file or folder: {"path": "new/place"}.
// If-Match (optional) moves a file only if it is still that version.
func (a *API) patchFile(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		writeDomainError(w, r, err)
		return
	}
	if body.Path == "" {
		writeDomainError(w, r, &spaces.InvalidError{Msg: "path is required"})
		return
	}
	audit.SetDetail(r.Context(), "to "+body.Path)
	f, err := a.d.Spaces.Move(r.Context(), user(r), r.PathValue("id"), r.PathValue("path"), body.Path,
		parseETag(r.Header.Get("If-Match")))
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusOK, f)
}

// createFolder makes an empty folder: {"path": "data/2026"}.
func (a *API) createFolder(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Path string `json:"path"`
	}
	if err := decodeJSON(r, &body, false); err != nil {
		writeDomainError(w, r, err)
		return
	}
	f, err := a.d.Spaces.CreateFolder(r.Context(), user(r), r.PathValue("id"), body.Path)
	if err != nil {
		writeDomainError(w, r, err)
		return
	}
	WriteJSON(w, http.StatusCreated, f)
}

// endSpaceSessions ends a space's open sessions before it is deleted.
func (a *API) endSpaceSessions(r *http.Request, by string) error {
	if !a.d.Sessions.Enabled() {
		return nil
	}
	return a.d.Sessions.EndSpace(r.Context(), r.PathValue("id"), by)
}
