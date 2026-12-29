package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/config"
)

// toastFrom decodes the toast messages carried by an HX-Trigger header.
func toastFrom(t *testing.T, header string) []Message {
	t.Helper()
	for _, c := range header {
		if c > 126 || c < 32 {
			t.Fatalf("the header holds a character outside printable ASCII: %q", header)
		}
	}
	var events map[string]struct {
		Messages []Message `json:"messages"`
	}
	if err := json.Unmarshal([]byte(header), &events); err != nil {
		t.Fatalf("HX-Trigger is not JSON: %v\n%s", err, header)
	}
	return events[ToastEvent].Messages
}

// errorPages returns pages that write a recognisable body.
func errorPages() ErrorPages {
	return ErrorPages{
		Page: func(w http.ResponseWriter, _ *http.Request, status int) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write([]byte("<h1>PAGE</h1>"))
		},
		Text: func(_ *http.Request, status int) string {
			if status == http.StatusTeapot {
				return "Błąd ✓ 😀"
			}
			return "translated " + http.StatusText(status)
		},
	}
}

// serveError calls Error for a request, behind Errors when pages are given.
func serveError(p *ErrorPages, status int, header map[string]string) *httptest.ResponseRecorder {
	var h http.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "7")
		Error(w, r, status)
	})
	if p != nil {
		h = Errors(*p)(h)
	}
	r := httptest.NewRequest("GET", "/x", nil)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestErrorWithoutPagesIsPlainText(t *testing.T) {
	rec := serveError(nil, http.StatusNotFound, nil)
	if rec.Code != 404 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("got %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Body.String() != ErrorText(404)+"\n" || ErrorText(404) == "" {
		t.Errorf("body %q", rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("an error response may be stored")
	}
	if rec.Header().Get("Retry-After") != "7" {
		t.Error("a header the caller set was dropped")
	}
}

func TestErrorTextCoversTheStatusesKeelSends(t *testing.T) {
	for _, status := range []int{400, 403, 404, 405, 421, 429, 500, 503} {
		if text := ErrorText(status); text == "" || text == http.StatusText(status)+"." {
			t.Errorf("no sentence for %d: %q", status, text)
		}
	}
	if ErrorText(418) == "" {
		t.Error("an unlisted status has no text at all")
	}
}

func TestErrorUsesTheSitePage(t *testing.T) {
	p := errorPages()
	rec := serveError(&p, http.StatusForbidden, nil)
	if rec.Code != 403 || rec.Body.String() != "<h1>PAGE</h1>" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Error("an error page may be stored")
	}
}

