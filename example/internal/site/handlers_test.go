package site_test

import (
	"bytes"
	"context"
	"encoding/json"
	"html"
	"image"
	"image/png"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/internal/site"
)

func newApp(t *testing.T) (*site.App, http.Handler) {
	t.Helper()
	return newAppWith(t, nil)
}

// newAppWith is newApp with a chance to change the parts first.
func newAppWith(t *testing.T, change func(*site.Parts)) (*site.App, http.Handler) {
	t.Helper()
	pool := keeltest.NewDB(t, site.Migrations()...)
	assets, err := web.NewAssets(append(site.KeelAssets(), fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})...)
	if err != nil {
		t.Fatal(err)
	}
	siteURL, err := url.Parse("http://127.0.0.1:8080")
	if err != nil {
		t.Fatal(err)
	}
	// Files are kept in a folder that goes away with the test.
	disk, err := storage.NewDisk(t.TempDir(), storage.DiskPath)
	if err != nil {
		t.Fatal(err)
	}
	parts := site.Parts{
		Pool:      pool,
		Redis:     keeltest.NewRedis(t),
		Assets:    assets,
		Site:      web.SiteConfig{URL: siteURL},
		Env:       config.Test,
		Log:       slog.New(slog.NewTextHandler(io.Discard, nil)),
		Sender:    discardMail{},
		Driver:    disk,
		Turnstile: cloudflare.TurnstileConfig{Disabled: true},
		Auth: auth.Options{
			Password:  auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
			SecretKey: auth.SecretKey(bytes.Repeat([]byte{9}, 32)),
		},
	}
	if change != nil {
		change(&parts)
	}
	// Background jobs are not started: a test runs them with app.Jobs.Drain.
	app, err := site.Build(parts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Files.Wait)
	return app, app.Routes()
}

// discardMail is a mail sender that sends nothing.
type discardMail struct{}

