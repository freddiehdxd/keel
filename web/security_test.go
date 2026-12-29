package web

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/config"
)

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, Nonce(r.Context()))
	})
}

func TestSecureHeadersInProduction(t *testing.T) {
	h := SecureHeaders(SecurityOptions{Env: config.Production})(okHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))

	want := map[string]string{
		"Strict-Transport-Security":  "max-age=63072000",
		"X-Content-Type-Options":     "nosniff",
		"Referrer-Policy":            "strict-origin-when-cross-origin",
		"X-Frame-Options":            "DENY",
		"Permissions-Policy":         "camera=(), microphone=(), geolocation=(), payment=()",
		"Cross-Origin-Opener-Policy": "same-origin",
	}
	for k, v := range want {
		if got := rec.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	nonce := rec.Body.String()
	if !regexp.MustCompile(`^[A-Za-z0-9+/]{22,}$`).MatchString(nonce) {
		t.Fatalf("nonce = %q", nonce)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	for _, part := range []string{
		"default-src 'none'",
		"script-src 'nonce-" + nonce + "' 'strict-dynamic'",
		"style-src 'self'",
		"img-src 'self' data:",
		"font-src 'self'",
		"connect-src 'self'",
		"form-action 'self'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
		"manifest-src 'self'",
	} {
		if !strings.Contains(csp, part) {
			t.Errorf("policy lacks %q:\n%s", part, csp)
		}
	}
	for _, bad := range []string{"unsafe-inline", "unsafe-eval", "*"} {
		if strings.Contains(csp, bad) {
			t.Errorf("policy contains %q:\n%s", bad, csp)
		}
	}
}

func TestSecureHeadersSubdomainsOption(t *testing.T) {
	h := SecureHeaders(SecurityOptions{Env: config.Production, HSTSSubdomains: true})(okHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if got := rec.Header().Get("Strict-Transport-Security"); got != "max-age=63072000; includeSubDomains" {
		t.Fatalf("HSTS = %q", got)
	}
}

func TestNoHSTSOutsideProduction(t *testing.T) {
	for _, env := range []config.Env{config.Development, config.Test} {
		h := SecureHeaders(SecurityOptions{Env: env})(okHandler())
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if got := rec.Header().Get("Strict-Transport-Security"); got != "" {
			t.Errorf("%s: HSTS = %q; it would pin a developer's browser to HTTPS on localhost", env, got)
		}
		if rec.Header().Get("Content-Security-Policy") == "" {
			t.Errorf("%s: no policy; development must run under the same policy as production", env)
		}
	}
}

func TestNonceIsFreshPerRequest(t *testing.T) {
	h := SecureHeaders(SecurityOptions{Env: config.Production})(okHandler())
	seen := map[string]bool{}
	for i := 0; i < 50; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		if seen[rec.Body.String()] {
			t.Fatal("a nonce was reused")
		}
		seen[rec.Body.String()] = true
	}
	if Nonce(httptest.NewRequest("GET", "/", nil).Context()) != "" {
		t.Error("Nonce on a bare context should be empty")
	}
}

func TestExtraSources(t *testing.T) {
	h := SecureHeaders(SecurityOptions{
		Env:            config.Production,
		FrameSources:   []string{"https://challenges.cloudflare.com"},
		ImageSources:   []string{"https://img.example.com"},
		ConnectSources: []string{"https://api.example.com"},
	})(okHandler())
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	csp := rec.Header().Get("Content-Security-Policy")
	for _, part := range []string{
		"frame-src https://challenges.cloudflare.com",
		"img-src 'self' data: https://img.example.com",
		"connect-src 'self' https://api.example.com",
	} {
		if !strings.Contains(csp, part) {
			t.Errorf("policy lacks %q:\n%s", part, csp)
		}
	}
}

func TestSourcesThatWouldBreakThePolicyAreRefused(t *testing.T) {
	for _, bad := range []string{"'unsafe-inline'", "*", "https://a.example; script-src *", "data:", "http://plain.example", "https://x.example\nfoo"} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("source %q was accepted", bad)
				}
			}()
			SecureHeaders(SecurityOptions{Env: config.Production, ImageSources: []string{bad}})
		}()
	}
}

func TestStaticPolicyHasNoNonce(t *testing.T) {
	h := SecureHeaders(SecurityOptions{Env: config.Production})(StaticPolicy(okHandler()))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Body.String() != "" {
		t.Fatalf("Nonce = %q on a publicly cached page; a cache would replay it to everyone", rec.Body.String())
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "script-src 'self'") || strings.Contains(csp, "nonce-") {
		t.Fatalf("static policy = %s", csp)
	}
	if !strings.Contains(csp, "default-src 'none'") || !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("static policy lost the rest of the rules: %s", csp)
	}
}