// htmx swaps error responses like any other, so a full page would land inside
// whatever small target the request had. The visitor gets a toast instead and
// the page stays as it was.
func TestErrorOnAnHTMXRequestIsAToastNotAPage(t *testing.T) {
	p := errorPages()
	rec := serveError(&p, http.StatusInternalServerError, map[string]string{"HX-Request": "true"})
	if rec.Code != 500 {
		t.Fatalf("status %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "PAGE") {
		t.Errorf("the page was sent to an htmx request: %q", rec.Body.String())
	}
	if rec.Header().Get("HX-Reswap") != "none" {
		t.Errorf("HX-Reswap = %q, want none", rec.Header().Get("HX-Reswap"))
	}
	msgs := toastFrom(t, rec.Header().Get("HX-Trigger"))
	if len(msgs) != 1 || msgs[0].Kind != KindError || msgs[0].Text != "translated Internal Server Error" {
		t.Errorf("toast = %+v", msgs)
	}
}

func TestErrorOnAnHTMXRequestWithoutPagesUsesTheDefaultText(t *testing.T) {
	rec := serveError(nil, http.StatusTooManyRequests, map[string]string{"HX-Request": "true"})
	msgs := toastFrom(t, rec.Header().Get("HX-Trigger"))
	if len(msgs) != 1 || msgs[0].Text != ErrorText(429) {
		t.Errorf("toast = %+v", msgs)
	}
}

// htmx marks a link that replaces one part of the page (hx-boost with
// hx-select) exactly like a boosted page load. A full error page sent to it
// would be searched for that part, not found, and the part would vanish. So
// every htmx request gets the toast, and is told to change nothing: not the
// page, and not the address.
func TestErrorOnABoostedRequestIsAToastToo(t *testing.T) {
	p := errorPages()
	rec := serveError(&p, http.StatusInternalServerError, map[string]string{"HX-Request": "true", "HX-Boosted": "true", "HX-Request-Type": "full"})
	if strings.Contains(rec.Body.String(), "PAGE") {
		t.Fatalf("the page was sent: %q", rec.Body.String())
	}
	if rec.Header().Get("HX-Reswap") != "none" || rec.Header().Get("HX-Push-Url") != "false" {
		t.Errorf("HX-Reswap %q, HX-Push-Url %q", rec.Header().Get("HX-Reswap"), rec.Header().Get("HX-Push-Url"))
	}
	if msgs := toastFrom(t, rec.Header().Get("HX-Trigger")); len(msgs) != 1 || msgs[0].Kind != KindError {
		t.Errorf("toast = %+v", msgs)
	}
}

// Restoring a page from history replaces the whole document, so that request
// gets the page.
func TestErrorOnAHistoryRestoreIsThePage(t *testing.T) {
	p := errorPages()
	rec := serveError(&p, http.StatusNotFound, map[string]string{"HX-Request": "true", "HX-History-Restore-Request": "true"})
	if rec.Body.String() != "<h1>PAGE</h1>" || rec.Header().Get("HX-Trigger") != "" {
		t.Errorf("got %q trigger %q", rec.Body.String(), rec.Header().Get("HX-Trigger"))
	}
}

func TestErrorToastTextIsEscapedForTheHeader(t *testing.T) {
	p := errorPages()
	rec := serveError(&p, http.StatusTeapot, map[string]string{"HX-Request": "true"})
	msgs := toastFrom(t, rec.Header().Get("HX-Trigger"))
	if len(msgs) != 1 || msgs[0].Text != "Błąd ✓ 😀" {
		t.Errorf("toast = %+v, header %q", msgs, rec.Header().Get("HX-Trigger"))
	}
}

// The page that reports a failure must not be able to turn it into no
// response at all.
func TestErrorSurvivesAPanicInTheSitePage(t *testing.T) {
	p := ErrorPages{Page: func(http.ResponseWriter, *http.Request, int) { panic("broken layout") }}
	rec := serveError(&p, http.StatusNotFound, nil)
	if rec.Code != 404 || rec.Body.String() != ErrorText(404)+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body.String())
	}
	q := ErrorPages{Text: func(*http.Request, int) string { panic("broken catalogue") }}
	rec = serveError(&q, http.StatusNotFound, nil)
	if rec.Code != 404 || rec.Body.String() != ErrorText(404)+"\n" {
		t.Fatalf("after a panic in Text: %d %q", rec.Code, rec.Body.String())
	}
}

// Keel's own refusals all go through Error, so a site's pages cover them.
func TestKeelRefusalsUseTheSitePage(t *testing.T) {
	p := errorPages()
	site := SiteConfig{URL: mustURL(t, "https://example.com")}
	cases := map[string]struct {
		h      http.Handler
		method string
		header map[string]string
		want   int
	}{
		"panic": {
			h:    Recover(quietLogger())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") })),
			want: 500,
		},
		"cross-origin": {
			h:      CSRF(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})),
			method: "POST", header: map[string]string{"Sec-Fetch-Site": "cross-site"},
			want: 403,
		},
		"wrong host": {
			h:    RequireHost(site, config.Production)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})),
			want: 421,
		},
	}
	for name, c := range cases {
		method := c.method
		if method == "" {
			method = "GET"
		}
		r := httptest.NewRequest(method, "http://other.test/x", nil)
		for k, v := range c.header {
			r.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		Errors(p)(c.h).ServeHTTP(rec, r)
		if rec.Code != c.want || rec.Body.String() != "<h1>PAGE</h1>" {
			t.Errorf("%s: got %d %q, want %d and the site page", name, rec.Code, rec.Body.String(), c.want)
		}
	}
}
