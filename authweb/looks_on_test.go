//go:build keeldev

package authweb

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

func TestLooksPageInDevelopment(t *testing.T) {
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	cfg := Config{
		SiteName: "Test Site",
		Log:      slog.New(slog.NewTextHandler(io.Discard, nil)),
		Page: func(r *http.Request, title string) ui.Page {
			return ui.Page{Title: title, Assets: assets, Look: DevLook(r, config.Development)}
		},
	}
	// Not in production or test mode, even in a dev build.
	for _, env := range []config.Env{config.Production, config.Test} {
		m := mux{http.NewServeMux()}
		MountLooks(m, env, cfg)
		rec := httptest.NewRecorder()
		m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("env %s: %d", env, rec.Code)
		}
	}
	m := mux{http.NewServeMux()}
	MountLooks(m, config.Development, cfg)

	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath, nil))
	body := rec.Body.String()
	if rec.Code != 200 || !strings.Contains(body, "Look A: Harbor") || !strings.Contains(body, "Save changes") || !strings.Contains(body, "Continue with Google") {
		t.Fatalf("looks page: %d\n%s", rec.Code, body)
	}
	if strings.Contains(body, "data-look") {
		t.Fatal("the default look carries data-look")
	}
	checkNoInline(t, LooksPath, body)

	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath+"/use?look=b", nil))
	if rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Set-Cookie"), lookCookie+"=b") {
		t.Fatalf("switching look: %d %q", rec.Code, rec.Header().Get("Set-Cookie"))
	}
	r := httptest.NewRequest("GET", LooksPath, nil)
	r.AddCookie(&http.Cookie{Name: lookCookie, Value: "b"})
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, r)
	if !strings.Contains(rec.Body.String(), `data-look="b"`) {
		t.Fatal("look B was not applied")
	}
	// A made-up look value falls back to the default.
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath+"/use?look=%22%3E%3Cscript%3E", nil))
	if !strings.Contains(rec.Header().Get("Set-Cookie"), lookCookie+"=a") {
		t.Fatalf("a made-up look was stored: %q", rec.Header().Get("Set-Cookie"))
	}
}
