package site_test

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/ops"

	"github.com/freddiehdxd/keel-starter/internal/site"
)

func TestBackupChecksWaitForTheFirstNightlyBackup(t *testing.T) {
	app, _ := newAppWith(t, func(p *site.Parts) {
		p.DatabaseURL = config.Secret(keeltest.DatabaseURL(t, p.Pool))
		p.Backups = &ops.BackupConfig{
			Endpoint: "https://test.r2.cloudflarestorage.com", Bucket: "backups",
			AccessKeyID: "test", SecretAccessKey: "test", PgRestorePath: t.TempDir() + "/missing",
		}
	})
	// Register the real schedules without letting any worker consume them.
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		app.Jobs.Run(ctx, nil)
	}()
	defer func() { cancel(); <-stopped }()
	for {
		var count, deferred int
		err := app.Pool.QueryRow(ctx, `select count(*), count(*) filter (
			where last_run_at is null and next_run_at > now() + interval '25 hours')
			from keel.job_schedules where name in ('restore-check', 'backup-age')`).Scan(&count, &deferred)
		if err != nil {
			t.Fatal(err)
		}
		if count == 2 {
			if deferred != 2 {
				t.Fatal("backup checks ran before the first nightly backup could finish")
			}
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-stopped

	run := func(want jobs.Status) {
		t.Helper()
		id, err := app.Jobs.Enqueue(t.Context(), "ops.restore-check", nil)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := app.Jobs.Drain(t.Context()); err != nil {
			t.Fatal(err)
		}
		j, err := app.Jobs.Get(t.Context(), id)
		if err != nil || j.Status != want {
			t.Fatalf("expected %s, got %+v, err %v", want, j, err)
		}
	}
	run(jobs.Done) // No backup yet, so don't invoke the missing pg_restore.
	if _, err := app.Pool.Exec(t.Context(), `insert into keel.backups
		(key, started_at, finished_at, status) values ('sample', now(), now(), 'ok')`); err != nil {
		t.Fatal(err)
	}
	run(jobs.Failed) // A real restore error must still fail the job.
}

// adminLogin creates an admin and returns the cookie of a session that
// passed two-step login, which is what the admin panel asks for.
func adminLogin(t *testing.T, app *site.App, email string) string {
	t.Helper()
	ctx := context.Background()
	if _, err := app.Auth.CreateVerifiedUser(ctx, email, "a long enough password", auth.RoleAdmin); err != nil {
		t.Fatal(err)
	}
	res, err := app.Auth.Login(ctx, email, "a long enough password", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	setup, err := app.Auth.SetUpTwoFactor(ctx, res.SessionToken, auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	code, err := auth.TOTPCode(setup.Secret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	token, _, err := app.Auth.ConfirmTwoFactor(ctx, res.SessionToken, code, auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	return app.Auth.SessionCookieName() + "=" + token
}

func form(h http.Handler, path, cookie, body string) *httptest.ResponseRecorder {
	return send(h, "POST", path, cookie, "application/x-www-form-urlencoded", []byte(body))
}

func TestTheAdminPanelIsMountedAndProtected(t *testing.T) {
	app, h := newApp(t)
	member, memberID := login(t, app, "member@example.com")

	// A member is told there is nothing there.
	if rec := send(h, "GET", "/admin", member, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("a member opening the panel: status %d", rec.Code)
	}
	// An admin who logged in with a password alone is sent to set up
	// two-step login.
	ctx := context.Background()
	app.Auth.CreateVerifiedUser(ctx, "plain-admin@example.com", "a long enough password", auth.RoleAdmin)
	res, _ := app.Auth.Login(ctx, "plain-admin@example.com", "a long enough password", auth.Meta{IP: "127.0.0.1"})
	plain := app.Auth.SessionCookieName() + "=" + res.SessionToken
	if rec := send(h, "GET", "/admin", plain, "", nil); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/two-factor" {
		t.Errorf("an admin without two-step login: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}

	boss := adminLogin(t, app, "boss@example.com")
	rec := send(h, "GET", "/admin", boss, "", nil)
	body := rec.Body.String()
	for _, want := range []string{"Dashboard", "Accounts", `href="/admin/users"`, `href="/admin/videos"`, `href="/admin/jobs"`, `href="/admin/uploads"`, `href="/admin/settings"`} {
		if rec.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("the dashboard (status %d) lacks %q", rec.Code, want)
		}
	}

	// The site's own section lists a member's video and can queue it again.
	video := append([]byte("\x00\x00\x00\x20ftypisom\x00\x00\x02\x00isomiso2avc1mp41"), bytes.Repeat([]byte{0}, 4000)...)
	id := upload(t, h, member, site.KindVideo, "holiday.mp4", video)
	if body := send(h, "GET", "/admin/videos", boss, "", nil).Body.String(); !strings.Contains(body, "holiday") || !strings.Contains(body, "member@example.com") {
		t.Error("the videos section does not list the video with its owner")
	}
	if rec := form(h, "/admin/videos/"+id+"/actions/process-again", boss, ""); rec.Code != http.StatusSeeOther {
		t.Errorf("process again: status %d", rec.Code)
	}
	var audited int
	app.Pool.QueryRow(ctx, `select count(*) from keel.admin_audit where section = 'videos' and action = 'action:process-again' and target = $1 and ok`, id).Scan(&audited)
	if audited != 1 {
		t.Errorf("%d audit lines for the action; want 1", audited)
	}

	// Settings: the site's name changes without a deploy.
	form(h, "/admin/settings", boss, "site.name=Harbor+Lights")
	time.Sleep(10 * time.Millisecond)
	if body := send(h, "GET", "/", "", "", nil).Body.String(); !strings.Contains(body, ">Harbor Lights<") {
		t.Error("the new site name is not shown")
	}

	// Maintenance mode: visitors and members see "back soon"; logging in
	// and the panel stay up; an admin sees the site.
	form(h, "/admin/settings", boss, "site.name=Harbor+Lights&maintenance=true")
	if rec := send(h, "GET", "/", member, "", nil); rec.Code != http.StatusServiceUnavailable || rec.Header().Get("Retry-After") == "" {
		t.Errorf("a member during maintenance: status %d", rec.Code)
	}
	for _, path := range []string{"/login", "/healthz", app.Assets.Path("vendor/htmx.min.js")} {
		if rec := send(h, "GET", path, "", "", nil); rec.Code != 200 {
			t.Errorf("%s during maintenance: status %d", path, rec.Code)
		}
	}
	if rec := send(h, "GET", "/", boss, "", nil); rec.Code != 200 {
		t.Errorf("an admin during maintenance: status %d", rec.Code)
	}
	if rec := send(h, "GET", "/admin/settings", boss, "", nil); rec.Code != 200 {
		t.Errorf("the panel during maintenance: status %d", rec.Code)
	}
	form(h, "/admin/settings", boss, "site.name=Harbor+Lights")

	// Using the site as a member: the bar shows, and no access token can
	// be made on the member's behalf.
	rec = form(h, "/admin/users/"+itoa(memberID)+"/actions/act-as", boss, "input-act-as=Ticket+7")
	cookies := boss
	for _, c := range rec.Result().Cookies() {
		if c.Name == app.Auth.SessionCookieName() {
			cookies = c.Name + "=" + c.Value
		}
	}
	if body := send(h, "GET", "/", cookies, "", nil).Body.String(); !strings.Contains(body, "You are using the site as") || !strings.Contains(body, "Ticket 7") {
		t.Error("the acting bar is not shown on the site's pages")
	}
	if rec := send(h, "GET", "/account/tokens", cookies, "", nil); rec.Code != http.StatusForbidden {
		t.Errorf("the token page while acting: status %d", rec.Code)
	}
	if rec := send(h, "GET", "/admin", cookies, "", nil); rec.Code != http.StatusNotFound {
		t.Errorf("the panel while acting: status %d", rec.Code)
	}
}

func itoa(n int64) string {
	b := []byte{}
	for n > 0 {
		b = append([]byte{byte('0' + n%10)}, b...)
		n /= 10
	}
	return string(b)
}

func TestTheSiteInSpanish(t *testing.T) {
	_, h := newApp(t)
	rec := do(h, "GET", "/es/", nil)
	body := rec.Body.String()
	for _, want := range []string{`<html lang="es"`, "Sin Node", ">Inicio<", `href="/es/about"`, `href="/es/login"`,
		`hreflang="es"`, `hreflang="en"`, `hreflang="x-default"`, `rel="canonical" href="http://127.0.0.1:8080/es/"`} {
		if rec.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("the Spanish home page (status %d) lacks %q", rec.Code, want)
		}
	}
	// English has no prefix; /en/... is the same page at another address.
	if rec := do(h, "GET", "/en/about", nil); rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != "/about" {
		t.Errorf("/en/about: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	english := do(h, "GET", "/", nil).Body.String()
	if !strings.Contains(english, `<html lang="en"`) || !strings.Contains(english, "No Node") || strings.Contains(english, `href="/es/about"`) {
		t.Error("the English home page is not in English")
	}
	// Keel's own screens follow: the log-in page in Spanish.
	if body := do(h, "GET", "/es/login", nil).Body.String(); !strings.Contains(body, "Iniciar sesión") {
		t.Error("the log-in page under /es/ is not in Spanish")
	}
	// The admin panel and the API have no language versions.
	if rec := do(h, "GET", "/es/api/v1/me", nil); rec.Code == 200 {
		t.Error("the API answers under a language prefix")
	}
	// The sitemap lists both languages.
	if body := do(h, "GET", "/sitemap.xml", nil).Body.String(); !strings.Contains(body, "/es/about") || !strings.Contains(body, "/about") {
		t.Errorf("the sitemap does not list both languages:\n%s", body)
	}
}

func TestLegalPagesAndTheCookieBanner(t *testing.T) {
	app, h := newApp(t)
	for path, want := range map[string]string{"/terms": "Terms of service", "/privacy": "Privacy policy", "/refunds": "Refund policy"} {
		rec := do(h, "GET", path, nil)
		if rec.Code != 200 || !strings.Contains(rec.Body.String(), want) || !strings.Contains(rec.Body.String(), "Last updated") {
			t.Errorf("%s: status %d", path, rec.Code)
		}
	}
	body := do(h, "GET", "/", nil).Body.String()
	for _, want := range []string{"<keel-consent", app.Assets.Path("js/consent.js"), `href="/privacy"`, `href="/terms"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the home page lacks %q", want)
		}
	}
	if rec := do(h, "GET", app.Assets.Path("js/consent.js"), nil); rec.Code != 200 {
		t.Errorf("the banner's script: status %d", rec.Code)
	}
}

func TestTheJSONAPI(t *testing.T) {
	app, h := newApp(t)
	cookie, id := login(t, app, "dev@example.com")
	ctx := context.Background()
	read, _, err := app.Tokens.Create(ctx, id, "reader", []string{site.ScopeFilesRead}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	bearer := func(token string) map[string]string { return map[string]string{"Authorization": "Bearer " + token} }

	rec := do(h, "GET", "/api/v1/me", bearer(read.Reveal()))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"email":"dev@example.com"`) || !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/json") {
		t.Fatalf("/api/v1/me: status %d %s", rec.Code, rec.Body.String())
	}
	// No token, a wrong token and a browser session all get the same 401,
	// as JSON.
	for name, headers := range map[string]map[string]string{"none": nil, "wrong": bearer("kpat_nope"), "cookie": {"Cookie": cookie}} {
		rec := do(h, "GET", "/api/v1/me", headers)
		if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), `"error"`) {
			t.Errorf("%s: status %d %s", name, rec.Code, rec.Body.String())
		}
	}
	// The same files the files page lists.
	upload(t, h, cookie, site.KindFile, "notes.png", testPNG(8, 8))
	rec = do(h, "GET", "/api/v1/files", bearer(read.Reveal()))
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), `"name":"notes.png"`) {
		t.Errorf("/api/v1/files: status %d %s", rec.Code, rec.Body.String())
	}
	// A token without the scope cannot start an upload.
	req := httptest.NewRequest("POST", "/api/v1/uploads", strings.NewReader(`{}`))
	req.Header.Set("Authorization", "Bearer "+read.Reveal())
	req.Header.Set("Content-Type", "application/json")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusForbidden {
		t.Errorf("an upload with a read-only token: status %d %s", out.Code, out.Body.String())
	}
	// An address that does not exist is answered as JSON too.
	if rec := do(h, "GET", "/api/v1/nothing", bearer(read.Reveal())); rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), `"error"`) {
		t.Errorf("an unknown API address: status %d %s", rec.Code, rec.Body.String())
	}
	// The page where tokens are managed.
	if rec := send(h, "GET", "/account/tokens", cookie, "", nil); rec.Code != 200 || !strings.Contains(rec.Body.String(), "reader") {
		t.Errorf("the token page: status %d", rec.Code)
	}
}

