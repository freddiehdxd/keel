// Package authweb is the web face of the auth package: the sign-up, log-in,
// password-reset and account screens, their handlers, and the account
// emails. A site mounts it in a few lines:
//
//	r.Use(authService.LoadUser)
//	authweb.Mount(r, authweb.Config{Auth: authService, ...})
//
// The forms are ordinary POST forms and Keel's own part needs no JavaScript.
// The Turnstile widget does, so when Turnstile is on, the sign-up, log-in and
// reset forms need JavaScript.
package authweb

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// The paths authweb serves.
const (
	pathSignup           = "/signup"
	pathSignupSent       = "/signup/sent"
	pathVerify           = "/verify"
	pathLogin            = "/login"
	pathLogout           = "/logout"
	pathForgot           = "/password/forgot"
	pathForgotSent       = "/password/forgot/sent"
	pathReset            = "/password/reset"
	pathAccount          = "/account"
	pathConfirm          = "/account/confirm"
	pathAccountPassword  = "/account/password"
	pathAccountEmail     = "/account/email"
	pathEmailConfirm     = "/account/email/confirm"
	pathSessionEnd       = "/account/sessions/end"
	pathSessionEndOthers = "/account/sessions/end-others"
	pathAccountDelete    = "/account/delete"
	pathGoogleStart      = "/auth/google/start"
	pathGoogleCallback   = "/auth/google/callback"
)

// LoginPath is where a visitor logs in. Pass it to auth.RequireLogin.
const LoginPath = pathLogin

// GoogleCallbackPath is the path to register with Google as the redirect
// address, after the site's own address.
const GoogleCallbackPath = pathGoogleCallback

// Router is the part of a router Mount needs. chi.Router satisfies it.
type Router interface {
	Method(method, pattern string, h http.Handler)
}

// Config is what Mount needs from the site.
type Config struct {
	// Auth runs the account flows. Required.
	Auth *auth.Service
	// Turnstile checks that the forms that send email are not filled in by
	// bots. Nil, or a disabled one, turns the check off.
	Turnstile *cloudflare.Turnstile
	// Limiter limits the forms by client IP. Required.
	Limiter *ratelimit.Limiter
	// SiteName is shown above the screens.
	SiteName string
	// Page returns the site's layout settings for a page with this title:
	// its assets, stylesheet and language.
	Page func(r *http.Request, title string) ui.Page
	// Log receives errors.
	Log *slog.Logger
	// AfterLogin is where a visitor lands after logging in when they were
	// not on their way somewhere. Default "/account".
	AfterLogin string
	// Home is where the site's name links to and where a visitor lands after
	// logging out. Default "/".
	Home string
}

// handler serves the account screens.
type handler struct {
	Config
}

// Mount adds the account routes to r. The site must run auth's LoadUser
// middleware, and web.ClientIP, before these routes.
func Mount(r Router, c Config) {
	if c.AfterLogin == "" {
		c.AfterLogin = pathAccount
	}
	if c.Home == "" {
		c.Home = "/"
	}
	h := &handler{Config: c}
	get := func(pattern string, fn http.HandlerFunc) { r.Method(http.MethodGet, pattern, fn) }
	post := func(pattern string, fn http.HandlerFunc) { r.Method(http.MethodPost, pattern, fn) }
	// limited wraps a form handler with a per-IP limit.
	limited := func(name string, limit int, window time.Duration, fn http.HandlerFunc) http.HandlerFunc {
		return c.Limiter.ByIP(name, limit, window)(fn).ServeHTTP
	}
	member := func(fn http.HandlerFunc) http.HandlerFunc {
		return c.Auth.RequireLogin(pathLogin)(fn).ServeHTTP
	}

	get(pathSignup, h.signupForm)
	post(pathSignup, limited("signup", 5, time.Hour, h.signup))
	get(pathSignupSent, h.signupSent)
	get(pathVerify, h.verifyForm)
	post(pathVerify, limited("verify", 20, time.Hour, h.verify))

	get(pathLogin, h.loginForm)
	post(pathLogin, limited("login", 10, time.Minute, h.login))
	post(pathLogout, h.logout)

	get(pathForgot, h.forgotForm)
	post(pathForgot, limited("forgot", 5, time.Hour, h.forgot))
	get(pathForgotSent, h.forgotSent)
	get(pathReset, h.resetForm)
	post(pathReset, limited("reset", 20, time.Hour, h.reset))

	get(pathAccount, member(h.account))
	get(pathConfirm, member(h.confirmForm))
	post(pathConfirm, member(limited("confirm", 20, time.Hour, h.confirm)))
	post(pathAccountPassword, member(h.changePassword))
	post(pathAccountEmail, member(limited("email-change", 10, time.Hour, h.changeEmail)))
	// Confirming an email change needs a login as well as the link. A
	// logged-out visitor is sent to log in and brought back to the link.
	get(pathEmailConfirm, member(h.emailConfirmForm))
	post(pathEmailConfirm, member(limited("email-confirm", 20, time.Hour, h.emailConfirm)))
	post(pathSessionEnd, member(h.endSession))
	post(pathSessionEndOthers, member(h.endOtherSessions))
	post(pathAccountDelete, member(h.deleteAccount))

	if c.Auth.GoogleEnabled() {
		get(pathGoogleStart, limited("google", 30, time.Hour, h.googleStart))
		get(pathGoogleCallback, h.googleCallback)
	}
}

