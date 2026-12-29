// Package authweb is the web face of the auth package: the sign-up, log-in,
// two-step login, password-reset and account screens, their handlers, and
// the account emails. A site mounts it in a few lines:
//
//	r.Use(authService.LoadUser)
//	authweb.Mount(r, authweb.Config{Auth: authService, ...})
//
// The forms are ordinary POST forms and Keel's own part needs no JavaScript.
// The Turnstile widget does, so when Turnstile is on, the sign-up, log-in and
// reset forms need JavaScript.
package authweb

import (
	"context"
	"errors"
	"io"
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
	pathLoginCode        = "/login/code"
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
	pathTwoFactor        = "/account/two-factor"
	pathTwoFactorOff     = "/account/two-factor/off"
	pathRecoveryCodes    = "/account/two-factor/recovery-codes"
	pathGoogleStart      = "/auth/google/start"
	pathGoogleCallback   = "/auth/google/callback"
)

// LoginPath is where a visitor logs in. Pass it to auth.RequireLogin.
const LoginPath = pathLogin

// GoogleCallbackPath is the path to register with Google as the redirect
// address, after the site's own address.
const GoogleCallbackPath = pathGoogleCallback

// TwoFactorPath is the screen where an account sets up two-step login. Pass
// it to auth's RequireTwoFactor.
const TwoFactorPath = pathTwoFactor

// ConfirmPath is the screen that asks a logged-in person for their password
// again. Pass it to auth's RequireFresh. It takes a "next" parameter with
// the page to return to.
const ConfirmPath = pathConfirm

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
	// ResolveUsername opts the login form into accepting a username or
	// email. It runs after the IP and bot checks. Return the account email
	// for a known username, or "", nil to use the input as an email.
	// The resolved address is never put back into the form.
	ResolveUsername func(ctx context.Context, username string) (string, error)
	// Home is where the site's name links to and where a visitor lands after
	// logging out. Default "/".
	Home string
	// Layout puts the account screen inside the site's own frame, usually
	// its ui.Shell, so the account page has the site's navigation. It
	// returns the whole document for content. Nil means a plain page with
	// the site's name on top. The centred screens (sign up, log in, reset)
	// always use their own.
	Layout func(r *http.Request, p ui.Page, content templ.Component) templ.Component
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
	// The screens tell the visitor what happened through one-time messages.
	// The site normally mounts web.Flash for all its pages; wrapping these
	// routes as well is harmless and lets them work without that.
	flash := web.Flash(c.Auth.CookiesSecure())
	get := func(pattern string, fn http.HandlerFunc) { r.Method(http.MethodGet, pattern, flash(fn)) }
	post := func(pattern string, fn http.HandlerFunc) { r.Method(http.MethodPost, pattern, flash(fn)) }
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
	// The second login step, for accounts with two-step login. It is always
	// mounted: such accounts are asked for their code whatever the site's
	// settings are now.
	get(pathLoginCode, h.loginCodeForm)
	post(pathLoginCode, limited("login-code", 10, time.Minute, h.loginCode))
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
	get(pathTwoFactor, member(h.twoFactorForm))
	post(pathTwoFactor, member(limited("two-factor", 20, time.Hour, h.twoFactorConfirm)))
	post(pathTwoFactorOff, member(h.twoFactorOff))
	post(pathRecoveryCodes, member(limited("recovery-codes", 10, time.Hour, h.recoveryCodes)))

	if c.Auth.GoogleEnabled() {
		get(pathGoogleStart, limited("google", 30, time.Hour, h.googleStart))
		get(pathGoogleCallback, h.googleCallback)
	}
}

// formView is what the logged-out form screens show.
type formView struct {
	AllowUsername bool
	Messages      []web.Message
	Error         string
	Email         string
	EmailError    string
	PasswordError string
	Next          string
	Token         string
	SiteKey       string
	Google        bool
	// Autofocus puts the cursor in the form's first field. Leave it off
	// where the form is not the main thing on the page.
	Autofocus bool
}

// codeView is what the second login step shows.
type codeView struct {
	Messages []web.Message
	Error    string
	// CodeError is the problem with the code that was entered.
	CodeError string
	Next      string
	// Recovery shows the field for a recovery code instead of the one for a
	// code from the app.
	Recovery bool
	SiteName string
}

