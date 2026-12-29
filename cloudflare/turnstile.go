// Package cloudflare holds what a site behind Cloudflare needs: Turnstile
// verification for forms, cache header helpers and an optional cache purge.
//
// The visitor's real IP address is restored by Nginx (from Cloudflare's
// header, only for connections from Cloudflare's published ranges) and read
// by web.ClientIP; nothing in this package trusts a forwarded header.
package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// Turnstile's public pieces. The widget script must be loaded from
// Cloudflare; it cannot be vendored. It is the one outside script Keel
// loads, and only on pages that show the widget.
const (
	// TurnstileOrigin is the origin to allow as a frame source in the
	// Content Security Policy.
	TurnstileOrigin = "https://challenges.cloudflare.com"
	// TurnstileScript is the widget script. Load it with the page's nonce.
	TurnstileScript = "https://challenges.cloudflare.com/turnstile/v0/api.js"
	// TurnstileField is the form field the widget puts its token in.
	TurnstileField = "cf-turnstile-response"
	// turnstileVerify is the server-side verification endpoint.
	turnstileVerify = "https://challenges.cloudflare.com/turnstile/v0/siteverify"
)

// Cloudflare's published test keys. With these the widget always passes and
// verification always succeeds, so they are for development only.
const (
	TestSiteKeyPass = "1x00000000000000000000AA"
	TestSecretPass  = "1x0000000000000000000000000000000AA"
)

// testSecrets are every published test secret. They answer with the
// placeholder hostname example.com.
var testSecrets = map[string]bool{
	TestSecretPass:                        true,
	"2x0000000000000000000000000000000AA": true,
	"3x0000000000000000000000000000000AA": true,
}

// Errors from Verify.
var (
	// ErrTurnstileFailed means the visitor did not pass the check, or sent
	// no token, or the token was for another site.
	ErrTurnstileFailed = errors.New("the bot check was not passed")
	// ErrTurnstileUnavailable means Cloudflare could not be reached. The
	// form must be refused, with a "please try again" message.
	ErrTurnstileUnavailable = errors.New("the bot check could not be completed")
)

// TurnstileConfig holds the Turnstile settings.
type TurnstileConfig struct {
	// SiteKey is the public key the widget uses.
	SiteKey string
	// Secret is the key the server verifies with.
	Secret config.Secret
	// Disabled turns the check off entirely.
	Disabled bool
}

// LoadTurnstileConfig reads TURNSTILE_SITE_KEY, TURNSTILE_SECRET_KEY and
// TURNSTILE_DISABLED.
//
// In production a decision is required: either both keys, or
// TURNSTILE_DISABLED=true. Cloudflare's test keys are refused in production,
// because they let everyone through. Outside production, with nothing set,
// the always-pass test keys are used, which needs an internet connection;
// set TURNSTILE_DISABLED=true to work offline.
func LoadTurnstileConfig(l *config.Loader, env config.Env) TurnstileConfig {
	cfg := TurnstileConfig{
		SiteKey:  l.String("TURNSTILE_SITE_KEY", config.Optional()),
		Secret:   l.Secret("TURNSTILE_SECRET_KEY", config.Optional()),
		Disabled: l.Bool("TURNSTILE_DISABLED", config.Default("false")),
	}
	if cfg.Disabled {
		return TurnstileConfig{Disabled: true}
	}
	if (cfg.SiteKey == "") != (cfg.Secret == "") {
		l.Problem("TURNSTILE_SITE_KEY and TURNSTILE_SECRET_KEY must be set together")
		return cfg
	}
	if env == config.Production {
		switch {
		case cfg.SiteKey == "":
			l.Problem("Turnstile is not configured: set TURNSTILE_SITE_KEY and TURNSTILE_SECRET_KEY, or TURNSTILE_DISABLED=true to run without the bot check")
		case testSecrets[cfg.Secret.Reveal()] || strings.HasPrefix(cfg.SiteKey, "1x000000") || strings.HasPrefix(cfg.SiteKey, "2x000000") || strings.HasPrefix(cfg.SiteKey, "3x000000"):
			l.Problem("TURNSTILE keys are Cloudflare's test keys, which let everyone through; use real keys in production")
		}
		return cfg
	}
	if cfg.SiteKey == "" {
		cfg.SiteKey, cfg.Secret = TestSiteKeyPass, config.Secret(TestSecretPass)
	}
	return cfg
}

// Turnstile verifies Turnstile tokens with Cloudflare.
type Turnstile struct {
	cfg      TurnstileConfig
	host     string
	client   *http.Client
	endpoint string
}

// NewTurnstile returns a verifier. siteHost is the site's own host name (from
// SITE_URL), which a token must have been solved on. c may be nil for a
// client with a five-second timeout.
func NewTurnstile(cfg TurnstileConfig, siteHost string, c *http.Client) *Turnstile {
	if c == nil {
		c = &http.Client{Timeout: 5 * time.Second}
	}
	return &Turnstile{cfg: cfg, host: strings.ToLower(siteHost), client: c, endpoint: turnstileVerify}
}

// Enabled reports whether the check is on. When it is off, forms show no
// widget and Verify accepts everything.
func (t *Turnstile) Enabled() bool { return t != nil && !t.cfg.Disabled && t.cfg.SiteKey != "" }

// SiteKey returns the public key for the widget.
func (t *Turnstile) SiteKey() string { return t.cfg.SiteKey }

// Verify checks the token a form submitted (the TurnstileField value) with
// Cloudflare. It returns nil when the visitor passed, ErrTurnstileFailed
// when they did not, and ErrTurnstileUnavailable when Cloudflare could not
// be asked; a form is refused in both failure cases. remoteIP is the
// visitor's address and may be empty.
//
// The token must have been solved on this site's host name. Cloudflare's
// test keys answer with a placeholder host name, so that one check is
// skipped for them.
func (t *Turnstile) Verify(ctx context.Context, token, remoteIP string) error {
	if !t.Enabled() {
		return nil
	}
	token = strings.TrimSpace(token)
	if token == "" || len(token) > 2048 {
		return ErrTurnstileFailed
	}
	form := url.Values{"secret": {t.cfg.Secret.Reveal()}, "response": {token}}
	if remoteIP != "" {
		form.Set("remoteip", remoteIP)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.endpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return ErrTurnstileUnavailable
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := t.client.Do(req)
	if err != nil {
		// The error text can hold the URL; it is dropped.
		return ErrTurnstileUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return ErrTurnstileUnavailable
	}
	var answer struct {
		Success  bool   `json:"success"`
		Hostname string `json:"hostname"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&answer); err != nil {
		return ErrTurnstileUnavailable
	}
	if !answer.Success {
		return ErrTurnstileFailed
	}
	if !testSecrets[t.cfg.Secret.Reveal()] && strings.ToLower(answer.Hostname) != t.host {
		return ErrTurnstileFailed
	}
	return nil
}