// notice is a message shown at the top of a screen.
type notice struct {
	Kind ui.AlertKind
	Text string
}

// formView is what the logged-out form screens show.
type formView struct {
	Notice        *notice
	Error         string
	Email         string
	EmailError    string
	PasswordError string
	Next          string
	Token         string
	SiteKey       string
	Google        bool
	// Autofocus puts the cursor in the form's first field. It is off on the
	// looks page, where the form is a sample far down the page.
	Autofocus bool
}

// sessionView is one row of the session list.
type sessionView struct {
	ID, Device, Last, IP string
	Current              bool
}

// accountView is what the account page shows.
type accountView struct {
	Notice        *notice
	Error         string
	Email         string
	NewEmail      string
	HasPassword   bool
	Sessions      []sessionView
	EmailError    string
	PasswordError string
	DeleteError   string
}

// notices maps the codes carried in a redirect's "notice" parameter to
// messages. Only these fixed texts can be shown, so the parameter cannot be
// used to put words in the site's mouth.
var notices = map[string]struct {
	kind ui.AlertKind
	key  string
}{
	"verified":          {ui.AlertSuccess, "auth.notice.verified"},
	"reset":             {ui.AlertSuccess, "auth.notice.reset"},
	"google-failed":     {ui.AlertError, "auth.notice.google_failed"},
	"google-unverified": {ui.AlertError, "auth.notice.google_unverified"},
	"google-existing":   {ui.AlertError, "auth.notice.google_existing"},
	"logged-out":        {ui.AlertNotice, "auth.notice.logged_out"},
	"deleted":           {ui.AlertNotice, "auth.notice.deleted"},
	"email-sent":        {ui.AlertSuccess, "auth.notice.email_sent"},
	"email-changed":     {ui.AlertSuccess, "auth.notice.email_changed"},
	"password-changed":  {ui.AlertSuccess, "auth.notice.password_changed"},
	"session-ended":     {ui.AlertSuccess, "auth.notice.session_ended"},
	"others-ended":      {ui.AlertSuccess, "auth.notice.others_ended"},
	"confirmed":         {ui.AlertSuccess, "auth.notice.confirmed"},
	"suspended":         {ui.AlertError, "auth.login.suspended"},
}

// noticeFrom returns the notice named in the request's query, if any.
func noticeFrom(r *http.Request) *notice {
	n, ok := notices[r.URL.Query().Get("notice")]
	if !ok {
		return nil
	}
	return &notice{Kind: n.kind, Text: ui.T(r.Context(), n.key)}
}

// withNotice adds a notice code to a path.
func withNotice(path, code string) string {
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "notice=" + url.QueryEscape(code)
}

// safeNext returns next if it is a path on this site, and fallback
// otherwise. A return address comes from the query string, so anything that
// could send the visitor to another site is refused: absolute and
// protocol-relative URLs, backslashes (which some browsers read as slashes)
// and control characters.
func safeNext(next, fallback string) string {
	if next == "" || len(next) > 2048 || next[0] != '/' {
		return fallback
	}
	if strings.HasPrefix(next, "//") || strings.ContainsAny(next, "\\\r\n\t") {
		return fallback
	}
	for _, c := range next {
		if c < 0x20 || c == 0x7f {
			return fallback
		}
	}
	u, err := url.Parse(next)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return fallback
	}
	return next
}