// sessionView is one row of the session list.
type sessionView struct {
	ID, Device, Last, IP string
	Current              bool
	// Support marks a session that a member of the site's staff is using to
	// act as the account.
	Support bool
}

// accountView is what the account page shows.
type accountView struct {
	Messages      []web.Message
	Error         string
	Email         string
	NewEmail      string
	HasPassword   bool
	Sessions      []sessionView
	EmailError    string
	PasswordError string
	DeleteError   string
	// TwoFactorAvailable says whether the site offers two-step login.
	TwoFactorAvailable bool
	// TwoFactor says whether the account has it on, and RecoveryLeft how
	// many recovery codes are unused.
	TwoFactor    bool
	RecoveryLeft int
}

// setupView is what the two-step login set-up screen shows.
type setupView struct {
	Messages []web.Message
	// QR is the code to scan and ViewBox its SVG viewBox.
	QR      auth.QR
	ViewBox string
	// Secret is the key to type by hand, in groups of four.
	Secret    string
	CodeError string
}

// notices are the one-time messages the account screens show after an
// action, by name.
var notices = map[string]struct {
	kind web.MessageKind
	key  string
}{
	"verified":          {web.KindSuccess, "auth.notice.verified"},
	"reset":             {web.KindSuccess, "auth.notice.reset"},
	"google-failed":     {web.KindError, "auth.notice.google_failed"},
	"google-unverified": {web.KindError, "auth.notice.google_unverified"},
	"google-existing":   {web.KindError, "auth.notice.google_existing"},
	"logged-out":        {web.KindNotice, "auth.notice.logged_out"},
	"deleted":           {web.KindNotice, "auth.notice.deleted"},
	"email-sent":        {web.KindSuccess, "auth.notice.email_sent"},
	"email-changed":     {web.KindSuccess, "auth.notice.email_changed"},
	"password-changed":  {web.KindSuccess, "auth.notice.password_changed"},
	"session-ended":     {web.KindSuccess, "auth.notice.session_ended"},
	"others-ended":      {web.KindSuccess, "auth.notice.others_ended"},
	"confirmed":         {web.KindSuccess, "auth.notice.confirmed"},
	"suspended":         {web.KindError, "auth.login.suspended"},
	"login-expired":     {web.KindNotice, "auth.notice.login_expired"},
	"two-factor-off":    {web.KindSuccess, "auth.notice.twofactor_off"},
	"two-factor-on":     {web.KindNotice, "auth.notice.twofactor_already"},
	"acting":            {web.KindError, "auth.notice.acting"},
}

// notify queues one of the notices for the next page the visitor sees. It
// travels in the flash cookie, not in the address, so it shows once and
// nobody can make the site say it by sending a link.
func notify(w http.ResponseWriter, r *http.Request, name string) {
	if n, ok := notices[name]; ok {
		web.Notify(w, r, n.kind, ui.T(r.Context(), n.key))
	}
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
	var doc templ.Component
	switch {
	case wide && h.Layout != nil:
		doc = h.Layout(r, p, body)
	case wide:
		doc = within(wideShell(p, h.SiteName, h.Home), body)
	default:
		doc = within(shell(p, h.SiteName, h.Home), body)
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	// Account screens are personal and carry single-use values.
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := doc.Render(r.Context(), w); err != nil {
		h.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// within returns frame with body as its children.
func within(frame, body templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return frame.Render(templ.WithChildren(ctx, body), w)
	})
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
// 429 for a wait, back to the account page for something an admin acting as
// the account may not do, 503 for anything else. It reports whether it
// wrote.
func (h *handler) failure(w http.ResponseWriter, r *http.Request, err error) bool {
	var tooMany *auth.TooManyAttemptsError
	switch {
	case err == nil:
		return false
	case errors.As(err, &tooMany):
		ratelimit.TooMany(w, r, tooMany.RetryAfter)
	case errors.Is(err, auth.ErrActing):
		notify(w, r, "acting")
		redirect(w, r, pathAccount)
	default:
		if !errors.Is(err, auth.ErrUnavailable) {
			h.Log.Error("account request failed", "path", r.URL.Path, "error", err.Error())
		}
		ratelimit.Unavailable(w, r)
	}
	return true
}
