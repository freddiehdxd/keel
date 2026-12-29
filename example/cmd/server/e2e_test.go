package main_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/devkit"
	"github.com/freddiehdxd/keel/keeltest"
)

// These tests build the real server binary and run it as a separate process,
// the way it runs in production.

// buildCSS builds the site's stylesheet the way the build command does, so
// the binary under test embeds it.
func buildCSS(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	siteDir, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	keel, err := devkit.ModuleDir(ctx, siteDir, devkit.KeelModule)
	if err != nil {
		t.Fatal(err)
	}
	if err := devkit.WriteKeelCSS(siteDir, keel); err != nil {
		t.Fatal(err)
	}
	if err := devkit.BuildCSS(ctx, siteDir, "assets/css/site.css", "assets/static/css/site.css", true); err != nil {
		t.Fatal(err)
	}
}

// buildServer compiles the server into a temp folder. tags is "" for a
// production build or "keeldev" for a development build.
func buildServer(t *testing.T, tags string) string {
	t.Helper()
	buildCSS(t)
	name := "server"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	// "-tags=" with nothing after it is how the build command makes sure no
	// tag from the developer's Go settings gets in.
	cmd := exec.Command("go", "build", "-tags="+tags, "-o", bin, ".")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	return bin
}

// baseEnv is a clean environment: nothing from the developer's shell or .env
// leaks into the server under test.
func baseEnv(extra ...string) []string {
	env := []string{}
	for _, kv := range os.Environ() {
		key, _, _ := strings.Cut(kv, "=")
		switch strings.ToUpper(key) {
		case "KEEL_ENV", "PORT", "DATABASE_URL", "DATABASE_MAX_CONNS", "SHUTDOWN_TIMEOUT", "KEEL_RELOAD_FILE", "SITE_URL",
			"REDIS_URL", "REDIS_KEY_PREFIX", "MAIL_FROM", "SMTP_HOST", "SMTP_PORT", "SMTP_USERNAME", "SMTP_PASSWORD",
			"TURNSTILE_SITE_KEY", "TURNSTILE_SECRET_KEY", "TURNSTILE_DISABLED", "GOOGLE_CLIENT_ID", "GOOGLE_CLIENT_SECRET",
			"STORAGE_DRIVER", "STORAGE_DIR", "R2_ENDPOINT", "R2_ACCESS_KEY_ID", "R2_SECRET_ACCESS_KEY", "R2_BUCKET",
			"R2_PUBLIC_BUCKET", "R2_PUBLIC_URL", "AUTH_SECRET_KEY", "ALERT_EMAIL", "ALERT_WEBHOOK_URL", "ALERT_WEBHOOK_SECRET",
			"METRICS_TOKEN", "BACKUP_R2_BUCKET", "BACKUP_R2_ENDPOINT", "BACKUP_R2_ACCESS_KEY_ID", "BACKUP_R2_SECRET_ACCESS_KEY",
			"BACKUP_KEEP_DAILY", "BACKUP_KEEP_WEEKLY", "BACKUP_RESTORE_DATABASE_URL", "PG_DUMP_PATH", "PG_RESTORE_PATH",
			"FFMPEG_PATH", "FFPROBE_PATH", "STRIPE_SECRET_KEY", "STRIPE_WEBHOOK_SECRET":
			continue
		}
		env = append(env, kv)
	}
	if len(extra) == 1 && extra[0] == bare {
		return env
	}
	// Placeholders that satisfy the settings check. Tests that serve replace
	// them with real services through services().
	env = append(env,
		"SITE_URL=http://127.0.0.1:1",
		"REDIS_URL=redis://127.0.0.1:1/0",
		"REDIS_KEY_PREFIX=placeholder",
		"MAIL_FROM=Test Site <no-reply@example.com>",
		"SMTP_HOST=127.0.0.1",
		"SMTP_PORT=1",
		"TURNSTILE_DISABLED=true",
		// Storage settings that satisfy the check. Nothing contacts R2
		// unless a file is uploaded or removed.
		"R2_ENDPOINT=https://placeholder.r2.cloudflarestorage.com",
		"R2_ACCESS_KEY_ID=placeholder",
		"R2_SECRET_ACCESS_KEY=placeholder-secret",
		"R2_BUCKET=placeholder",
		// A key made for this test; it protects nothing.
		"AUTH_SECRET_KEY=ZTJlLXRlc3Qta2V5LW5vdC1hLXNlY3JldC0xMjM0NTY=",
	)
	return append(env, extra...)
}