// maxFormBytes caps the size of a submitted form.
const maxFormBytes = 64 << 10

// form reads a posted form, refusing oversized bodies.
func form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		http.Error(w, "The form could not be read.", http.StatusBadRequest)
		return false
	}
	return true
}

// page writes a logged-out screen.
func (h *handler) page(w http.ResponseWriter, r *http.Request, status int, title string, body templ.Component) {
	h.write(w, r, status, title, body, false)
}

// write renders body inside the narrow or wide frame.
func (h *handler) write(w http.ResponseWriter, r *http.Request, status int, title string, body templ.Component, wide bool) {
	p := h.Page(r, title+" · "+h.SiteName)
	p.NoIndex = true
	frame := shell(p, h.SiteName, h.Home)
	if wide {
		frame = wideShell(p, h.SiteName, h.Home)
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	// Account screens are personal and carry single-use values.
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := frame.Render(templ.WithChildren(r.Context(), body), w); err != nil {
		h.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// tokenPage marks a response as one reached through an emailed link: the
// address holds a secret, so it must not travel on in a Referer header.
func tokenPage(w http.ResponseWriter) {
	w.Header().Set("Referrer-Policy", "no-referrer")
}

// redirect sends the browser to a path on this site after a POST.
func redirect(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// siteKey returns the Turnstile site key, or "" when the check is off.
func (h *handler) siteKey() string {
	if h.Turnstile.Enabled() {
		return h.Turnstile.SiteKey()
	}
	return ""
}

// botCheck verifies the form's Turnstile token. It returns "" when the
// visitor passed, or the message to show.
func (h *handler) botCheck(r *http.Request) (message string, status int) {
	if !h.Turnstile.Enabled() {
		return "", 0
	}
	err := h.Turnstile.Verify(r.Context(), r.PostFormValue(cloudflare.TurnstileField), web.ClientIPFrom(r.Context()))
	switch {
	case err == nil:
		return "", 0
	case errors.Is(err, cloudflare.ErrTurnstileUnavailable):
		return ui.T(r.Context(), "auth.bot_unavailable"), http.StatusServiceUnavailable
	}
	return ui.T(r.Context(), "auth.bot_failed"), http.StatusUnprocessableEntity
}

// weakMessage turns auth's password error into the visitor's language.
func weakMessage(r *http.Request, err error) string {
	reason := "auth.weak.other"
	switch text := err.Error(); {
	case strings.Contains(text, "at least"):
		reason = "auth.weak.short"
	case strings.Contains(text, "at most"):
		reason = "auth.weak.long"
	case strings.Contains(text, "email"):
		reason = "auth.weak.email"
	case strings.Contains(text, "commonly"):
		reason = "auth.weak.common"
	}
	return ui.T(r.Context(), "auth.weak_password", ui.T(r.Context(), reason))
}

// waitText describes a wait in whole minutes or seconds.
func waitText(d time.Duration) string {
	if d >= time.Minute {
		minutes := int((d + time.Minute - 1) / time.Minute)
		if minutes == 1 {
			return "1 minute"
		}
		return itoa(minutes) + " minutes"
	}
	seconds := int((d + time.Second - 1) / time.Second)
	if seconds <= 1 {
		return "1 second"
	}
	return itoa(seconds) + " seconds"
}

// itoa formats a small non-negative number.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [12]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

// failure writes the right response for an error no screen handles itself:
// 429 for a wait, 503 for anything else. It reports whether it wrote.
func (h *handler) failure(w http.ResponseWriter, r *http.Request, err error) bool {
	var tooMany *auth.TooManyAttemptsError
	switch {
	case err == nil:
		return false
	case errors.As(err, &tooMany):
		ratelimit.TooMany(w, r, tooMany.RetryAfter)
	default:
		if !errors.Is(err, auth.ErrUnavailable) {
			h.Log.Error("account request failed", "path", r.URL.Path, "error", err.Error())
		}
		ratelimit.Unavailable(w, r)
	}
	return true
}