func crossOriginRequest(method, site, origin string) *http.Request {
	r := httptest.NewRequest(method, "https://example.com/account", nil)
	r.Host = "example.com"
	if site != "" {
		r.Header.Set("Sec-Fetch-Site", site)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return r
}

func TestCSRF(t *testing.T) {
	h := CSRF(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) }))
	cases := []struct {
		name         string
		req          *http.Request
		wantRejected bool
	}{
		{"cross-site POST", crossOriginRequest("POST", "cross-site", "https://evil.example"), true},
		{"same-site (sibling subdomain) POST", crossOriginRequest("POST", "same-site", "https://other.example.com"), true},
		{"cross-site DELETE", crossOriginRequest("DELETE", "cross-site", "https://evil.example"), true},
		{"old browser: Origin only, other host", crossOriginRequest("POST", "", "https://evil.example"), true},
		{"same-origin POST", crossOriginRequest("POST", "same-origin", "https://example.com"), false},
		{"typed address or bookmark", crossOriginRequest("POST", "none", ""), false},
		{"old browser: Origin only, same host", crossOriginRequest("POST", "", "https://example.com"), false},
		{"cross-site GET (a link)", crossOriginRequest("GET", "cross-site", "https://evil.example"), false},
		{"tool without browser headers", crossOriginRequest("POST", "", ""), false},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, c.req)
		if rejected := rec.Code == http.StatusForbidden; rejected != c.wantRejected {
			t.Errorf("%s: status %d, wantRejected %v", c.name, rec.Code, c.wantRejected)
		}
	}
}

func clientIP(t *testing.T, remoteAddr, header string) string {
	t.Helper()
	var got string
	h := ClientIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = ClientIPFrom(r.Context()) }))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = remoteAddr
	if header != "" {
		r.Header.Set("X-Real-IP", header)
	}
	h.ServeHTTP(httptest.NewRecorder(), r)
	return got
}

func TestClientIP(t *testing.T) {
	cases := []struct{ remote, header, want string }{
		// From Nginx on the same machine: the header is the visitor.
		{"127.0.0.1:50000", "203.0.113.9", "203.0.113.9"},
		{"[::1]:50000", "2001:db8::7", "2001:db8::7"},
		// No proxy in front (development): the peer is the visitor.
		{"127.0.0.1:50000", "", "127.0.0.1"},
		// Not from loopback: the header is a claim by a stranger. Ignore it.
		{"198.51.100.4:50000", "203.0.113.9", "198.51.100.4"},
		{"10.0.0.8:50000", "203.0.113.9", "10.0.0.8"},
		// Nonsense in the header falls back to the peer.
		{"127.0.0.1:50000", "not-an-ip", "127.0.0.1"},
		{"127.0.0.1:50000", "203.0.113.9, 10.0.0.1", "127.0.0.1"},
		{"127.0.0.1:50000", "203.0.113.9\r\nX-Evil: 1", "127.0.0.1"},
	}
	for _, c := range cases {
		if got := clientIP(t, c.remote, c.header); got != c.want {
			t.Errorf("remote %s, X-Real-IP %q: client IP = %q, want %q", c.remote, c.header, got, c.want)
		}
	}
	if ClientIPFrom(httptest.NewRequest("GET", "/", nil).Context()) != "" {
		t.Error("ClientIPFrom on a bare context should be empty")
	}
}

// X-Forwarded-For is the header visitors can append to themselves. It must
// never be consulted.
func TestClientIPIgnoresXForwardedFor(t *testing.T) {
	var got string
	h := ClientIP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = ClientIPFrom(r.Context()) }))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("X-Forwarded-For", "6.6.6.6")
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got != "127.0.0.1" {
		t.Fatalf("client IP = %q; X-Forwarded-For was trusted", got)
	}
}

func TestRequestLogHasClientIP(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	h := chain(okHandler(), RequestID, ClientIP, LogRequests(log))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:50000"
	r.Header.Set("X-Real-IP", "203.0.113.9")
	h.ServeHTTP(httptest.NewRecorder(), r)
	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatal(err)
	}
	if line["ip"] != "203.0.113.9" {
		t.Fatalf("log line = %v", line)
	}
}

func siteConfig(t *testing.T, raw string) (SiteConfig, error) {
	t.Helper()
	l := config.NewLoaderFrom(func(k string) (string, bool) {
		if k == "SITE_URL" {
			return raw, raw != ""
		}
		return "", false
	})
	return LoadSiteConfig(l), l.Err()
}

