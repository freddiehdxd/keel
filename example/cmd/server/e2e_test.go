package main_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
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
		case "KEEL_ENV", "PORT", "DATABASE_URL", "DATABASE_MAX_CONNS", "SHUTDOWN_TIMEOUT", "KEEL_RELOAD_FILE", "SITE_URL":
			continue
		}
		env = append(env, kv)
	}
	// A placeholder address; startServer replaces it with the real one.
	env = append(env, "SITE_URL=http://127.0.0.1:1")
	return append(env, extra...)
}

// runServer runs the binary to completion and returns its output and exit code.
func runServer(t *testing.T, bin string, env []string, args ...string) (string, int) {
	t.Helper()
	cmd := exec.Command(bin, args...)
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
	env := baseEnv("DATABASE_URL=" + dbURL)

	t.Run("refuses to serve before migrating", func(t *testing.T) {
		out, code := runServer(t, bin, append(env, fmt.Sprintf("PORT=%d", freePort(t))))
		if code == 0 || !strings.Contains(out, "0001_greetings.sql") {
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

func TestMissingSettingsAreReportedTogetherWithoutValues(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs the server binary")
	}
	bin := buildServer(t, "")
	out, code := runServer(t, bin, baseEnv("PORT=not-a-number", "SHUTDOWN_TIMEOUT=soon"))
	if code != 2 {
		t.Fatalf("exit %d, want 2:\n%s", code, out)
	}
	for _, key := range []string{"DATABASE_URL", "PORT", "SHUTDOWN_TIMEOUT"} {
		// SITE_URL is present in baseEnv; its own rules are tested in web.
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
	// In development it works, and the dev route exists.
	env := baseEnv("DATABASE_URL="+dbURL, "KEEL_ENV=development")
	if out, code := runServer(t, bin, env, "migrate"); code != 0 {
		t.Fatalf("dev migrate: exit %d\n%s", code, out)
	}
	if out, code := runServer(t, bin, env, "seed"); code != 0 {
		t.Fatalf("dev seed: exit %d\n%s", code, out)
	}
}
