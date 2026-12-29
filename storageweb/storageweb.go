// Package storageweb is the web side of package storage: the JSON endpoints
// a browser (or, later, a mobile app) uses to upload a file, and the
// dropzone component that drives them.
//
// The endpoints only hand out instructions and signed links. The file's
// bytes go from the browser straight to the storage service.
package storageweb

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
)

// DefaultPath is where the upload endpoints are mounted unless Config says
// otherwise.
const DefaultPath = "/uploads"

// maxBody caps the JSON a request may send. The largest honest request is
// the one that starts an upload, with 4 KiB of the file in base64.
const maxBody = 64 << 10

// Router is the part of a router Mount needs. chi.Router and a small
// adapter around http.ServeMux satisfy it. Patterns use {id} for the
// upload's id, which both understand, and handlers read it with
// Request.PathValue.
type Router interface {
	Method(method, pattern string, h http.Handler)
}

// Config is what Mount needs from the site.
type Config struct {
	// Files runs the uploads. Required.
	Files *storage.Service
	// Limiter limits how many uploads an account may start. Nil turns the
	// limit off; use that only in tests.
	Limiter *ratelimit.Limiter
	// Log receives errors.
	Log *slog.Logger
	// Owner says which account a request acts for. The default is the
	// logged-in account from auth.CurrentUser, which needs auth's LoadUser
	// middleware before these routes.
	Owner func(r *http.Request) (owner int64, ok bool)
	// Path is where the endpoints are mounted. Default DefaultPath.
	Path string
	// BeginsPerHour is how many uploads one account may start in an hour.
	// Default 60.
	BeginsPerHour int
	// CompletesPerHour is how many times one account may ask for an upload
	// to be checked in an hour. Each ask makes the server question the
	// storage service, which R2 bills for. Default 600: an upload needs one,
	// and a few more when parts went missing.
	CompletesPerHour int
	// NoDisk leaves out the disk driver's stand-in routes. Set it on a
	// second mount of the endpoints (for an API beside the HTML site): the
	// stand-in is served once, by the first mount.
	NoDisk bool
}

type handler struct {
	Config
}

// Mount adds the upload endpoints to r:
//
//	POST   {Path}                 start (or resume) an upload
//	POST   {Path}/{id}/parts      get signed links for parts
//	POST   {Path}/{id}/complete   ask for the file to be checked
//	GET    {Path}/{id}            ask how far it has got
//	DELETE {Path}/{id}            cancel an unfinished upload
//
// Every endpoint needs an account and answers JSON. The site's web.CSRF
// must cover them, as it covers every route. When the storage driver is the
// disk driver, its stand-in for the storage service is mounted too, at
// storage.DiskPath.
func Mount(r Router, c Config) {
	if c.Path == "" {
		c.Path = DefaultPath
	}
	if c.BeginsPerHour <= 0 {
		c.BeginsPerHour = 60
	}
	if c.CompletesPerHour <= 0 {
		c.CompletesPerHour = 600
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Owner == nil {
		c.Owner = func(r *http.Request) (int64, bool) {
			if u := auth.CurrentUser(r.Context()); u != nil {
				return u.ID, true
			}
			return 0, false
		}
	}
	h := &handler{Config: c}
	r.Method(http.MethodPost, c.Path, h.member(h.begin))
	r.Method(http.MethodPost, c.Path+"/{id}/parts", h.member(h.parts))
	r.Method(http.MethodPost, c.Path+"/{id}/complete", h.member(h.complete))
	r.Method(http.MethodGet, c.Path+"/{id}", h.member(h.status))
	r.Method(http.MethodDelete, c.Path+"/{id}", h.member(h.cancel))

	if disk := c.Files.DiskHandler(); disk != nil && !c.NoDisk {
		// The links carry their own signature, so these need no account.
		r.Method(http.MethodPut, storage.DiskPath+"/part", disk)
		r.Method(http.MethodGet, storage.DiskPath+"/object", disk)
		r.Method(http.MethodGet, storage.DiskPath+"/public", disk)
	}
}

// member wraps a handler that needs an account.
func (h *handler) member(fn func(w http.ResponseWriter, r *http.Request, owner int64)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		owner, ok := h.Owner(r)
		if !ok {
			h.fail(w, r, http.StatusUnauthorized, "login", "")
			return
		}
		fn(w, r, owner)
	})
}

// writeJSON sends v. Answers are about one account's uploads and hold signed
// links, so nothing may keep a copy.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

type errorBody struct {
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	} `json:"error"`
}

// fail sends an error. message, when empty, is the standard sentence for the
// code.
func (h *handler) fail(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if message == "" {
		message = ui.T(r.Context(), "upload.error."+code)
	}
	var body errorBody
	body.Error.Code, body.Error.Message = code, message
	writeJSON(w, status, body)
}

// failWith turns an error from the storage service into an answer.
func (h *handler) failWith(w http.ResponseWriter, r *http.Request, err error, kind string) {
	var refused *storage.Refusal
	switch {
	case errors.As(err, &refused):
		k, _ := h.Files.Kind(kind)
		h.fail(w, r, http.StatusUnprocessableEntity, refused.Code, refusalText(r.Context(), refused.Code, k))
	case errors.Is(err, storage.ErrNotFound):
		h.fail(w, r, http.StatusNotFound, "not_found", "")
	case errors.Is(err, context.Canceled):
		// The visitor went away; there is nobody to answer.
	default:
		h.Log.Error("upload endpoint failed", "path", r.URL.Path, "error", err.Error())
		h.fail(w, r, http.StatusInternalServerError, "server", "")
	}
}

