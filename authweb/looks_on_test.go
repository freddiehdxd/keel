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
	"github.com/freddiehdxd/keel/seo"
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
			return ui.Page{Meta: seo.Meta{Title: title}, Assets: assets}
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
	if rec.Code != 200 || !strings.Contains(body, "Components") || !strings.Contains(body, "Save changes") || !strings.Contains(body, "Continue with Google") {
		t.Fatalf("component preview: %d\n%s", rec.Code, body)
	}
	if strings.Contains(body, "data-look") {
		t.Fatal("the page carries a look selector; only one look exists")
	}
	checkNoInline(t, LooksPath, body)
	// The switch between looks is gone.
	rec = httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath+"/use?look=b", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("the look switch still exists: %d", rec.Code)
	}
}
