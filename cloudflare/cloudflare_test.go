package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// fakeSiteverify answers like Cloudflare's verify endpoint.
func fakeSiteverify(t *testing.T, answer map[string]any, calls *int64, check func(url.Values)) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt64(calls, 1)
		if r.Method != "POST" {
			t.Errorf("method = %s", r.Method)
		}
		_ = r.ParseForm()
		if check != nil {
			check(r.PostForm)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(answer)
	}))
	t.Cleanup(srv.Close)
	return srv
}

func turnstile(endpoint, secret, host string) *Turnstile {
	ts := NewTurnstile(TurnstileConfig{SiteKey: "site-key", Secret: config.Secret(secret)}, host, nil)
	ts.endpoint = endpoint
	return ts
}

func TestTurnstileVerify(t *testing.T) {
	var calls int64
	srv := fakeSiteverify(t, map[string]any{"success": true, "hostname": "Example.com"}, &calls, func(f url.Values) {
		if f.Get("secret") != "real-secret" || f.Get("response") != "token-from-widget" || f.Get("remoteip") != "203.0.113.9" {
			t.Errorf("form sent to Cloudflare = %v", f)
		}
	})
	ts := turnstile(srv.URL, "real-secret", "example.com")
	if !ts.Enabled() || ts.SiteKey() != "site-key" {
		t.Fatal("not enabled")
	}
	if err := ts.Verify(context.Background(), "token-from-widget", "203.0.113.9"); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d", calls)
	}
}

func TestTurnstileRefusals(t *testing.T) {
	var calls int64
	failing := fakeSiteverify(t, map[string]any{"success": false, "error-codes": []string{"invalid-input-response"}}, &calls, nil)
	if err := turnstile(failing.URL, "s", "example.com").Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileFailed) {
		t.Fatalf("a failed check returned %v", err)
	}

	// A token solved for another site must not be accepted here.
	otherSite := fakeSiteverify(t, map[string]any{"success": true, "hostname": "evil.example"}, &calls, nil)
	if err := turnstile(otherSite.URL, "s", "example.com").Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileFailed) {
		t.Fatalf("a token for another hostname returned %v", err)
	}

	// No token, or an absurd one: refused without calling Cloudflare.
	before := atomic.LoadInt64(&calls)
	ts := turnstile(failing.URL, "s", "example.com")
	for _, tok := range []string{"", "   ", strings.Repeat("x", 5000)} {
		if err := ts.Verify(context.Background(), tok, ""); !errors.Is(err, ErrTurnstileFailed) {
			t.Errorf("token of %d chars returned %v", len(tok), err)
		}
	}
	if atomic.LoadInt64(&calls) != before {
		t.Fatal("Cloudflare was called for an empty or oversized token")
	}
}

// Cloudflare's test secrets always answer with the hostname example.com, so
// the hostname check is skipped for them, and only for them.
func TestTurnstileTestKeysSkipTheHostnameCheck(t *testing.T) {
	var calls int64
	srv := fakeSiteverify(t, map[string]any{"success": true, "hostname": "example.com"}, &calls, nil)
	if err := turnstile(srv.URL, TestSecretPass, "127.0.0.1").Verify(context.Background(), "XXXX.DUMMY.TOKEN.XXXX", ""); err != nil {
		t.Fatalf("test keys on localhost: %v", err)
	}
	if err := turnstile(srv.URL, "a-real-secret", "127.0.0.1").Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileFailed) {
		t.Fatalf("a real secret skipped the hostname check: %v", err)
	}
}

// If Cloudflare cannot be reached the form is refused, with a different
// error so the page can say "try again" instead of "you failed the check".
func TestTurnstileUnavailableFailsClosed(t *testing.T) {
	slow := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { time.Sleep(2 * time.Second) }))
	defer slow.Close()
	ts := NewTurnstile(TurnstileConfig{SiteKey: "k", Secret: "s"}, "example.com", &http.Client{Timeout: 100 * time.Millisecond})
	ts.endpoint = slow.URL
	if err := ts.Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileUnavailable) {
		t.Fatalf("timeout returned %v", err)
	}
	broken := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(502)
		_, _ = io.WriteString(w, "<html>bad gateway</html>")
	}))
	defer broken.Close()
	if err := turnstile(broken.URL, "s", "example.com").Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileUnavailable) {
		t.Fatalf("a 502 returned %v", err)
	}
	if err := turnstile("http://127.0.0.1:1", "sekrit-value", "example.com").Verify(context.Background(), "tok", ""); !errors.Is(err, ErrTurnstileUnavailable) || strings.Contains(err.Error(), "sekrit-value") {
		t.Fatalf("unreachable returned %v", err)
	}
}

func TestTurnstileDisabled(t *testing.T) {
	ts := NewTurnstile(TurnstileConfig{Disabled: true}, "example.com", nil)
	if ts.Enabled() {
		t.Fatal("Enabled is true")
	}
	if err := ts.Verify(context.Background(), "", ""); err != nil {
		t.Fatalf("a disabled check returned %v", err)
	}
}

