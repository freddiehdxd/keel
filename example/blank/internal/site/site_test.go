package site

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/web"
)

// newApp builds the site on a real Postgres and Redis, with stand-ins for
// everything outside: mail goes nowhere. The tests are skipped when
// KEEL_TEST_DATABASE_URL and KEEL_TEST_REDIS_URL are not set.
func newApp(t *testing.T) (*App, http.Handler) {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations()...)
	assets, err := web.NewAssets(append(KeelAssets(), fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})...)
	if err != nil {
		t.Fatal(err)
	}
	siteURL, err := url.Parse("http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	// keel:uploads begin
	// Files go to a folder that is removed with the test.
	disk, err := storage.NewDisk(t.TempDir(), storage.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	// keel:uploads end
	// Background jobs are not started: a test runs them with app.Jobs.Drain.
	app, err := Build(Parts{
		Pool:      pool,
		Redis:     keeltest.NewRedis(t),
		Assets:    assets,
		Site:      web.SiteConfig{URL: siteURL},
		Env:       config.Test,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sender:    discardMail{},
		Driver:    disk, // keel:uploads
		Turnstile: cloudflare.TurnstileConfig{Disabled: true},
		Auth: auth.Options{
			Password:  auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
			SecretKey: auth.SecretKey(bytes.Repeat([]byte{9}, 32)),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Files.Wait) // keel:uploads
	return app, app.Routes()
}

// discardMail is a mail sender that sends nothing.
type discardMail struct{}

func (discardMail) Send(context.Context, mail.Message) error { return nil }

// get makes a request the way a browser's address bar would, with the
// cookie header given, or none.
func get(h http.Handler, path, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// login creates an account with the role and returns the cookie header
// that logs it in.
func login(t *testing.T, app *App, email string, role auth.Role) string {
	t.Helper()
	ctx := context.Background()
	if _, err := app.Auth.CreateVerifiedUser(ctx, email, "a long enough password", role); err != nil {
		t.Fatal(err)
	}
	res, err := app.Auth.Login(ctx, email, "a long enough password", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return app.Auth.SessionCookieName() + "=" + res.SessionToken
}

func TestHomePageSitsInTheSiteFrame(t *testing.T) {
	_, h := newApp(t)
	rec := get(h, "/", "")
	if rec.Code != 200 {
		t.Fatalf("/ = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		"<title>" + Name + "</title>",
		"Your site starts here",
		`href="/login"`, `href="/signup"`,
		`href="/terms"`, `href="/privacy"`,
		`aria-current="page"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the home page lacks %q", want)
		}
	}
	// keel:payments begin
	// Nothing is on sale, so nothing points at the billing page.
	if strings.Contains(body, `href="/billing"`) {
		t.Error("the home page links to billing although the site sells nothing")
	}
	// keel:payments end
	if rec.Header().Get("Content-Security-Policy") == "" {
		t.Error("the home page has no content security policy")
	}
}

func TestTheStandardScreensAreConnected(t *testing.T) {
	app, h := newApp(t)
	public := []string{
		"/login", "/signup", "/terms", "/privacy", "/healthz", "/readyz", "/robots.txt", "/sitemap.xml",
		"/refunds", // keel:payments
	}
	for _, path := range public {
		if rec := get(h, path, ""); rec.Code != 200 {
			t.Errorf("%s = %d", path, rec.Code)
		}
	}
	// The account pages need a login, and work with one.
	private := []string{
		"/account",
		"/account/tokens", // keel:api
		"/billing",        // keel:payments
	}
	for _, path := range private {
		if rec := get(h, path, ""); rec.Code != 303 || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
			t.Errorf("%s without a login = %d to %q", path, rec.Code, rec.Header().Get("Location"))
		}
	}
	member := login(t, app, "member@example.com", auth.RoleUser)
	for _, path := range private {
		if rec := get(h, path, member); rec.Code != 200 {
			t.Errorf("%s for a member = %d", path, rec.Code)
		}
	}
	if body := get(h, "/", member).Body.String(); !strings.Contains(body, "member@example.com") || !strings.Contains(body, `href="/account"`) {
		t.Error("the navigation does not show the member's menu")
	}
}

// keel:api begin

func TestTheAPIWantsAToken(t *testing.T) {
	_, h := newApp(t)
	rec := get(h, "/api/v1/me", "")
	if rec.Code != 401 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Errorf("/api/v1/me without a token = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

// keel:api end

// keel:admin begin

func TestTheAdminPanelIsForAdmins(t *testing.T) {
	app, h := newApp(t)
	if rec := get(h, "/admin", ""); rec.Code == 200 {
		t.Fatal("the admin panel opened without a login")
	}
	member := login(t, app, "member@example.com", auth.RoleUser)
	if rec := get(h, "/admin", member); rec.Code == 200 {
		t.Fatal("the admin panel opened for a member")
	}
	if strings.Contains(get(h, "/", member).Body.String(), `href="/admin"`) {
		t.Error("a member is shown the link to the admin panel")
	}
	admin := login(t, app, "admin@example.com", auth.RoleAdmin)
	if !strings.Contains(get(h, "/", admin).Body.String(), `href="/admin"`) {
		t.Error("an admin is not shown the link to the admin panel")
	}
}

// keel:admin end

// keel:cookies begin

func TestTheCookieBannerIsOnTheSitesPages(t *testing.T) {
	_, h := newApp(t)
	for _, path := range []string{"/", "/terms", "/privacy"} {
		if body := get(h, path, "").Body.String(); !strings.Contains(body, "keel-consent") {
			t.Errorf("%s has no cookie banner", path)
		}
	}
}

// keel:cookies end

// The blank starter has one page of its own. None of the demo site's pages
// may find their way back into it.
func TestThereAreNoDemoPages(t *testing.T) {
	app, h := newApp(t)
	member := login(t, app, "member@example.com", auth.RoleUser)
	for _, path := range []string{"/about", "/pricing", "/members", "/projects", "/activity", "/files", "/videos", "/fragments/greeting"} {
		if rec := get(h, path, member); rec.Code != 404 {
			t.Errorf("%s = %d, want 404", path, rec.Code)
		}
	}
	// keel:payments begin
	if len(Plans()) != 0 {
		t.Error("the blank starter sells something")
	}
	// keel:payments end
	// The home page, the terms and the privacy policy.
	pages := 3
	pages++ // keel:payments
	sitemap := get(h, "/sitemap.xml", "").Body.String()
	if n := strings.Count(sitemap, "<loc>"); n != pages {
		t.Errorf("the sitemap lists %d pages, want %d:\n%s", n, pages, sitemap)
	}
}

func TestNoDevelopmentPagesOutsideDevelopment(t *testing.T) {
	_, h := newApp(t)
	for _, path := range []string{"/kitchen-sink", "/dev/mail"} {
		if rec := get(h, path, ""); rec.Code != 404 {
			t.Errorf("%s = %d outside development", path, rec.Code)
		}
	}
	if strings.Contains(get(h, "/", "").Body.String(), "/kitchen-sink") {
		t.Error("the home page links to the kitchen sink outside development")
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	app, _ := newApp(t)
	ctx := context.Background()
	for range 2 {
		if err := Seed(ctx, app.Pool, app.Auth); err != nil {
			t.Fatal(err)
		}
	}
	// The seed's account can log in and is an admin.
	res, err := app.Auth.Login(ctx, DevEmail, DevPassword, auth.Meta{IP: "127.0.0.1"})
	if err != nil || res.User.Role != auth.RoleAdmin {
		t.Fatalf("the seeded account: %+v, %v", res.User, err)
	}
}

func TestMigrationSourcesAreNamedOnce(t *testing.T) {
	seen := map[string]bool{}
	for _, src := range Migrations() {
		if seen[src.Name] {
			t.Errorf("the migration source %q is listed twice", src.Name)
		}
		seen[src.Name] = true
	}
	if !seen["site"] {
		t.Error("the site's own migrations are not listed")
	}
}