func TestSiteConfig(t *testing.T) {
	good := []string{"https://example.com", "https://example.com/", "http://127.0.0.1:8080", "http://localhost:3000", "https://shop.example.co.uk"}
	for _, raw := range good {
		cfg, err := siteConfig(t, raw)
		if err != nil {
			t.Errorf("%s: %v", raw, err)
			continue
		}
		if cfg.URL == nil || cfg.URL.Host == "" {
			t.Errorf("%s: URL not parsed", raw)
		}
	}
	bad := []string{"", "example.com", "http://example.com", "ftp://example.com", "https://example.com/app", "https://user:sekritmarker@example.com", "https://example.com?x=sekritmarker", "https://", "https://exa mple.com"}
	for _, raw := range bad {
		if _, err := siteConfig(t, raw); err == nil {
			t.Errorf("SITE_URL %q was accepted", raw)
		} else if strings.Contains(err.Error(), "sekritmarker") {
			t.Errorf("error repeats the value: %v", err)
		}
	}
}

func TestSiteConfigAbs(t *testing.T) {
	cfg, err := siteConfig(t, "https://example.com/")
	if err != nil {
		t.Fatal(err)
	}
	if got := cfg.Abs("/verify?token=abc"); got != "https://example.com/verify?token=abc" {
		t.Fatalf("Abs = %q", got)
	}
	if got := cfg.Abs("verify"); got != "https://example.com/verify" {
		t.Fatalf("Abs without a leading slash = %q", got)
	}
}

func TestRequireHost(t *testing.T) {
	site, err := siteConfig(t, "https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })
	prod := RequireHost(site, config.Production, "/healthz", "/readyz")(next)
	cases := []struct {
		host, path string
		want       int
	}{
		{"example.com", "/", 204},
		{"EXAMPLE.com", "/", 204},
		{"example.com:443", "/", 204},
		{"evil.example", "/", http.StatusMisdirectedRequest},
		{"example.com.evil.example", "/", http.StatusMisdirectedRequest},
		{"127.0.0.1:8080", "/", http.StatusMisdirectedRequest},
		{"", "/", http.StatusMisdirectedRequest},
		{"127.0.0.1:8080", "/healthz", 204},
		{"127.0.0.1:8080", "/readyz", 204},
		{"evil.example", "/healthz/extra", http.StatusMisdirectedRequest},
	}
	for _, c := range cases {
		r := httptest.NewRequest("GET", c.path, nil)
		r.Host = c.host
		rec := httptest.NewRecorder()
		prod.ServeHTTP(rec, r)
		if rec.Code != c.want {
			t.Errorf("Host %q path %s: %d, want %d", c.host, c.path, rec.Code, c.want)
		}
	}

	dev := RequireHost(site, config.Development)(next)
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = "whatever.test"
	rec := httptest.NewRecorder()
	dev.ServeHTTP(rec, r)
	if rec.Code != 204 {
		t.Errorf("development refused Host %q: %d", r.Host, rec.Code)
	}
}

func TestMediaAndLocalPreviews(t *testing.T) {
	policy := func(o SecurityOptions, wrap func(http.Handler) http.Handler) string {
		h := okHandler()
		if wrap != nil {
			h = wrap(h)
		}
		rec := httptest.NewRecorder()
		SecureHeaders(o)(h).ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
		return rec.Header().Get("Content-Security-Policy")
	}
	// Video and audio from the site itself are always allowed; nothing else.
	plain := policy(SecurityOptions{Env: config.Production}, nil)
	if !strings.Contains(plain, "; media-src 'self';") {
		t.Errorf("the default policy has no media-src 'self':\n%s", plain)
	}
	if strings.Contains(plain, "blob:") {
		t.Errorf("the default policy allows blob: addresses:\n%s", plain)
	}

	o := SecurityOptions{
		Env:           config.Production,
		ImageSources:  []string{"https://files.example.com"},
		MediaSources:  []string{"https://abc.r2.cloudflarestorage.com", "https://files.example.com"},
		LocalPreviews: true,
	}
	for name, csp := range map[string]string{"nonce": policy(o, nil), "static": policy(o, StaticPolicy)} {
		for _, part := range []string{
			"; img-src 'self' data: blob: https://files.example.com;",
			"; media-src 'self' blob: https://abc.r2.cloudflarestorage.com https://files.example.com;",
		} {
			if !strings.Contains(csp, part) {
				t.Errorf("%s policy lacks %q:\n%s", name, part, csp)
			}
		}
		// Previews must not loosen where scripts, styles or connections
		// may come from.
		for _, directive := range []string{"script-src", "style-src", "connect-src", "font-src", "default-src"} {
			i := strings.Index(csp, directive)
			if i < 0 {
				t.Fatalf("%s policy lacks %s", name, directive)
			}
			end := strings.Index(csp[i:], ";")
			if end < 0 {
				end = len(csp) - i
			}
			if strings.Contains(csp[i:i+end], "blob:") {
				t.Errorf("%s policy allows blob: in %s", name, csp[i:i+end])
			}
		}
	}

	defer func() {
		if recover() == nil {
			t.Error("a media source that is not a plain https origin was accepted")
		}
	}()
	SecureHeaders(SecurityOptions{MediaSources: []string{"blob:"}})
}
