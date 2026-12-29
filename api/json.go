package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// DefaultMaxBytes is the largest request body Decode reads when the caller
// names no limit: 1 MiB.
const DefaultMaxBytes = 1 << 20

// maxCursor is the longest cursor ReadPaging accepts, in bytes.
const maxCursor = 512

// errorBody is the one shape every error has.
type errorBody struct {
	Error errorDetail `json:"error"`
}

// errorDetail is the inside of an error.
type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// JSON writes v as the JSON answer with the given status. The answer is
// marked as not to be stored: what an API says is meant for the one who
// asked. Characters that mean something in HTML are escaped, and the type is
// fixed, so a body can never be read as a page. A value that cannot be
// encoded becomes a 500 in the error shape, with nothing half-written.
func JSON(w http.ResponseWriter, status int, v any) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(v); err != nil {
		buf.Reset()
		status = http.StatusInternalServerError
		_ = json.NewEncoder(&buf).Encode(errorBody{Error: errorDetail{Code: "server", Message: web.ErrorText(status)}})
	}
	h := w.Header()
	h.Set("Content-Type", "application/json; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_, _ = w.Write(buf.Bytes())
}

// Error writes an error in the shape every API error has:
//
//	{"error":{"code":"...","message":"..."}}
//
// code is a short fixed word for programs, such as "not_found". message is
// one sentence for a person; it must never repeat a database or provider
// message. With an empty message, a code Keel uses itself gets Keel's
// sentence for it in the request's language, and any other code gets a
// general sentence for the status. Headers already set, such as Retry-After,
// are kept.
func Error(w http.ResponseWriter, r *http.Request, status int, code, message string) {
	if message == "" {
		message = standardMessage(r, status, code)
	}
	JSON(w, status, errorBody{Error: errorDetail{Code: code, Message: message}})
}

// standardMessage returns Keel's sentence for a code, or one for the status.
func standardMessage(r *http.Request, status int, code string) string {
	if key := "api.error." + code; ui.HasMessage(ui.DefaultLang, key) {
		return ui.T(r.Context(), key)
	}
	return web.ErrorText(status)
}

// NotFound answers 404 in the error shape. Give it to the router as the
// answer for an API address that does not exist, so that a client never
// gets the HTML site's error page.
func NotFound(w http.ResponseWriter, r *http.Request) {
	Error(w, r, http.StatusNotFound, "not_found", "")
}

// MethodNotAllowed answers 405 in the error shape. Give it to the router as
// the answer for a method an API address does not accept.
func MethodNotAllowed(w http.ResponseWriter, r *http.Request) {
	Error(w, r, http.StatusMethodNotAllowed, "method_not_allowed", "")
}

// unknownField finds the field's name in encoding/json's error for a field
// the target does not have.
var unknownField = regexp.MustCompile(`unknown (?:field|name) ("(?:[^"\\]|\\.)*")`)

// Decode reads the request's JSON body into v, which must be a pointer. It
// is strict: the Content-Type must be application/json, the body must be
// exactly one JSON value, a field v does not have is refused, and at most
// maxBytes are read (zero or less means DefaultMaxBytes).
//
// When the body is not acceptable Decode answers the request itself and
// returns false; the handler just returns. The answers are 415 for another
// content type, 413 for a body over the limit, and 400 for a body that is
// not JSON, holds more than one value, has an unknown field or has a value
// of the wrong type. The answer names the field at fault and never repeats
// a value that was sent.
func Decode(w http.ResponseWriter, r *http.Request, v any, maxBytes int64) bool {
	if !isJSON(r.Header.Get("Content-Type")) {
		Error(w, r, http.StatusUnsupportedMediaType, "unsupported_media_type", "")
		return false
	}
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		decodeFailed(w, r, err)
		return false
	}
	// Anything after the first value, other than white space, is refused:
	// a second value would otherwise be silently ignored.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			Error(w, r, http.StatusRequestEntityTooLarge, "too_large", "")
		} else {
			Error(w, r, http.StatusBadRequest, "bad_json", "")
		}
		return false
	}
	return true
}

// isJSON reports whether a Content-Type header names JSON in UTF-8.
func isJSON(header string) bool {
	typ, params, err := mime.ParseMediaType(header)
	if err != nil || typ != "application/json" {
		return false
	}
	charset, given := params["charset"]
	return !given || strings.EqualFold(charset, "utf-8")
}

