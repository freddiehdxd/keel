package site_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/internal/site"
	"github.com/freddiehdxd/keel-starter/migrations"
)

func newApp(t *testing.T) (*site.App, http.Handler) {
	t.Helper()
	pool := keeltest.NewDB(t, db.Source{Name: "site", FS: migrations.FS})
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	siteURL, err := url.Parse("http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	app := &site.App{
		Pool:   pool,
		Assets: assets,
		Site:   web.SiteConfig{URL: siteURL},
		Env:    config.Test,
		Log:    slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	return app, app.Routes()
}

func do(h http.Handler, method, path string, headers map[string]string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, nil)
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestHomePage(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d", rec.Code)
	}
	body := rec.Body.String()
	if !regexp.MustCompile(`href="/static/css/site\.[0-9a-f]{12}\.css"`).MatchString(body) {
		t.Errorf("home page does not link the hashed stylesheet:\n%s", body)
	}
	if !strings.Contains(body, `hx-get="/fragments/greeting"`) {
		t.Errorf("home page has no htmx button:\n%s", body)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q", ct)
	}
	if strings.Contains(body, "/dev/reload") || strings.Contains(body, "dev/reload") {
		t.Errorf("the live-reload script is on a page outside development")
	}
}

func TestGreetingFragmentWithoutSeedData(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/fragments/greeting", map[string]string{"HX-Request": "true"})
	if rec.Code != 200 {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	if strings.Contains(body, "<html") {
		t.Errorf("a fragment must not be a whole page:\n%s", body)
	}
	if !strings.Contains(body, "Hello from Keel") {
		t.Errorf("fragment lacks the default greeting:\n%s", body)
	}
	if !regexp.MustCompile(`Postgres \d+`).MatchString(body) {
		t.Errorf("fragment does not show a value read from Postgres:\n%s", body)
	}
	if !strings.Contains(strings.Join(rec.Header().Values("Vary"), ","), "HX-Request") {
		t.Errorf("fragment response lacks Vary: HX-Request")
	}
}

func TestGreetingFragmentShowsStoredGreetingEscaped(t *testing.T) {
	app, h := newApp(t)
	const evil = `<script>alert("x")</script>`
	if _, err := app.Pool.Exec(context.Background(), `insert into greetings (body) values ($1)`, evil); err != nil {
		t.Fatal(err)
	}
	rec := do(h, "GET", "/fragments/greeting", map[string]string{"HX-Request": "true"})
	body := rec.Body.String()
	if strings.Contains(body, "<script>") {
		t.Fatalf("stored text was rendered as HTML:\n%s", body)
	}
	if !strings.Contains(body, "&lt;script&gt;") {
		t.Fatalf("stored greeting is missing from the fragment:\n%s", body)
	}
}

func TestGreetingFragmentOpenedDirectlyGoesHome(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/fragments/greeting", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("a browser opening the fragment URL got %d %q, want a redirect home", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSecurityHeadersAndCrossSiteCheck(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/", nil)
	csp := rec.Header().Get("Content-Security-Policy")
	nonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(csp)
	if nonce == nil {
		t.Fatalf("no nonce in the policy: %q", csp)
	}
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(rec.Body.String(), -1) {
		if !strings.Contains(tag, `nonce="`+nonce[1]+`"`) {
			t.Errorf("script tag lacks the policy's nonce: %s", tag)
		}
	}
	if rec.Header().Get("X-Content-Type-Options") != "nosniff" || rec.Header().Get("X-Frame-Options") != "DENY" {
		t.Errorf("security headers missing: %v", rec.Header())
	}
	// A state-changing request from another site is refused before routing.
	rec = do(h, "POST", "/", map[string]string{"Sec-Fetch-Site": "cross-site", "Origin": "https://evil.example"})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-site POST = %d, want 403", rec.Code)
	}
}

func TestHealthEndpoints(t *testing.T) {
	app, h := newApp(t)
	if rec := do(h, "GET", "/healthz", nil); rec.Code != 200 {
		t.Fatalf("/healthz = %d", rec.Code)
	}
	if rec := do(h, "GET", "/readyz", nil); rec.Code != 200 {
		t.Fatalf("/readyz = %d: %s", rec.Code, rec.Body.String())
	}
	app.Pool.Close()
	rec := do(h, "GET", "/readyz", nil)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "database") {
		t.Fatalf("/readyz with the database gone = %d %q", rec.Code, rec.Body.String())
	}
}

func TestStaticAssetsAndNotFound(t *testing.T) {
	app, h := newApp(t)
	rec := do(h, "GET", app.Assets.Path("vendor/htmx.min.js"), nil)
	if rec.Code != 200 || !strings.Contains(rec.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("htmx asset: %d %q", rec.Code, rec.Header().Get("Cache-Control"))
	}
	if rec := do(h, "GET", "/no-such-page", nil); rec.Code != 404 {
		t.Fatalf("unknown page = %d", rec.Code)
	}
	if rec := do(h, "GET", "/dev/reload", nil); rec.Code != 404 {
		t.Fatalf("/dev/reload = %d outside development", rec.Code)
	}
	if rec := do(h, "GET", "/", nil); rec.Header().Get("X-Request-ID") == "" {
		t.Error("responses carry no X-Request-ID")
	}
}

// The stylesheet is built by the dev runner and is not committed. A binary
// compiled without it (plain "go build" on a fresh clone) must refuse to
// start instead of serving an unstyled site.
func TestCheckAssetsRequiresTheStylesheet(t *testing.T) {
	without, err := web.NewAssets(ui.Assets)
	if err != nil {
		t.Fatal(err)
	}
	if err := site.CheckAssets(without); err == nil || !strings.Contains(err.Error(), "css/site.css") {
		t.Fatalf("err = %v, want an error naming css/site.css", err)
	}
	with, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	if err := site.CheckAssets(with); err != nil {
		t.Fatal(err)
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	app, _ := newApp(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := site.Seed(ctx, app.Pool); err != nil {
			t.Fatal(err)
		}
	}
	var n int
	if err := app.Pool.QueryRow(ctx, `select count(*) from greetings`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("greetings after seeding twice = %d, want 3", n)
	}
}
