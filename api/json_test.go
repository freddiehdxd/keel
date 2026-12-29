package api

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

func TestJSONWritesAValue(t *testing.T) {
	rec := httptest.NewRecorder()
	JSON(rec, http.StatusCreated, map[string]any{"id": 7, "note": "<b>&"})
	res := rec.Result()
	if res.StatusCode != 201 {
		t.Errorf("status %d", res.StatusCode)
	}
	for name, want := range map[string]string{
		"Content-Type":           "application/json; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := res.Header.Get(name); got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
	// Characters that mean something in HTML are escaped, so a body can
	// never be read as a page.
	if body := rec.Body.String(); body != `{"id":7,"note":"\u003cb\u003e\u0026"}`+"\n" {
		t.Errorf("body = %q", body)
	}
}

func TestJSONThatCannotBeEncodedIsAServerError(t *testing.T) {
	rec := httptest.NewRecorder()
	JSON(rec, http.StatusOK, map[string]any{"f": func() {}})
	if rec.Code != 500 || !strings.Contains(rec.Body.String(), `{"error":{"code":"server","message":"`) {
		t.Errorf("%d %s", rec.Code, rec.Body.String())
	}
}

func TestErrorHasOneShape(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/own":
			Error(w, r, http.StatusUnprocessableEntity, "name_taken", "That name is in use.")
		case "/standard":
			Error(w, r, http.StatusTooManyRequests, "rate_limited", "")
		default:
			Error(w, r, http.StatusTeapot, "made_up", "")
		}
	})
	a := call(t, handler, "GET", "/own", "")
	if a.status != 422 || a.body != `{"error":{"code":"name_taken","message":"That name is in use."}}`+"\n" {
		t.Errorf("own message: %d %q", a.status, a.body)
	}
	if a.header.Get("Cache-Control") != "no-store" || a.header.Get("Content-Type") != "application/json; charset=utf-8" {
		t.Errorf("headers: %v", a.header)
	}
	// Without a message, a code Keel knows gets Keel's sentence, and any
	// other code gets a sentence for the status.
	if a := call(t, handler, "GET", "/standard", ""); a.Error.Message != ui.T(t.Context(), "api.error.rate_limited") || a.Error.Message == "api.error.rate_limited" {
		t.Errorf("standard message: %q", a.Error.Message)
	}
	if a := call(t, handler, "GET", "/other", ""); a.status != 418 || a.Error.Code != "made_up" || a.Error.Message == "" || strings.Contains(a.Error.Message, "api.error") {
		t.Errorf("unknown code: %d %+v", a.status, a.Error)
	}
}

func TestNotFoundAndMethodNotAllowed(t *testing.T) {
	a := call(t, http.HandlerFunc(NotFound), "GET", "/api/v1/nothing", "")
	if a.status != 404 || a.Error.Code != "not_found" || a.Error.Message == "" {
		t.Errorf("not found: %d %s", a.status, a.body)
	}
	a = call(t, http.HandlerFunc(MethodNotAllowed), "PATCH", "/api/v1/me", "")
	if a.status != 405 || a.Error.Code != "method_not_allowed" || a.Error.Message == "" {
		t.Errorf("method not allowed: %d %s", a.status, a.body)
	}
}

type thing struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