// decodeFailed answers a request whose body could not be decoded.
func decodeFailed(w http.ResponseWriter, r *http.Request, err error) {
	var (
		tooBig    *http.MaxBytesError
		wrongType *json.UnmarshalTypeError
	)
	switch {
	case errors.As(err, &tooBig):
		Error(w, r, http.StatusRequestEntityTooLarge, "too_large", "")
	case errors.As(err, &wrongType):
		// Field is the path in the handler's own type, never what was sent.
		if wrongType.Field == "" {
			Error(w, r, http.StatusBadRequest, "invalid_field", "")
			return
		}
		Error(w, r, http.StatusBadRequest, "invalid_field", ui.T(r.Context(), "api.error.invalid_field.named", wrongType.Field))
	default:
		if m := unknownField.FindStringSubmatch(err.Error()); m != nil {
			if name, err := strconv.Unquote(m[1]); err == nil {
				Error(w, r, http.StatusBadRequest, "unknown_field", ui.T(r.Context(), "api.error.unknown_field.named", shorten(name, 64)))
				return
			}
			Error(w, r, http.StatusBadRequest, "unknown_field", "")
			return
		}
		Error(w, r, http.StatusBadRequest, "bad_json", "")
	}
}

// shorten cuts s to at most max characters.
func shorten(s string, max int) string {
	if r := []rune(s); len(r) > max {
		return string(r[:max]) + "…"
	}
	return s
}

// Paging is what a list endpoint reads from the query string.
type Paging struct {
	// Limit is how many items to return.
	Limit int
	// Cursor says where to carry on from: the NextCursor of the page
	// before. Empty for the first page. What it holds is the endpoint's own
	// business; treat it as untrusted text.
	Cursor string
}

// ReadPaging reads the "limit" and "cursor" query parameters of a list
// request. Without a limit it is def; a limit over max becomes max. A limit
// that is not a whole number of 1 or more, or a cursor longer than 512
// bytes, gets a 400: ReadPaging answers the request itself and returns
// false.
func ReadPaging(w http.ResponseWriter, r *http.Request, def, max int) (Paging, bool) {
	q := r.URL.Query()
	p := Paging{Limit: def, Cursor: q.Get("cursor")}
	if raw := q.Get("limit"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			Error(w, r, http.StatusBadRequest, "bad_request", ui.T(r.Context(), "api.error.bad_limit"))
			return Paging{}, false
		}
		p.Limit = n
	}
	if p.Limit > max {
		p.Limit = max
	}
	if len(p.Cursor) > maxCursor {
		Error(w, r, http.StatusBadRequest, "bad_request", ui.T(r.Context(), "api.error.bad_cursor"))
		return Paging{}, false
	}
	return p, true
}

// Page is one page of a list, as it is written:
//
//	{"data":[...],"next_cursor":"..."}
//
// next_cursor is left out on the last page.
type Page[T any] struct {
	// Data is the items on this page.
	Data []T `json:"data"`
	// NextCursor is what to send as "cursor" to get the next page. Empty
	// means there is none.
	NextCursor string `json:"next_cursor,omitempty"`
}

// NewPage returns a Page of items. A nil list becomes an empty one, so the
// answer holds [] and never null.
func NewPage[T any](items []T, next string) Page[T] {
	if items == nil {
		items = []T{}
	}
	return Page[T]{Data: items, NextCursor: next}
}

// statusCodes are the error codes for refusals that carry only a status.
var statusCodes = map[int]string{
	http.StatusBadRequest:          "bad_request",
	http.StatusUnauthorized:        "unauthorized",
	http.StatusForbidden:           "forbidden",
	http.StatusNotFound:            "not_found",
	http.StatusMethodNotAllowed:    "method_not_allowed",
	http.StatusTooManyRequests:     "rate_limited",
	http.StatusInternalServerError: "server",
	http.StatusServiceUnavailable:  "unavailable",
}

// ErrorPages makes the refusals a site's own middleware raises come out in
// the API's error shape for addresses that start with prefix, and as rest
// everywhere else. Give the result to web.Errors:
//
//	web.Errors(api.ErrorPages("/api/", ui.ErrorPages(page)))
//
// Some refusals happen before any API route is reached: the cross-site
// check, the host check, a rate limit, a panic that was recovered, an
// address no route matches. They all answer through web.Error, which shows
// the site's HTML error page. With this, an API client gets JSON for those
// too. End prefix with a slash, so that "/api/" does not also claim
// "/api-docs".
func ErrorPages(prefix string, rest web.ErrorPages) web.ErrorPages {
	under := func(r *http.Request) bool { return strings.HasPrefix(r.URL.Path, prefix) }
	sentence := func(r *http.Request, status int) string {
		if rest.Text != nil {
			if text := rest.Text(r, status); text != "" {
				return text
			}
		}
		return web.ErrorText(status)
	}
	return web.ErrorPages{
		Page: func(w http.ResponseWriter, r *http.Request, status int) {
			switch {
			case under(r):
				code, known := statusCodes[status]
				if !known {
					code = "error"
				}
				Error(w, r, status, code, "")
			case rest.Page != nil:
				rest.Page(w, r, status)
			default:
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.WriteHeader(status)
				_, _ = io.WriteString(w, sentence(r, status)+"\n")
			}
		},
		Text: func(r *http.Request, status int) string {
			if under(r) {
				return ""
			}
			return sentence(r, status)
		},
	}
}