func loadTurnstile(env config.Env, m map[string]string) (TurnstileConfig, error) {
	l := config.NewLoaderFrom(func(k string) (string, bool) { v, ok := m[k]; return v, ok })
	return LoadTurnstileConfig(l, env), l.Err()
}

func TestTurnstileConfigRules(t *testing.T) {
	// Development: Cloudflare's always-pass test keys unless told otherwise.
	cfg, err := loadTurnstile(config.Development, map[string]string{})
	if err != nil || cfg.SiteKey != TestSiteKeyPass || cfg.Secret.Reveal() != TestSecretPass || cfg.Disabled {
		t.Fatalf("development default: %+v, %v", cfg, err)
	}
	cfg, err = loadTurnstile(config.Development, map[string]string{"TURNSTILE_DISABLED": "true"})
	if err != nil || !cfg.Disabled {
		t.Fatalf("development disabled: %+v, %v", cfg, err)
	}
	// Production: a decision is required.
	if _, err := loadTurnstile(config.Production, map[string]string{}); err == nil || !strings.Contains(err.Error(), "TURNSTILE") {
		t.Fatalf("production with nothing set: %v", err)
	}
	if _, err := loadTurnstile(config.Production, map[string]string{"TURNSTILE_SITE_KEY": TestSiteKeyPass, "TURNSTILE_SECRET_KEY": TestSecretPass}); err == nil {
		t.Fatal("production accepted Cloudflare's test keys, which let everyone through")
	}
	if _, err := loadTurnstile(config.Production, map[string]string{"TURNSTILE_SITE_KEY": "0x4AAA"}); err == nil {
		t.Fatal("production accepted a site key without a secret")
	}
	cfg, err = loadTurnstile(config.Production, map[string]string{"TURNSTILE_SITE_KEY": "0x4AAA", "TURNSTILE_SECRET_KEY": "0x4BBB"})
	if err != nil || cfg.Disabled || cfg.SiteKey != "0x4AAA" {
		t.Fatalf("production with keys: %+v, %v", cfg, err)
	}
	cfg, err = loadTurnstile(config.Production, map[string]string{"TURNSTILE_DISABLED": "true"})
	if err != nil || !cfg.Disabled {
		t.Fatalf("production explicitly disabled: %+v, %v", cfg, err)
	}
}

func TestCacheHeaders(t *testing.T) {
	rec := httptest.NewRecorder()
	NoStore(rec)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("NoStore: %q", got)
	}
	rec = httptest.NewRecorder()
	CachePublic(rec, 5*time.Minute, time.Hour)
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=300" {
		t.Fatalf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("CDN-Cache-Control"); got != "max-age=3600" {
		t.Fatalf("CDN-Cache-Control = %q", got)
	}
	// A response that sets a cookie must never be stored by a shared cache.
	rec = httptest.NewRecorder()
	rec.Header().Add("Set-Cookie", "a=b")
	CachePublic(rec, time.Minute, time.Minute)
	if got := rec.Header().Get("Cache-Control"); got != "no-store" || rec.Header().Get("CDN-Cache-Control") != "" {
		t.Fatalf("a response with Set-Cookie was marked cacheable: %q", got)
	}
}

func TestPurge(t *testing.T) {
	var got struct {
		path, auth string
		files      []string
		batches    int
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got.path, got.auth = r.URL.Path, r.Header.Get("Authorization")
		var body struct {
			Files []string `json:"files"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		got.files = append(got.files, body.Files...)
		got.batches++
		if len(body.Files) > 30 {
			t.Errorf("a batch of %d URLs; Cloudflare allows 30 per call", len(body.Files))
		}
		_, _ = io.WriteString(w, `{"success":true}`)
	}))
	defer srv.Close()
	p := NewPurger("zone123", "api-token", nil)
	p.endpoint = srv.URL
	var urls []string
	for i := 0; i < 65; i++ {
		urls = append(urls, "https://example.com/page/"+strings.Repeat("x", i%5))
	}
	if err := p.Purge(context.Background(), urls...); err != nil {
		t.Fatal(err)
	}
	if got.path != "/zones/zone123/purge_cache" || got.auth != "Bearer api-token" || len(got.files) != 65 || got.batches != 3 {
		t.Fatalf("got %+v", got)
	}
	if err := p.Purge(context.Background()); err != nil {
		t.Fatalf("purging nothing: %v", err)
	}

	failing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(403)
		_, _ = io.WriteString(w, `{"success":false,"errors":[{"message":"api-token is not allowed"}]}`)
	}))
	defer failing.Close()
	p.endpoint = failing.URL
	err := p.Purge(context.Background(), "https://example.com/")
	if err == nil || strings.Contains(err.Error(), "api-token") {
		t.Fatalf("err = %v", err)
	}
}