func (discardMail) Send(context.Context, mail.Message) error { return nil }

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
	scripts := 0
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(rec.Body.String(), -1) {
		// A JSON-LD block is data: the browser does not run it, so the
		// policy does not apply and it needs no nonce.
		if strings.Contains(tag, `type="application/ld+json"`) {
			if strings.Contains(tag, "src=") {
				t.Errorf("a data block loads a file: %s", tag)
			}
			continue
		}
		scripts++
		if !strings.Contains(tag, `nonce="`+nonce[1]+`"`) {
			t.Errorf("script tag lacks the policy's nonce: %s", tag)
		}
	}
	if scripts < 3 {
		t.Errorf("only %d scripts on the page; the check is not looking at them", scripts)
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

func TestMembersPageNeedsALogin(t *testing.T) {
	app, h := newApp(t)
	rec := do(h, "GET", "/members", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Fmembers" {
		t.Fatalf("logged out: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	ctx := context.Background()
	if _, err := app.Auth.CreateVerifiedUser(ctx, "member@example.com", "a long enough password", auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	res, err := app.Auth.Login(ctx, "member@example.com", "a long enough password", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	cookie := app.Auth.SessionCookieName() + "=" + res.SessionToken
	rec = do(h, "GET", "/members", map[string]string{"Cookie": cookie})
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "You are logged in as member@example.com.") {
		t.Fatalf("logged in: %d\n%s", rec.Code, rec.Body.String())
	}
	// The home page offers the right links for each kind of visitor.
	if body := do(h, "GET", "/", nil).Body.String(); !strings.Contains(body, `href="/signup"`) || strings.Contains(body, `href="/account"`) {
		t.Errorf("home page logged out:\n%s", body)
	}
	if body := do(h, "GET", "/", map[string]string{"Cookie": cookie}).Body.String(); !strings.Contains(body, `href="/account"`) || strings.Contains(body, `href="/signup"`) {
		t.Errorf("home page logged in:\n%s", body)
	}
	// Static files and health checks never consult the session store.
	app.Redis.Close()
	if rec := do(h, "GET", app.Assets.Path("vendor/htmx.min.js"), map[string]string{"Cookie": cookie}); rec.Code != 200 {
		t.Fatalf("a static file needed Redis: %d", rec.Code)
	}
	if rec := do(h, "GET", "/healthz", map[string]string{"Cookie": cookie}); rec.Code != 200 {
		t.Fatalf("the liveness check needed Redis: %d", rec.Code)
	}
	if rec := do(h, "GET", "/readyz", nil); rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), "redis") {
		t.Fatalf("readiness with Redis down: %d %q", rec.Code, rec.Body.String())
	}
}

func TestSeedIsIdempotent(t *testing.T) {
	app, _ := newApp(t)
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if err := site.Seed(ctx, app.Pool, app.Auth); err != nil {
			t.Fatal(err)
		}
	}
	// The seed's account can log in and is an admin.
	res, err := app.Auth.Login(ctx, site.DevEmail, site.DevPassword, auth.Meta{IP: "127.0.0.1"})
	if err != nil || res.User.Role != auth.RoleAdmin {
		t.Fatalf("the seeded account: %+v, %v", res.User, err)
	}
	var n int
	if err := app.Pool.QueryRow(ctx, `select count(*) from greetings`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 3 {
		t.Fatalf("greetings after seeding twice = %d, want 3", n)
	}
}

// Every page sits in the site's frame: a skip link, the navigation with the
// current page marked, the content and the footer.
func TestPagesSitInTheSiteFrame(t *testing.T) {
	_, h := newApp(t)
	for _, path := range []string{"/", "/about"} {
		body := do(h, "GET", path, nil).Body.String()
		for _, want := range []string{`<a href="#main"`, "<header", `<main id="main"`, "<footer", "<keel-theme", `<a href="/about"`, `<a href="/login"`} {
			if !strings.Contains(body, want) {
				t.Errorf("%s: missing %s", path, want)
			}
		}
		if !regexp.MustCompile(`<a href="` + path + `" aria-current="page"`).MatchString(body) {
			t.Errorf("%s: the current page is not marked in the navigation", path)
		}
		if regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=`).MatchString(body) {
			t.Errorf("%s has inline style or script", path)
		}
	}
}

// The about page is the sample content page: it carries everything a search
// engine or a link preview reads.
func TestAboutPageCarriesFullSEOTags(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/about?utm_source=newsletter", nil)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{
		"<title>About · Keel Starter</title>",
		`<meta name="description" content="`,
		// The canonical address has no tracking parameters.
		`<link rel="canonical" href="http://127.0.0.1:8080/about">`,
		`<meta property="og:type" content="article">`,
		`<meta property="og:url" content="http://127.0.0.1:8080/about">`,
		`<meta property="og:site_name" content="Keel Starter">`,
		`<meta property="og:locale" content="en_GB">`,
		`<meta property="article:published_time" content="`,
		`<meta name="twitter:card" content="summary">`,
		`<script type="application/ld+json">`,
		`"@type":"Article"`, `"@type":"BreadcrumbList"`,
		`aria-label="Breadcrumb"`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Count(body, "<title>") != 1 || strings.Count(body, `rel="canonical"`) != 1 {
		t.Error("a head tag is rendered twice")
	}
	home := do(h, "GET", "/", nil).Body.String()
	for _, want := range []string{`"@type":"WebSite"`, `"@type":"Organization"`, `<link rel="canonical" href="http://127.0.0.1:8080/">`} {
		if !strings.Contains(home, want) {
			t.Errorf("home page: missing %s", want)
		}
	}
}

func TestSitemapAndRobots(t *testing.T) {
	// A site that may be indexed lists its pages and names its sitemap.
	app, _ := newApp(t)
	h := app.Routes()
	rec := do(h, "GET", "/sitemap.xml", nil)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/xml") {
		t.Fatalf("sitemap: %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{"<loc>http://127.0.0.1:8080/</loc>", "<loc>http://127.0.0.1:8080/about</loc>"} {
		if !strings.Contains(rec.Body.String(), want) {
			t.Errorf("sitemap: missing %s\n%s", want, rec.Body.String())
		}
	}
	for _, private := range []string{"/account", "/members", "/login", "/kitchen-sink"} {
		if strings.Contains(rec.Body.String(), private+"<") {
			t.Errorf("the sitemap lists %s", private)
		}
	}
	rec = do(h, "GET", "/robots.txt", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Sitemap: http://127.0.0.1:8080/sitemap.xml") || strings.Contains(rec.Body.String(), "Disallow: /\n") {
		t.Fatalf("robots: %d\n%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(do(h, "GET", "/about", nil).Body.String(), "noindex") {
		t.Error("an indexable site marks a public page noindex")
	}

	// A staging copy (SITE_NOINDEX) keeps search engines out everywhere.
	app.SEO.NoIndex = true
	h = app.Routes()
	if body := do(h, "GET", "/robots.txt", nil).Body.String(); body != "User-agent: *\nDisallow: /\n" {
		t.Errorf("robots on a site that must not be indexed:\n%s", body)
	}
	if body := do(h, "GET", "/sitemap.xml", nil).Body.String(); strings.Contains(body, "<loc>") {
		t.Errorf("sitemap on a site that must not be indexed:\n%s", body)
	}
	for _, path := range []string{"/", "/about"} {
		if !strings.Contains(do(h, "GET", path, nil).Body.String(), `<meta name="robots" content="noindex">`) {
			t.Errorf("%s is indexable on a site that must not be indexed", path)
		}
	}
}

// Unknown addresses and wrong methods get the site's error page, and an htmx
// request gets a toast instead of a page.
func TestErrorsAreTheSitePages(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/no-such-page", nil)
	body := rec.Body.String()
	if rec.Code != 404 || !strings.Contains(body, "<!doctype html>") || !strings.Contains(body, "Page not found") || !strings.Contains(body, `content="noindex"`) {
		t.Fatalf("404: %d\n%.400s", rec.Code, body)
	}
	if !regexp.MustCompile(`href="/static/css/site\.[0-9a-f]{12}\.css"`).MatchString(body) {
		t.Error("the error page is not styled")
	}
	if rec := do(h, "DELETE", "/about", map[string]string{"Sec-Fetch-Site": "same-origin"}); rec.Code != 405 || !strings.Contains(rec.Body.String(), "<!doctype html>") {
		t.Errorf("405: %d", rec.Code)
	}
	rec = do(h, "GET", "/no-such-fragment", map[string]string{"HX-Request": "true"})
	if rec.Code != 404 || strings.Contains(rec.Body.String(), "<html") || !strings.Contains(rec.Header().Get("HX-Trigger"), "keel:toast") {
		t.Errorf("htmx 404: %d trigger %q", rec.Code, rec.Header().Get("HX-Trigger"))
	}
	// The error page's scripts carry the page's nonce, so they run under
	// the policy.
	rec = do(h, "GET", "/no-such-page", nil)
	nonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(rec.Header().Get("Content-Security-Policy"))
	if nonce == nil || strings.Count(rec.Body.String(), `nonce="`+nonce[1]+`"`) < 3 {
		t.Errorf("the error page's scripts do not carry the nonce")
	}
}

// The kitchen sink is a development page: a site that is not in development
// does not have it.
func TestNoKitchenSinkOutsideDevelopment(t *testing.T) {
	_, h := newApp(t)
	if rec := do(h, "GET", "/kitchen-sink", nil); rec.Code != 404 {
		t.Fatalf("/kitchen-sink = %d outside development", rec.Code)
	}
}

// login creates a member and returns the cookie header that logs them in.
func login(t *testing.T, app *site.App, email string) (cookie string, id int64) {
	t.Helper()
	ctx := context.Background()
	u, err := app.Auth.CreateVerifiedUser(ctx, email, "a long enough password", auth.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	res, err := app.Auth.Login(ctx, email, "a long enough password", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return app.Auth.SessionCookieName() + "=" + res.SessionToken, u.ID
}

// send makes a request with a body, as a page of the site itself would.
func send(h http.Handler, method, path, cookie, contentType string, body []byte) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, bytes.NewReader(body))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

// upload sends a whole file the way the dropzone does: start, one part
// through the signed link, complete. It returns the file's id.
func upload(t *testing.T, h http.Handler, cookie, kind, name string, data []byte) string {
	t.Helper()
	head := data
	if len(head) > storage.HeadSize {
		head = head[:storage.HeadSize]
	}
	begin, _ := json.Marshal(map[string]any{"kind": kind, "name": name, "size": len(data), "head": head, "resume": ""})
	rec := send(h, "POST", "/uploads", cookie, "application/json", begin)
	var up struct {
		ID    string `json:"id"`
		Parts int    `json:"parts"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &up) != nil || up.Parts != 1 {
		t.Fatalf("starting the upload: %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, "POST", "/uploads/"+up.ID+"/parts", cookie, "application/json", []byte(`{"numbers":[1]}`))
	var links struct {
		Links map[string]string `json:"links"`
	}
	if rec.Code != 200 || json.Unmarshal(rec.Body.Bytes(), &links) != nil {
		t.Fatalf("asking for a part link: %d %s", rec.Code, rec.Body.String())
	}
	// The link needs no login: it carries its own signature.
	if rec := send(h, "PUT", links.Links["1"], "", "", data); rec.Code != 200 {
		t.Fatalf("sending the part: %d %s", rec.Code, rec.Body.String())
	}
	rec = send(h, "POST", "/uploads/"+up.ID+"/complete", cookie, "", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"state":"ready"`) {
		t.Fatalf("completing: %d %s", rec.Code, rec.Body.String())
	}
	return up.ID
}

func testPNG(w, h int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range img.Pix {
		img.Pix[i] = 200
		if i%4 == 3 {
			img.Pix[i] = 255 // opaque
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	return buf.Bytes()
}

func TestFilesPage(t *testing.T) {
	app, h := newApp(t)
	if rec := do(h, "GET", "/files", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Ffiles" {
		t.Fatalf("logged out: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := send(h, "POST", "/uploads", "", "application/json", []byte(`{}`)); rec.Code != http.StatusUnauthorized {
		t.Fatalf("starting an upload logged out: %d", rec.Code)
	}
	cookie, _ := login(t, app, "files@example.com")
	rec := do(h, "GET", "/files", map[string]string{"Cookie": cookie})
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d", rec.Code)
	}
	for _, want := range []string{
		`<keel-upload`, `kind="avatar"`, `kind="file"`, `max-size="5242880"`, `max-size="2147483648"`,
		"No files yet", `hx-trigger="keel:uploaded from:body"`, `/static/js/upload.`,
		"JPEG, PNG, GIF, WebP, MP4, WebM, MOV or PDF, up to 2 GB each.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("the files page lacks %s", want)
		}
	}
	if n := strings.Count(body, "/static/js/upload."); n != 1 {
		t.Errorf("the upload script is loaded %d times", n)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, want := range []string{"img-src 'self' data: blob:", "media-src 'self' blob:", "connect-src 'self'"} {
		if !strings.Contains(csp, want) {
			t.Errorf("the policy lacks %q: %s", want, csp)
		}
	}
	if rec.Header().Get("Cache-Control") != "no-store" || !strings.Contains(body, `name="robots" content="noindex`) {
		t.Errorf("the files page may be cached or indexed: Cache-Control=%q", rec.Header().Get("Cache-Control"))
	}
}

func TestUploadListDownloadDelete(t *testing.T) {
	app, h := newApp(t)
	cookie, _ := login(t, app, "owner@example.com")
	other, _ := login(t, app, "other@example.com")

	data := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("keel "), 400)...)
	id := upload(t, h, cookie, site.KindFile, "Quarterly report.pdf", data)

	body := do(h, "GET", "/files", map[string]string{"Cookie": cookie}).Body.String()
	if !strings.Contains(body, "Quarterly report.pdf") || !strings.Contains(body, `href="/files/`+id+`/download"`) || strings.Contains(body, "No files yet") {
		t.Fatalf("the list does not show the file:\n%.3000s", body)
	}
	if strings.Contains(do(h, "GET", "/files", map[string]string{"Cookie": other}).Body.String(), "Quarterly report.pdf") {
		t.Fatal("another member sees the file")
	}

	// Downloading: a redirect to a signed link, for the owner only.
	rec := do(h, "GET", "/files/"+id+"/download", map[string]string{"Cookie": cookie})
	link := rec.Header().Get("Location")
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(link, storage.DiskPath+"/object?") {
		t.Fatalf("download: %d -> %q", rec.Code, link)
	}
	got := do(h, "GET", link, nil)
	if got.Code != 200 || !bytes.Equal(got.Body.Bytes(), data) {
		t.Fatalf("the signed link: %d, %d bytes", got.Code, got.Body.Len())
	}
	if cd := got.Header().Get("Content-Disposition"); !strings.Contains(cd, `attachment; filename="Quarterly report.pdf"`) {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if got.Header().Get("X-Content-Type-Options") != "nosniff" || !strings.HasPrefix(got.Header().Get("Content-Security-Policy"), "sandbox") {
		t.Errorf("a stored file is served without nosniff or the sandbox policy")
	}
	if tampered := do(h, "GET", strings.Replace(link, "sig=", "sig=0", 1), nil); tampered.Code != http.StatusForbidden {
		t.Errorf("a tampered link: %d", tampered.Code)
	}
	for name, path := range map[string]string{"download": "/files/" + id + "/download", "an id that does not exist": "/files/aaaaaaaaaaaaaaaaaaaaaaaaaa/download"} {
		if rec := do(h, "GET", path, map[string]string{"Cookie": other}); rec.Code != http.StatusNotFound {
			t.Errorf("another member, %s: %d", name, rec.Code)
		}
	}
	if rec := send(h, "POST", "/files/"+id+"/delete", other, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("another member deleting: %d", rec.Code)
	}
	if rec := send(h, "GET", "/uploads/"+id, other, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("another member asking about the upload: %d", rec.Code)
	}

	// Deleting.
	rec = send(h, "POST", "/files/"+id+"/delete", cookie, "", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/files" {
		t.Fatalf("delete: %d -> %q", rec.Code, rec.Header().Get("Location"))
	}
	if body := do(h, "GET", "/files", map[string]string{"Cookie": cookie}).Body.String(); !strings.Contains(body, "No files yet") {
		t.Error("the file is still listed after deleting")
	}
	if got := do(h, "GET", link, nil); got.Code == 200 {
		t.Error("the signed link still works after the file was deleted")
	}
	if rec := do(h, "GET", "/files/"+id+"/download", map[string]string{"Cookie": cookie}); rec.Code != http.StatusNotFound {
		t.Errorf("downloading a deleted file: %d", rec.Code)
	}

	// A page dressed up as a PDF is refused before anything is stored.
	evil, _ := json.Marshal(map[string]any{"kind": site.KindFile, "name": "x.pdf", "size": 40, "head": []byte("<html><script>alert(1)</script></html>  ")})
	if rec := send(h, "POST", "/uploads", cookie, "application/json", evil); rec.Code != http.StatusUnprocessableEntity {
		t.Errorf("an HTML file named .pdf: %d %s", rec.Code, rec.Body.String())
	}
	// A request from another site cannot start an upload.
	req := httptest.NewRequest("POST", "/uploads", strings.NewReader(`{}`))
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	cross := httptest.NewRecorder()
	h.ServeHTTP(cross, req)
	if cross.Code != http.StatusForbidden {
		t.Errorf("a cross-site upload request: %d", cross.Code)
	}
}

func TestProfilePictureIsResizedAndReplaced(t *testing.T) {
	app, h := newApp(t)
	cookie, owner := login(t, app, "avatar@example.com")
	ctx := context.Background()

	first := upload(t, h, cookie, site.KindAvatar, "me.png", testPNG(300, 200))
	body := do(h, "GET", "/files", map[string]string{"Cookie": cookie}).Body.String()
	m := regexp.MustCompile(`<img src="([^"]+)" alt="Your profile picture"`).FindStringSubmatch(body)
	if m == nil {
		t.Fatalf("the page does not show the profile picture:\n%.2000s", body)
	}
	pic := do(h, "GET", html.UnescapeString(m[1]), nil)
	cfg, format, err := image.DecodeConfig(bytes.NewReader(pic.Body.Bytes()))
	if pic.Code != 200 || err != nil || cfg.Width != 256 || cfg.Height != 256 || format != "jpeg" {
		t.Fatalf("the shown picture: status %d, %dx%d %s, %v", pic.Code, cfg.Width, cfg.Height, format, err)
	}
	f, err := app.Files.File(ctx, first)
	if err != nil || f.OriginalKept || len(f.Variants) != 2 {
		t.Fatalf("the stored avatar: %+v, %v", f, err)
	}

	// A new picture replaces the old one.
	second := upload(t, h, cookie, site.KindAvatar, "me2.png", testPNG(120, 120))
	list, err := app.Files.FilesOf(ctx, owner, site.KindAvatar, 10, 0)
	if err != nil || len(list) != 1 || list[0].ID != second {
		t.Fatalf("avatars after replacing: %+v, %v", list, err)
	}
	// The avatar is not in the files list, and cannot be fetched or deleted
	// through the files routes.
	if rec := do(h, "GET", "/files/"+second+"/download", map[string]string{"Cookie": cookie}); rec.Code != http.StatusNotFound {
		t.Errorf("downloading an avatar through the files route: %d", rec.Code)
	}
}

// recordMail is a mail sender that notes who each message was for.
type recordMail struct{ to *[]string }

func (r recordMail) Send(_ context.Context, m mail.Message) error {
	*r.to = append(*r.to, m.To)
	return nil
}
