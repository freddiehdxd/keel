package ratelimit

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/web"
)

// The refusals go through web.Error, so a site's error pages cover them and
// an htmx request gets a toast instead of a page.
func TestRefusalsUseTheSiteErrorPage(t *testing.T) {
	pages := web.ErrorPages{Page: func(w http.ResponseWriter, _ *http.Request, status int) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte("PAGE"))
	}}
	serve := func(fn http.HandlerFunc, htmx bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("POST", "/login", nil)
		if htmx {
			r.Header.Set("HX-Request", "true")
		}
		rec := httptest.NewRecorder()
		web.Errors(pages)(fn).ServeHTTP(rec, r)
		return rec
	}
	rec := serve(func(w http.ResponseWriter, r *http.Request) { TooMany(w, r, 1500*time.Millisecond) }, false)
	if rec.Code != 429 || rec.Body.String() != "PAGE" || rec.Header().Get("Retry-After") != "2" {
		t.Errorf("TooMany: %d %q Retry-After %q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	rec = serve(func(w http.ResponseWriter, r *http.Request) { Unavailable(w, r) }, false)
	if rec.Code != 503 || rec.Body.String() != "PAGE" || rec.Header().Get("Retry-After") != "5" {
		t.Errorf("Unavailable: %d %q Retry-After %q", rec.Code, rec.Body.String(), rec.Header().Get("Retry-After"))
	}
	rec = serve(func(w http.ResponseWriter, r *http.Request) { TooMany(w, r, time.Second) }, true)
	if rec.Code != 429 || rec.Body.String() == "PAGE" || rec.Header().Get("HX-Trigger") == "" || rec.Header().Get("HX-Reswap") != "none" {
		t.Errorf("TooMany on htmx: %d %q trigger %q", rec.Code, rec.Body.String(), rec.Header().Get("HX-Trigger"))
	}
}