// bare asks baseEnv for an environment with none of the site's settings.
const bare = "\x00bare"

// services returns the settings for a real Redis (under this test's own key
// prefix) and a fake mail server, to append to baseEnv.
func services(t *testing.T) ([]string, *keeltest.SMTPServer) {
	t.Helper()
	redis := keeltest.NewRedis(t)
	smtp := keeltest.NewSMTPServer(t)
	return []string{
		"REDIS_URL=" + keeltest.RedisURL(t),
		"REDIS_KEY_PREFIX=" + redis.Prefix(),
		"SMTP_HOST=" + smtp.Host(),
		fmt.Sprintf("SMTP_PORT=%d", smtp.Port()),
	}, smtp
}

// runServer runs the binary to completion and returns its output and exit code.
func runServer(t *testing.T, bin string, env []string, args ...string) (string, int) {
	t.Helper()
	return runServerIn(t, "", bin, env, args...)
}

// runServerIn is runServer with a working folder. A development build reads
// the site's static files from disk, relative to the site's folder.
func runServerIn(t *testing.T, dir, bin string, env []string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	done := make(chan error, 1)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return out.String(), exit.ExitCode()
		}
		if err != nil {
			t.Fatal(err)
		}
		return out.String(), 0
	case <-time.After(30 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatalf("%v did not exit; output so far:\n%s", args, out.String())
		return "", -1
	}
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

// startServer starts the binary serving and waits until it answers.
func startServer(t *testing.T, bin string, env []string) (baseURL string, output *bytes.Buffer) {
	t.Helper()
	port := freePort(t)
	cmd := exec.Command(bin)
	cmd.Env = append(env, fmt.Sprintf("PORT=%d", port), fmt.Sprintf("SITE_URL=http://127.0.0.1:%d", port))
	output = &bytes.Buffer{}
	cmd.Stdout, cmd.Stderr = output, output
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})
	baseURL = fmt.Sprintf("http://127.0.0.1:%d", port)
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get(baseURL + "/healthz")
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode == 200 {
				return baseURL, output
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("server did not start:\n%s", output.String())
	return "", nil
}

func fetch(t *testing.T, url string) (int, string, http.Header) {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, string(body), resp.Header
}

func TestProductionBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	pool := keeltest.NewDB(t)
	dbURL := keeltest.DatabaseURL(t, pool)
	bin := buildServer(t, "")
	// KEEL_ENV is deliberately not set: an unset mode must mean production.
	svc, _ := services(t)
	env := append(baseEnv("DATABASE_URL="+dbURL), svc...)

	t.Run("refuses to serve before migrating", func(t *testing.T) {
		out, code := runServer(t, bin, append(env, fmt.Sprintf("PORT=%d", freePort(t))))
		if code == 0 || !strings.Contains(out, "0001_greetings.sql") || !strings.Contains(out, "keel/auth/0001_auth.sql") {
			t.Fatalf("exit %d, output:\n%s", code, out)
		}
	})

	t.Run("migrate is safe to run twice", func(t *testing.T) {
		out, code := runServer(t, bin, env, "migrate")
		if code != 0 || !strings.Contains(out, "0001_greetings.sql") {
			t.Fatalf("first migrate: exit %d\n%s", code, out)
		}
		out, code = runServer(t, bin, env, "migrate")
		if code != 0 || !strings.Contains(out, "up to date") {
			t.Fatalf("second migrate: exit %d\n%s", code, out)
		}
	})

	t.Run("has no seed command", func(t *testing.T) {
		out, code := runServer(t, bin, env, "seed")
		if code == 0 {
			t.Fatalf("a production binary ran seed:\n%s", out)
		}
	})

	t.Run("serves the site with no dev routes", func(t *testing.T) {
		base, output := startServer(t, bin, env)

		code, body, _ := fetch(t, base+"/")
		if code != 200 || !strings.Contains(body, "Ask the server") {
			t.Fatalf("home: %d\n%s", code, body)
		}
		if strings.Contains(body, "dev/reload") {
			t.Fatal("the production home page links the live-reload script")
		}
		// The page links a hashed stylesheet, and that stylesheet contains a
		// class that only Keel's layout uses: the site's Tailwind build found
		// the classes inside Keel.
		cssURL := regexp.MustCompile(`/static/css/site\.[0-9a-f]{12}\.css`).FindString(body)
		if cssURL == "" {
			t.Fatalf("home page links no hashed stylesheet:\n%s", body)
		}
		cssCode, css, cssHeader := fetch(t, base+cssURL)
		if cssCode != 200 || !strings.Contains(cssHeader.Get("Cache-Control"), "immutable") {
			t.Fatalf("stylesheet: %d, Cache-Control %q", cssCode, cssHeader.Get("Cache-Control"))
		}
		if !strings.Contains(css, ".antialiased") {
			t.Fatal("the stylesheet lacks .antialiased, a class used only inside Keel's layout")
		}
		if !strings.Contains(css, "--keel-accent") {
			t.Fatal("the stylesheet lacks Keel's design tokens")
		}

		// In production a request for another host is refused, but the
		// health routes still answer local probes.
		wrongHost, _ := http.NewRequest("GET", base+"/", nil)
		wrongHost.Host = "evil.example"
		if resp, err := http.DefaultClient.Do(wrongHost); err != nil {
			t.Fatal(err)
		} else {
			resp.Body.Close()
			if resp.StatusCode != http.StatusMisdirectedRequest {
				t.Fatalf("a request for another host returned %d, want 421", resp.StatusCode)
			}
		}
		probe, _ := http.NewRequest("GET", base+"/healthz", nil)
		probe.Host = "10.0.0.5"
		if resp, err := http.DefaultClient.Do(probe); err != nil {
			t.Fatal(err)
		} else {
			resp.Body.Close()
			if resp.StatusCode != 200 {
				t.Fatalf("health probe by IP returned %d", resp.StatusCode)
			}
		}

		if code, _, _ := fetch(t, base+"/dev/reload"); code != 404 {
			t.Fatalf("/dev/reload returned %d from a production binary", code)
		}
		if code, _, _ := fetch(t, base+"/static/dev/reload.js"); code != 404 {
			t.Fatalf("the live-reload script is embedded in a production binary (status %d)", code)
		}
		if code, body, _ := fetch(t, base+"/readyz"); code != 200 {
			t.Fatalf("/readyz: %d %s", code, body)
		}

		req, _ := http.NewRequest("GET", base+"/fragments/greeting", nil)
		req.Header.Set("HX-Request", "true")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		fragment, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if resp.StatusCode != 200 || !strings.Contains(string(fragment), "Answered by Postgres") {
			t.Fatalf("fragment: %d\n%s", resp.StatusCode, fragment)
		}

		// What a search engine reads: the robots file, the sitemap, and a
		// content page with its canonical address.
		if code, body, _ := fetch(t, base+"/robots.txt"); code != 200 || !strings.Contains(body, "Sitemap: ") || strings.Contains(body, "Disallow: /\n") {
			t.Errorf("/robots.txt: %d %q", code, body)
		}
		if code, body, _ := fetch(t, base+"/sitemap.xml"); code != 200 || !strings.Contains(body, "/about</loc>") {
			t.Errorf("/sitemap.xml: %d %.300s", code, body)
		}
		if code, body, _ := fetch(t, base+"/about"); code != 200 || !strings.Contains(body, `<link rel="canonical" href="`) || !strings.Contains(body, "application/ld+json") || strings.Contains(body, `content="noindex"`) {
			t.Errorf("/about: %d, missing its head tags or marked noindex", code)
		}
		// An unknown address gets the site's own page, styled.
		if code, body, _ := fetch(t, base+"/no-such-page"); code != 404 || !strings.Contains(body, "Page not found") || !strings.Contains(body, "/static/css/site.") {
			t.Errorf("/no-such-page: %d %.300s", code, body)
		}
		// Development pages and their files are not in a production build.
		for _, path := range []string{"/kitchen-sink", "/kitchen-sink/selftest", "/dev/mail", "/dev/looks", "/static/dev/selftest.js", "/static/dev/reload.js"} {
			if code, _, _ := fetch(t, base+path); code != 404 {
				t.Errorf("%s exists in the production binary: %d", path, code)
			}
		}

		// Production logs are JSON and never contain the database password.
		logs := output.String()
		if !strings.Contains(logs, `"msg":"server listening"`) {
			t.Errorf("production logs are not JSON:\n%s", logs)
		}
		if !strings.Contains(logs, `"addr":"127.0.0.1:`) {
			t.Errorf("the server is not listening on loopback:\n%s", logs)
		}
		if strings.Contains(logs, dbURL) {
			t.Errorf("the database URL was logged")
		}
	})
}

func TestStorageOnTheProductionBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	pool := keeltest.NewDB(t)
	dbURL := keeltest.DatabaseURL(t, pool)
	bin := buildServer(t, "")
	svc, _ := services(t)
	env := append(baseEnv("DATABASE_URL="+dbURL), svc...)

	// The disk driver cannot be switched on in a production build.
	out, code := runServer(t, bin, append(env, "STORAGE_DRIVER=disk"), "check")
	if code == 0 || !strings.Contains(out, "STORAGE_DRIVER=disk is only for development builds") {
		t.Fatalf("a production build accepted the disk driver: exit %d\n%s", code, out)
	}
	// Without its R2 settings a production build says which are missing,
	// and never prints a value.
	out, code = runServer(t, bin, append(baseEnv(bare), "DATABASE_URL="+dbURL, "SITE_URL=http://127.0.0.1:1",
		"REDIS_URL=redis://127.0.0.1:1/0", "REDIS_KEY_PREFIX=p", "MAIL_FROM=a@example.com", "SMTP_HOST=127.0.0.1", "SMTP_PORT=1",
		"TURNSTILE_DISABLED=true", "R2_SECRET_ACCESS_KEY=super-secret-value"), "check")
	if code == 0 || !strings.Contains(out, "R2_ENDPOINT") || !strings.Contains(out, "R2_BUCKET") || strings.Contains(out, "super-secret-value") {
		t.Fatalf("missing R2 settings: exit %d\n%s", code, out)
	}

	if out, code := runServer(t, bin, env, "migrate"); code != 0 || !strings.Contains(out, "keel/storage") {
		t.Fatalf("migrate: exit %d\n%s", code, out)
	}
	base, _ := startServer(t, bin, env)
	noFollow := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

	// The files page needs a login.
	resp, err := noFollow.Get(base + "/files")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusSeeOther || resp.Header.Get("Location") != "/login?next=%2Ffiles" {
		t.Errorf("/files logged out: %d -> %q", resp.StatusCode, resp.Header.Get("Location"))
	}
	// So do the upload endpoints, which answer in JSON.
	resp, err = http.Post(base+"/uploads", "application/json", strings.NewReader(`{"kind":"file"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), `"code":"login"`) {
		t.Errorf("POST /uploads logged out: %d %s", resp.StatusCode, body)
	}
	// The page's policy lets scripts send parts to the configured storage
	// address and nowhere else new.
	code, _, header := fetch(t, base+"/")
	if csp := header.Get("Content-Security-Policy"); code != 200 || !strings.Contains(csp, "connect-src 'self' https://placeholder.r2.cloudflarestorage.com;") {
		t.Errorf("the policy does not name the storage address: %s", header.Get("Content-Security-Policy"))
	}
	// The disk driver's routes do not exist.
	for _, path := range []string{"/_storage/object?k=x", "/_storage/public?k=x"} {
		if code, _, _ := fetch(t, base+path); code != http.StatusNotFound {
			t.Errorf("%s answered %d in production", path, code)
		}
	}
}

func TestMissingSettingsAreReportedTogetherWithoutValues(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	bin := buildServer(t, "")
	out, code := runServer(t, bin, append(baseEnv(bare), "PORT=not-a-number", "SHUTDOWN_TIMEOUT=soon"))
	if code != 2 {
		t.Fatalf("exit %d, want 2:\n%s", code, out)
	}
	for _, key := range []string{"DATABASE_URL", "PORT", "SHUTDOWN_TIMEOUT", "SITE_URL", "REDIS_URL", "REDIS_KEY_PREFIX", "MAIL_FROM", "SMTP_HOST", "TURNSTILE"} {
		if !strings.Contains(out, key) {
			t.Errorf("output does not name %s:\n%s", key, out)
		}
	}
	if strings.Contains(out, "not-a-number") || strings.Contains(out, "soon") {
		t.Errorf("output echoes setting values:\n%s", out)
	}
}

func TestBadDatabaseURLDoesNotLeakPassword(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	bin := buildServer(t, "")
	out, code := runServer(t, bin, baseEnv("DATABASE_URL=postgres://someone:hunter2@127.0.0.1:1/nowhere?sslmode=disable"), "check")
	if code == 0 {
		t.Fatalf("check passed against a dead address:\n%s", out)
	}
	if strings.Contains(out, "hunter2") {
		t.Fatalf("the password was printed:\n%s", out)
	}
}

// A production build runs as production only. Started in another mode it
// would have that mode's weaker settings without being a dev build.
func TestProductionBinaryRefusesOtherModes(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	bin := buildServer(t, "")
	for _, mode := range []string{"KEEL_ENV=development", "KEEL_ENV=test"} {
		out, code := runServer(t, bin, baseEnv("DATABASE_URL=postgres://u:p@127.0.0.1:1/db", mode), "check")
		if code == 0 || !strings.Contains(out, "production build") {
			t.Fatalf("a production build ran with %s: exit %d\n%s", mode, code, out)
		}
	}
}

func TestDevBinaryRefusesToRunAsProduction(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	pool := keeltest.NewDB(t)
	dbURL := keeltest.DatabaseURL(t, pool)
	bin := buildServer(t, "keeldev")

	for _, mode := range []string{"", "KEEL_ENV=production", "KEEL_ENV=test"} {
		env := baseEnv("DATABASE_URL=" + dbURL)
		if mode != "" {
			env = append(env, mode)
		}
		out, code := runServer(t, bin, env, "migrate")
		if code == 0 || !strings.Contains(out, "refuses to run") {
			t.Fatalf("a dev build ran with %q: exit %d\n%s", mode, code, out)
		}
	}
	// Seed runs before the first dev build in the starter guide. Use an
	// empty working directory so the CSS built for other tests can't help.
	svc, _ := services(t)
	env := append(baseEnv("DATABASE_URL="+dbURL, "KEEL_ENV=development", "STORAGE_DIR="+t.TempDir()), svc...)
	if out, code := runServer(t, bin, env, "migrate"); code != 0 {
		t.Fatalf("dev migrate: exit %d\n%s", code, out)
	}
	siteDir := t.TempDir()
	if out, code := runServerIn(t, siteDir, bin, env, "seed"); code != 0 {
		t.Fatalf("dev seed without built assets: exit %d\n%s", code, out)
	}
	if out, code := runServerIn(t, siteDir, bin, env, "seed"); code != 0 {
		t.Fatalf("dev seed a second time: exit %d\n%s", code, out)
	}
	var admins int
	if err := pool.QueryRow(t.Context(), "select count(*) from keel.users where role = 'admin'").Scan(&admins); err != nil || admins != 1 {
		t.Fatalf("admin count after seeding twice = %d, err = %v", admins, err)
	}
}

// browser is a minimal browser for a production server on plain HTTP. Go's
// cookie jar will not send Secure cookies over HTTP, which is correct, so
// the test carries them by hand to stand in for the HTTPS that Nginx
// provides in front of a real server.
type browser struct {
	t       *testing.T
	base    string
	cookies map[string]string
	// flags remembers each cookie's attributes as the server set them.
	flags map[string]string
}

func newBrowser(t *testing.T, base string) *browser {
	return &browser{t: t, base: base, cookies: map[string]string{}, flags: map[string]string{}}
}

func (b *browser) do(method, path string, form url.Values) (int, string, string, http.Header) {
	b.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, b.base+path, body)
	if err != nil {
		b.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
		req.Header.Set("Origin", b.base)
	}
	var pairs []string
	for name, value := range b.cookies {
		pairs = append(pairs, name+"="+value)
	}
	if len(pairs) > 0 {
		req.Header.Set("Cookie", strings.Join(pairs, "; "))
	}
	client := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		b.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	for _, c := range resp.Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(b.cookies, c.Name)
			continue
		}
		b.cookies[c.Name] = c.Value
	}
	for _, line := range resp.Header.Values("Set-Cookie") {
		name, _, _ := strings.Cut(line, "=")
		b.flags[name] = line
	}
	return resp.StatusCode, resp.Header.Get("Location"), string(raw), resp.Header
}

// The whole account journey against the production binary, with a real
// Postgres, a real Redis and mail going out over SMTP to a test server.
func TestAccountJourneyOnTheProductionBinary(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	pool := keeltest.NewDB(t)
	dbURL := keeltest.DatabaseURL(t, pool)
	svc, smtp := services(t)
	env := append(baseEnv("DATABASE_URL="+dbURL), svc...)
	bin := buildServer(t, "")
	if out, code := runServer(t, bin, env, "migrate"); code != 0 {
		t.Fatalf("migrate: exit %d\n%s", code, out)
	}
	base, output := startServer(t, bin, env)
	b := newBrowser(t, base)
	const email, password = "ana@example.com", "correct horse battery"

	// Every page carries the policy and, in production, HSTS.
	status, _, body, header := b.do("GET", "/signup", nil)
	if status != 200 || !strings.Contains(body, "Create your account") {
		t.Fatalf("sign-up page: %d", status)
	}
	if !strings.Contains(header.Get("Content-Security-Policy"), "default-src 'none'") || header.Get("Strict-Transport-Security") == "" {
		t.Fatalf("security headers: %v", header)
	}
	if strings.Contains(body, "cf-turnstile") {
		t.Fatal("the bot check is shown although it is turned off")
	}

	if status, loc, body, _ := b.do("POST", "/signup", url.Values{"email": {email}}); status != 303 || loc != "/signup/sent" {
		t.Fatalf("sign up: %d -> %q\n%s", status, loc, body)
	}
	// The verification email arrives over SMTP, and its link points at the
	// site's own address.
	msg := smtp.WaitFor(email, 15*time.Second)
	if msg.From != "no-reply@example.com" || !strings.Contains(msg.Subject, "Confirm your email") {
		t.Fatalf("email: from %q, subject %q", msg.From, msg.Subject)
	}
	link := regexp.MustCompile(`http://[^\s]+/verify\?token=[^\s]+`).FindString(msg.Text)
	u, err := url.Parse(link)
	if err != nil || link == "" || "http://"+u.Host != base {
		t.Fatalf("verification link %q does not point at the site (%s)", link, base)
	}
	token := u.Query().Get("token")
	// The link opens a page that asks for the account's password.
	if status, _, body, _ := b.do("GET", "/verify?token="+url.QueryEscape(token), nil); status != 200 || !strings.Contains(body, "Choose a password") || !strings.Contains(body, email) {
		t.Fatalf("verify page: %d", status)
	}
	if status, loc, _, _ := b.do("POST", "/verify", url.Values{"token": {token}, "password": {password}}); status != 303 || loc != "/login" {
		t.Fatalf("verify: %d -> %q", status, loc)
	}

	// Log in. The cookies are locked down.
	if status, loc, body, _ := b.do("POST", "/login", url.Values{"email": {email}, "password": {password}}); status != 303 || loc != "/members" {
		t.Fatalf("login: %d -> %q\n%s", status, loc, body)
	}
	session := b.flags["__Host-keel_session"]
	for _, want := range []string{"Secure", "HttpOnly", "SameSite=Lax", "Path=/"} {
		if !strings.Contains(session, want) {
			t.Errorf("the session cookie lacks %s: %q", want, session)
		}
	}
	if b.cookies["__Host-keel_device"] == "" {
		t.Error("no device cookie was set")
	}

	if status, _, body, _ := b.do("GET", "/members", nil); status != 200 || !strings.Contains(body, "You are logged in as "+email) {
		t.Fatalf("members page: %d", status)
	}
	if status, _, body, header := b.do("GET", "/account", nil); status != 200 || !strings.Contains(body, "Where you are logged in") || header.Get("Cache-Control") != "no-store" {
		t.Fatalf("account page: %d, Cache-Control %q", status, header.Get("Cache-Control"))
	}

	if status, loc, _, _ := b.do("POST", "/logout", url.Values{}); status != 303 || loc != "/login" {
		t.Fatalf("logout: %d -> %q", status, loc)
	}
	if status, loc, _, _ := b.do("GET", "/members", nil); status != 303 || loc != "/login?next=%2Fmembers" {
		t.Fatalf("members page after logout: %d -> %q", status, loc)
	}

	// A cross-site form post is refused before it reaches a handler.
	req, _ := http.NewRequest("POST", base+"/login", strings.NewReader("email=x&password=y"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	req.Header.Set("Origin", "https://evil.example")
	if resp, err := http.DefaultClient.Do(req); err != nil {
		t.Fatal(err)
	} else {
		resp.Body.Close()
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("a cross-site post: %d", resp.StatusCode)
		}
	}

	// Nothing secret reached the logs.
	logs := output.String()
	for name, secret := range map[string]string{"the password": password, "the emailed token": token, "the session cookie": b.cookies["__Host-keel_device"]} {
		if secret != "" && strings.Contains(logs, secret) {
			t.Errorf("%s is in the server's logs", name)
		}
	}
	if strings.Contains(logs, "token=") {
		t.Error("a query string with a token was logged")
	}
}
