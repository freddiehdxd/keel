package web

import (
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/freddiehdxd/keel/config"
)

// SiteConfig is the site's own public address. Links in emails and redirect
// addresses given to other services are built from it and never from the
// Host header of a request, which the visitor controls.
type SiteConfig struct {
	// URL is the site's base URL, for example https://example.com.
	URL *url.URL
}

// LoadSiteConfig reads SITE_URL (required). It must be an https:// URL with
// no path, query or user info; http:// is accepted only for a loopback host,
// for local development.
func LoadSiteConfig(l *config.Loader) SiteConfig {
	raw := l.String("SITE_URL")
	if raw == "" {
		return SiteConfig{}
	}
	u, err := url.Parse(raw)
	switch {
	case err != nil, u.Host == "", u.Hostname() == "":
		l.Problem("SITE_URL must be a full URL such as https://example.com")
	case u.User != nil, u.RawQuery != "", u.Fragment != "", u.Path != "" && u.Path != "/":
		l.Problem("SITE_URL must be only the scheme and host, with no path, query or user name")
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	default:
		l.Problem("SITE_URL must start with https:// (http:// is allowed only for 127.0.0.1 or localhost)")
	}
	if l.Err() != nil {
		return SiteConfig{}
	}
	u.Path = ""
	return SiteConfig{URL: u}
}

// isLoopbackHost reports whether host is this machine.
func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// Abs returns the absolute URL for a path on the site, for example
// Abs("/verify?token=...").
func (s SiteConfig) Abs(path string) string {
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	return s.URL.Scheme + "://" + s.URL.Host + path
}

// Secure reports whether the site is served over HTTPS.
func (s SiteConfig) Secure() bool { return s.URL != nil && s.URL.Scheme == "https" }

// RequireHost refuses, in production, any request whose Host header is not
// the site's own host, with status 421. Nginx's server_name does the same
// job; this is the second line. The exempt paths, normally the health routes,
// are let through, because local probes call them by IP address. Outside
// production every Host is accepted.
func RequireHost(site SiteConfig, env config.Env, exempt ...string) func(http.Handler) http.Handler {
	want := strings.ToLower(site.URL.Hostname())
	wantPort := site.URL.Port()
	skip := make(map[string]bool, len(exempt))
	for _, p := range exempt {
		skip[p] = true
	}
	return func(next http.Handler) http.Handler {
		if env != config.Production {
			return next
		}
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if skip[r.URL.Path] || hostMatches(r.Host, want, wantPort, site.URL.Scheme) {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusMisdirectedRequest)
			_, _ = io.WriteString(w, "This server does not serve that host.\n")
		})
	}
}

// hostMatches compares a request's Host header with the site's host. A
// missing port, or the scheme's default port, matches a site URL without one.
func hostMatches(got, wantHost, wantPort, scheme string) bool {
	host, port := got, ""
	if h, p, err := net.SplitHostPort(got); err == nil {
		host, port = h, p
	}
	if strings.ToLower(host) != wantHost || host == "" {
		return false
	}
	defaultPort := "443"
	if scheme == "http" {
		defaultPort = "80"
	}
	if wantPort == "" {
		wantPort = defaultPort
	}
	if port == "" {
		port = defaultPort
	}
	return port == wantPort
}