func TestDecodeIsStrict(t *testing.T) {
	const limit = 200
	var got thing
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = thing{}
		if !Decode(w, r, &got, limit) {
			return
		}
		JSON(w, http.StatusOK, got)
	})
	json := []string{"Content-Type", "application/json"}
	cases := []struct {
		what    string
		body    string
		headers []string
		status  int
		code    string
	}{
		{"a good body", `{"name":"a","count":2}`, json, 200, ""},
		{"a good body with a charset", ` {"name":"a","count":2} ` + "\n", []string{"Content-Type", "application/json; charset=utf-8"}, 200, ""},
		{"an unknown field", `{"name":"a","admin":true}`, json, 400, "unknown_field"},
		{"two values", `{"name":"a"}{"name":"b"}`, json, 400, "bad_json"},
		{"text after the value", `{"name":"a"} and more`, json, 400, "bad_json"},
		{"not JSON", `name=a`, json, 400, "bad_json"},
		{"cut short", `{"name":"a"`, json, 400, "bad_json"},
		{"no body", ``, json, 400, "bad_json"},
		{"a value of the wrong type", `{"name":"a","count":"two"}`, json, 400, "invalid_field"},
		{"a list where an object belongs", `[1,2]`, json, 400, "invalid_field"},
		{"too large", `{"name":"` + strings.Repeat("a", limit) + `"}`, json, 413, "too_large"},
		{"a form", `{"name":"a"}`, []string{"Content-Type", "application/x-www-form-urlencoded"}, 415, "unsupported_media_type"},
		{"plain text", `{"name":"a"}`, []string{"Content-Type", "text/plain"}, 415, "unsupported_media_type"},
		{"no content type", `{"name":"a"}`, nil, 415, "unsupported_media_type"},
		{"a type that only starts like JSON", `{"name":"a"}`, []string{"Content-Type", "application/jsonp"}, 415, "unsupported_media_type"},
		{"a charset that is not UTF-8", `{"name":"a"}`, []string{"Content-Type", "application/json; charset=latin1"}, 415, "unsupported_media_type"},
	}
	for _, c := range cases {
		a := call(t, handler, "POST", "/", c.body, c.headers...)
		if a.status != c.status || a.Error.Code != c.code {
			t.Errorf("%s: %d %q, want %d %q (%s)", c.what, a.status, a.Error.Code, c.status, c.code, a.body)
			continue
		}
		if c.status == 200 {
			if got != (thing{Name: "a", Count: 2}) {
				t.Errorf("%s: decoded %+v", c.what, got)
			}
			continue
		}
		if a.Error.Message == "" || strings.HasPrefix(a.Error.Message, "api.") {
			t.Errorf("%s: message %q", c.what, a.Error.Message)
		}
	}
	// The answer names the field that was not expected, and nothing else of
	// what was sent.
	a := call(t, handler, "POST", "/", `{"secret_note":"hunter2"}`, json...)
	if !strings.Contains(a.Error.Message, "secret_note") || strings.Contains(a.body, "hunter2") {
		t.Errorf("unknown field message: %s", a.body)
	}
	// A wrong value names the field and never echoes the value.
	a = call(t, handler, "POST", "/", `{"count":"hunter2"}`, json...)
	if !strings.Contains(a.Error.Message, "count") || strings.Contains(a.body, "hunter2") {
		t.Errorf("wrong type message: %s", a.body)
	}
	// A very long field name is cut, not echoed whole.
	a = call(t, handler, "POST", "/", `{"`+strings.Repeat("x", 150)+`":1}`, json...)
	if a.status != 400 || len(a.Error.Message) > 150 {
		t.Errorf("long field name: %d %d characters", a.status, len(a.Error.Message))
	}
}

func TestDecodeHasADefaultSizeLimit(t *testing.T) {
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var v thing
		if Decode(w, r, &v, 0) {
			JSON(w, http.StatusOK, v)
		}
	})
	json := []string{"Content-Type", "application/json"}
	if a := call(t, handler, "POST", "/", `{"name":"`+strings.Repeat("a", 500<<10)+`"}`, json...); a.status != 200 {
		t.Errorf("half a megabyte: %d", a.status)
	}
	if a := call(t, handler, "POST", "/", `{"name":"`+strings.Repeat("a", DefaultMaxBytes)+`"}`, json...); a.status != 413 {
		t.Errorf("over the default limit: %d", a.status)
	}
}

func TestPaging(t *testing.T) {
	var got Paging
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p, ok := ReadPaging(w, r, 20, 100)
		if !ok {
			return
		}
		got = p
		items := []string{}
		next := ""
		if p.Cursor == "" {
			items, next = []string{"a", "b"}, "after-b"
		}
		JSON(w, http.StatusOK, NewPage(items, next))
	})
	if a := call(t, handler, "GET", "/things", ""); a.status != 200 || got != (Paging{Limit: 20}) || a.body != `{"data":["a","b"],"next_cursor":"after-b"}`+"\n" {
		t.Errorf("defaults: %d %+v %s", a.status, got, a.body)
	}
	// The last page says so by leaving the cursor out, and an empty page is
	// an empty list, never null.
	if a := call(t, handler, "GET", "/things?limit=5&cursor=after-b", ""); a.status != 200 || got != (Paging{Limit: 5, Cursor: "after-b"}) || a.body != `{"data":[]}`+"\n" {
		t.Errorf("second page: %d %+v %s", a.status, got, a.body)
	}
	if a := call(t, handler, "GET", "/things?limit=5000", ""); a.status != 200 || got.Limit != 100 {
		t.Errorf("a limit over the most allowed: %d %+v", a.status, got)
	}
	for _, bad := range []string{"limit=0", "limit=-3", "limit=ten", "limit=1.5", "cursor=" + strings.Repeat("c", 600)} {
		a := call(t, handler, "GET", "/things?"+bad, "")
		if a.status != 400 || a.Error.Code != "bad_request" || a.Error.Message == "" {
			t.Errorf("%.20s: %d %s", bad, a.status, a.body)
		}
	}
	if p := NewPage[int](nil, ""); p.Data == nil {
		t.Error("NewPage kept a nil list")
	}
}