// read decodes a request's JSON body into v. It answers the request itself
// and returns false when the body is too large or not the JSON expected.
func (h *handler) read(w http.ResponseWriter, r *http.Request, v any) bool {
	if ct := r.Header.Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
		h.fail(w, r, http.StatusBadRequest, "bad_request", "")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			h.fail(w, r, http.StatusRequestEntityTooLarge, "bad_request", "")
		} else {
			h.fail(w, r, http.StatusBadRequest, "bad_request", "")
		}
		return false
	}
	if _, err := dec.Token(); err != io.EOF {
		h.fail(w, r, http.StatusBadRequest, "bad_request", "")
		return false
	}
	return true
}

func (h *handler) begin(w http.ResponseWriter, r *http.Request, owner int64) {
	var in struct {
		Kind   string `json:"kind"`
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		Head   []byte `json:"head"` // base64 in the JSON
		Resume string `json:"resume"`
	}
	if !h.read(w, r, &in) {
		return
	}
	if !h.allowed(w, r, "upload-begin", owner, h.BeginsPerHour) {
		return
	}
	up, err := h.Files.Begin(r.Context(), owner, storage.BeginInput{Kind: in.Kind, Name: in.Name, Size: in.Size, Head: in.Head, Resume: in.Resume})
	if err != nil {
		var refused *storage.Refusal
		if errors.As(err, &refused) {
			// The account and the reason, never what was sent.
			h.Log.Info("upload refused", "owner", owner, "kind", safeKind(h.Files, in.Kind), "reason", refused.Code)
		}
		h.failWith(w, r, err, in.Kind)
		return
	}
	done := up.Done
	if done == nil {
		done = []int{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": up.ID, "partSize": up.PartSize, "parts": up.Parts, "done": done})
}

// allowed applies a per-account limit. It answers the request itself and
// returns false when the account is over the limit, or when the limit
// cannot be checked: without the limit the endpoint must not work at all.
func (h *handler) allowed(w http.ResponseWriter, r *http.Request, name string, owner int64, perHour int) bool {
	if h.Limiter == nil {
		return true
	}
	res, err := h.Limiter.Allow(r.Context(), name, strconv.FormatInt(owner, 10), perHour, time.Hour)
	if err != nil {
		h.Log.Error("upload rate limit unavailable", "error", err.Error())
		h.fail(w, r, http.StatusServiceUnavailable, "server", "")
		return false
	}
	if !res.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(int(res.RetryAfter/time.Second)+1))
		h.fail(w, r, http.StatusTooManyRequests, "rate", "")
		return false
	}
	return true
}

// safeKind returns name when it is a registered kind, and a fixed word
// otherwise, so that a log line never carries text a visitor made up.
func safeKind(files *storage.Service, name string) string {
	if _, ok := files.Kind(name); ok {
		return name
	}
	return "(unknown)"
}

func (h *handler) parts(w http.ResponseWriter, r *http.Request, owner int64) {
	var in struct {
		Numbers []int `json:"numbers"`
	}
	if !h.read(w, r, &in) {
		return
	}
	links, err := h.Files.PartLinks(r.Context(), owner, r.PathValue("id"), in.Numbers)
	if err != nil {
		h.failWith(w, r, err, "")
		return
	}
	out := make(map[string]string, len(links))
	for n, link := range links {
		out[strconv.Itoa(n)] = link
	}
	writeJSON(w, http.StatusOK, map[string]any{"links": out})
}

type fileBody struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Size   int64  `json:"size"`
	Type   string `json:"type"`
	Kind   string `json:"kind"`
	Width  int    `json:"width,omitempty"`
	Height int    `json:"height,omitempty"`
}

type resultBody struct {
	State   string    `json:"state"`
	File    *fileBody `json:"file,omitempty"`
	Reason  string    `json:"reason,omitempty"`
	Message string    `json:"message,omitempty"`
	Missing []int     `json:"missing,omitempty"`
}

// result writes the state of an upload.
func (h *handler) result(w http.ResponseWriter, r *http.Request, res storage.Result) {
	body := resultBody{State: string(res.State), Reason: res.Reason, Missing: res.Missing}
	if f := res.File; f != nil {
		body.File = &fileBody{ID: f.ID, Name: f.Name, Size: f.Size, Type: f.ContentType, Kind: f.Kind, Width: f.Width, Height: f.Height}
	}
	if res.State == storage.StateRefused {
		k, _ := h.Files.Kind(res.Kind)
		body.Message = refusalText(r.Context(), res.Reason, k)
	}
	writeJSON(w, http.StatusOK, body)
}

func (h *handler) complete(w http.ResponseWriter, r *http.Request, owner int64) {
	if !h.allowed(w, r, "upload-complete", owner, h.CompletesPerHour) {
		return
	}
	res, err := h.Files.Complete(r.Context(), owner, r.PathValue("id"))
	if err != nil {
		h.failWith(w, r, err, "")
		return
	}
	h.result(w, r, res)
}

func (h *handler) status(w http.ResponseWriter, r *http.Request, owner int64) {
	res, err := h.Files.Status(r.Context(), owner, r.PathValue("id"))
	if err != nil {
		h.failWith(w, r, err, "")
		return
	}
	h.result(w, r, res)
}

func (h *handler) cancel(w http.ResponseWriter, r *http.Request, owner int64) {
	if err := h.Files.Cancel(r.Context(), owner, r.PathValue("id")); err != nil {
		h.failWith(w, r, err, "")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusNoContent)
}