func TestMetricsAreForThisMachineOnly(t *testing.T) {
	_, h := newApp(t)
	do(h, "GET", "/", nil)
	// From elsewhere, with no token set, there is nothing there.
	if rec := do(h, "GET", "/metrics", nil); rec.Code != http.StatusNotFound {
		t.Errorf("/metrics from another machine: status %d", rec.Code)
	}
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	body := rec.Body.String()
	for _, want := range []string{"keel_http_requests_total", "keel_db_pool_connections", `keel_jobs_waiting{queue="mail"}`} {
		if rec.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("/metrics from this machine (status %d) lacks %q", rec.Code, want)
		}
	}
	// Routes are named by their pattern, never by the address asked for.
	do(h, "GET", "/files/some-secret-id/download", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "some-secret-id") {
		t.Error("a visitor's address is in the metrics")
	}
}

// authMeta is what tests say about the request behind an account action.
var authMeta = auth.Meta{IP: "127.0.0.1"}

func TestMaintenanceModeCoversTheAPI(t *testing.T) {
	app, h := newApp(t)
	_, id := login(t, app, "dev@example.com")
	ctx := context.Background()
	token, _, err := app.Tokens.Create(ctx, id, "reader", []string{site.ScopeFilesRead}, time.Time{})
	if err != nil {
		t.Fatal(err)
	}
	headers := map[string]string{"Authorization": "Bearer " + token.Reveal()}
	if rec := do(h, "GET", "/api/v1/me", headers); rec.Code != 200 {
		t.Fatalf("before maintenance: status %d", rec.Code)
	}
	if err := app.Settings.SetBool(ctx, "maintenance", true, 0); err != nil {
		t.Fatal(err)
	}
	rec := do(h, "GET", "/api/v1/me", headers)
	if rec.Code != http.StatusServiceUnavailable || !strings.Contains(rec.Body.String(), `"error"`) || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("the API during maintenance: status %d %s", rec.Code, rec.Body.String())
	}
}