func TestEveryErrorCodeHasAMessage(t *testing.T) {
	for _, code := range []string{
		"unauthorized", "insufficient_scope", "rate_limited", "unavailable", "server", "not_found", "method_not_allowed",
		"unsupported_media_type", "too_large", "bad_json", "unknown_field", "invalid_field", "bad_request", "forbidden", "error",
	} {
		if !ui.HasMessage(ui.DefaultLang, "api.error."+code) {
			t.Errorf("no message for the code %s", code)
		}
	}
}

func TestErrorPagesAnswerInJSONUnderTheAPIAndLeaveTheRestAlone(t *testing.T) {
	htmlPages := web.ErrorPages{
		Page: func(w http.ResponseWriter, r *http.Request, status int) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<h1>the site's own error page</h1>"))
		},
		Text: func(r *http.Request, status int) string { return "the site's own sentence" },
	}
	refuse := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		status, _ := strconv.Atoi(r.URL.Query().Get("status"))
		web.Error(w, r, status)
	})
	// The cross-site check is one of the refusals that happen before any
	// API route is reached.
	site := web.Errors(ErrorPages("/api/", htmlPages))(web.CSRF(refuse))

	for status, code := range map[int]string{
		400: "bad_request", 401: "unauthorized", 403: "forbidden", 404: "not_found", 405: "method_not_allowed",
		429: "rate_limited", 500: "server", 503: "unavailable", 418: "error",
	} {
		a := call(t, site, "GET", "/api/v1/things?status="+strconv.Itoa(status), "")
		if a.status != status || a.Error.Code != code || a.Error.Message == "" || strings.HasPrefix(a.Error.Message, "api.") {
			t.Errorf("status %d under the API: %d %s", status, a.status, a.body)
		}
		if strings.Contains(a.body, "<h1>") {
			t.Errorf("status %d under the API got the HTML page", status)
		}
	}
	a := call(t, site, "POST", "/api/v1/things", "", "Sec-Fetch-Site", "cross-site")
	if a.status != 403 || a.Error.Code != "forbidden" {
		t.Errorf("a cross-site POST to the API: %d %s", a.status, a.body)
	}
	// Everything else keeps the site's page, and its sentence for htmx.
	page := call(t, site, "GET", "/pricing?status=404", "")
	if page.status != 404 || !strings.Contains(page.body, "the site's own error page") {
		t.Errorf("a page outside the API: %d %s", page.status, page.body)
	}
	toast := call(t, site, "GET", "/pricing?status=404", "", "HX-Request", "true")
	if toast.status != 404 || !strings.Contains(toast.header.Get("HX-Trigger"), "the site's own sentence") {
		t.Errorf("an htmx request outside the API: %d %v", toast.status, toast.header)
	}
	// An address that only starts with the same letters is not the API.
	if page := call(t, site, "GET", "/api-docs?status=404", ""); !strings.Contains(page.body, "the site's own error page") {
		t.Errorf("/api-docs: %s", page.body)
	}

	// Without pages of its own, the rest of the site gets the plain sentence.
	bare := web.Errors(ErrorPages("/api/", web.ErrorPages{}))(refuse)
	if a := call(t, bare, "GET", "/api/v1/x?status=404", ""); a.Error.Code != "not_found" {
		t.Errorf("bare, under the API: %s", a.body)
	}
	plain := call(t, bare, "GET", "/pricing?status=404", "")
	if plain.status != 404 || plain.body != web.ErrorText(404)+"\n" || !strings.HasPrefix(plain.header.Get("Content-Type"), "text/plain") {
		t.Errorf("bare, outside the API: %d %q", plain.status, plain.body)
	}
}
