package authweb

import (
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// loggedIn sends a visitor who is already logged in away from a logged-out
// screen. It reports whether it did.
func (h *handler) loggedIn(w http.ResponseWriter, r *http.Request) bool {
	if auth.CurrentUser(r.Context()) == nil {
		return false
	}
	redirect(w, r, h.AfterLogin)
	return true
}

// formDefaults returns the view every form screen starts from.
func (h *handler) formDefaults(w http.ResponseWriter, r *http.Request) formView {
	return formView{Messages: web.TakeFlash(w, r), SiteKey: h.siteKey(), Google: h.Auth.GoogleEnabled(), Autofocus: true}
}

// ---- sign up

func (h *handler) signupForm(w http.ResponseWriter, r *http.Request) {
	if h.loggedIn(w, r) {
		return
	}
	h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.signup.title"), signupScreen(h.formDefaults(w, r)))
}

func (h *handler) signup(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	v := h.formDefaults(w, r)
	v.Email = strings.TrimSpace(r.PostFormValue("email"))
	title := ui.T(r.Context(), "auth.signup.title")
	if msg, status := h.botCheck(r); msg != "" {
		v.Error = msg
		h.page(w, r, status, title, signupScreen(v))
		return
	}
	err := h.Auth.SignUp(r.Context(), v.Email, h.Auth.MetaFrom(r))
	switch {
	case errors.Is(err, auth.ErrInvalidEmail):
		v.EmailError = ui.T(r.Context(), "auth.invalid_email")
		h.page(w, r, http.StatusUnprocessableEntity, title, signupScreen(v))
	case err != nil:
		h.failure(w, r, err)
	default:
		// The same answer whether or not the address has an account.
		redirect(w, r, pathSignupSent)
	}
}

func (h *handler) signupSent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h.page(w, r, http.StatusOK, ui.T(ctx, "auth.signup.sent.title"),
		messageScreen(ui.T(ctx, "auth.signup.sent.title"), ui.T(ctx, "auth.signup.sent.body"), ui.T(ctx, "auth.signup.sent.nomail"), pathLogin, ui.T(ctx, "auth.back_to_login")))
}

// badLink shows the screen for a link that no longer works.
func (h *handler) badLink(w http.ResponseWriter, r *http.Request, again string) {
	ctx := r.Context()
	h.page(w, r, http.StatusGone, ui.T(ctx, "auth.badlink.title"),
		messageScreen(ui.T(ctx, "auth.badlink.title"), ui.T(ctx, "auth.badlink.body"), "", again, ui.T(ctx, "auth.badlink.again")))
}

// verifyForm is the page a sign-up link opens. The link proves the address;
// the person chooses the password here. Looking at the page does not use the
// link.
func (h *handler) verifyForm(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	token := r.URL.Query().Get("token")
	email, err := h.Auth.SignUpEmail(r.Context(), token)
	switch {
	case errors.Is(err, auth.ErrInvalidToken):
		h.badLink(w, r, pathSignup)
	case err != nil:
		h.failure(w, r, err)
	default:
		v := formView{Token: token, Email: email, Autofocus: true}
		h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.verify.title"), setPasswordScreen(v))
	}
}

func (h *handler) verify(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	if !form(w, r) {
		return
	}
	token := r.PostFormValue("token")
	err := h.Auth.VerifySignUp(r.Context(), token, r.PostFormValue("password"), h.Auth.MetaFrom(r))
	switch {
	case errors.Is(err, auth.ErrWeakPassword):
		// The link is still good; show the form again with what to fix.
		email, emailErr := h.Auth.SignUpEmail(r.Context(), token)
		if emailErr != nil {
			h.badLink(w, r, pathSignup)
			return
		}
		v := formView{Token: token, Email: email, PasswordError: weakMessage(r, err), Autofocus: true}
		h.page(w, r, http.StatusUnprocessableEntity, ui.T(r.Context(), "auth.verify.title"), setPasswordScreen(v))
	case errors.Is(err, auth.ErrInvalidToken):
		h.badLink(w, r, pathSignup)
	case err != nil:
		h.failure(w, r, err)
	default:
		notify(w, r, "verified")
		redirect(w, r, pathLogin)
	}
}

// ---- log in and out

func (h *handler) loginForm(w http.ResponseWriter, r *http.Request) {
	if h.loggedIn(w, r) {
		return
	}
	v := h.formDefaults(w, r)
	v.Next = safeNext(r.URL.Query().Get("next"), "")
	h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.login.title"), loginScreen(v))
}

func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	ctx := r.Context()
	v := h.formDefaults(w, r)
	v.Email = strings.TrimSpace(r.PostFormValue("email"))
	v.Next = safeNext(r.PostFormValue("next"), "")
	title := ui.T(ctx, "auth.login.title")
	if msg, status := h.botCheck(r); msg != "" {
		v.Error = msg
		h.page(w, r, status, title, loginScreen(v))
		return
	}
	res, err := h.Auth.Login(ctx, v.Email, r.PostFormValue("password"), h.Auth.MetaFrom(r))
	var tooMany *auth.TooManyAttemptsError
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		// One message and one status for a wrong address and a wrong
		// password alike.
		v.Error = ui.T(ctx, "auth.login.failed")
		h.page(w, r, http.StatusUnauthorized, title, loginScreen(v))
		return
	case errors.As(err, &tooMany):
		v.Error = ui.T(ctx, "auth.too_many", waitText(tooMany.RetryAfter))
		w.Header().Set("Retry-After", itoa(int(tooMany.RetryAfter.Seconds())+1))
		h.page(w, r, http.StatusTooManyRequests, title, loginScreen(v))
		return
	case errors.Is(err, auth.ErrSuspended):
		v.Error = ui.T(ctx, "auth.login.suspended")
		h.page(w, r, http.StatusForbidden, title, loginScreen(v))
		return
	case err != nil:
		h.failure(w, r, err)
		return
	}
	h.startBrowserSession(w, r, res)
	redirect(w, r, safeNext(v.Next, h.AfterLogin))
}

// startBrowserSession stores a successful login in the browser: it ends any
// session the browser was still carrying, then sets the new session cookie
// and, for a browser not seen before, the device cookie.
func (h *handler) startBrowserSession(w http.ResponseWriter, r *http.Request, res auth.LoginResult) {
	if old := h.Auth.SessionToken(r); old != "" && old != res.SessionToken {
		_ = h.Auth.Logout(r.Context(), old, h.Auth.MetaFrom(r))
	}
	h.Auth.SetSession(w, res.SessionToken)
	if res.DeviceToken != "" {
		h.Auth.SetDevice(w, res.DeviceToken)
	}
}

func (h *handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.Auth.Logout(r.Context(), h.Auth.SessionToken(r), h.Auth.MetaFrom(r)); err != nil {
		h.failure(w, r, err)
		return
	}
	h.Auth.ClearSession(w)
	notify(w, r, "logged-out")
	redirect(w, r, pathLogin)
}

// ---- forgot and reset

func (h *handler) forgotForm(w http.ResponseWriter, r *http.Request) {
	h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.forgot.title"), forgotScreen(h.formDefaults(w, r)))
}

func (h *handler) forgot(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	v := h.formDefaults(w, r)
	v.Email = strings.TrimSpace(r.PostFormValue("email"))
	if msg, status := h.botCheck(r); msg != "" {
		v.Error = msg
		h.page(w, r, status, ui.T(r.Context(), "auth.forgot.title"), forgotScreen(v))
		return
	}
	if err := h.Auth.RequestPasswordReset(r.Context(), v.Email, h.Auth.MetaFrom(r)); err != nil {
		h.failure(w, r, err)
		return
	}
	// The same answer for every address, even one that is not an address.
	redirect(w, r, pathForgotSent)
}

func (h *handler) forgotSent(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	h.page(w, r, http.StatusOK, ui.T(ctx, "auth.forgot.sent.title"),
		messageScreen(ui.T(ctx, "auth.forgot.sent.title"), ui.T(ctx, "auth.forgot.sent.body"), "", pathLogin, ui.T(ctx, "auth.back_to_login")))
}

func (h *handler) resetForm(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	v := formView{Token: r.URL.Query().Get("token"), Autofocus: true}
	h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.reset.title"), resetScreen(v))
}

func (h *handler) reset(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	if !form(w, r) {
		return
	}
	v := formView{Token: r.PostFormValue("token"), Autofocus: true}
	err := h.Auth.ResetPassword(r.Context(), v.Token, r.PostFormValue("password"), h.Auth.MetaFrom(r))
	switch {
	case errors.Is(err, auth.ErrWeakPassword):
		v.PasswordError = weakMessage(r, err)
		h.page(w, r, http.StatusUnprocessableEntity, ui.T(r.Context(), "auth.reset.title"), resetScreen(v))
	case errors.Is(err, auth.ErrInvalidToken):
		h.badLink(w, r, pathForgot)
	case err != nil:
		h.failure(w, r, err)
	default:
		h.Auth.ClearSession(w)
		notify(w, r, "reset")
		redirect(w, r, pathLogin)
	}
}

// ---- the account page

// deviceLabel turns a User-Agent header into "Browser on System".
func deviceLabel(r *http.Request, ua string) string {
	browser, system := "", ""
	switch {
	case strings.Contains(ua, "Edg/"):
		browser = "Edge"
	case strings.Contains(ua, "OPR/"), strings.Contains(ua, "Opera"):
		browser = "Opera"
	case strings.Contains(ua, "Firefox/"):
		browser = "Firefox"
	case strings.Contains(ua, "Chrome/"):
		browser = "Chrome"
	case strings.Contains(ua, "Safari/"):
		browser = "Safari"
	}
	switch {
	case strings.Contains(ua, "iPhone"), strings.Contains(ua, "iPad"):
		system = "iOS"
	case strings.Contains(ua, "Android"):
		system = "Android"
	case strings.Contains(ua, "Windows"):
		system = "Windows"
	case strings.Contains(ua, "Mac OS X"), strings.Contains(ua, "Macintosh"):
		system = "macOS"
	case strings.Contains(ua, "Linux"):
		system = "Linux"
	}
	switch {
	case browser != "" && system != "":
		return ui.T(r.Context(), "auth.device.on", browser, system)
	case browser != "":
		return browser
	case system != "":
		return system
	}
	return ui.T(r.Context(), "auth.device.unknown")
}

// accountData gathers what the account page shows.
func (h *handler) accountData(w http.ResponseWriter, r *http.Request) (accountView, error) {
	u := auth.CurrentUser(r.Context())
	v := accountView{Messages: web.TakeFlash(w, r), Email: u.Email, HasPassword: u.HasPassword}
	sessions, err := h.Auth.Sessions(r.Context(), u, h.Auth.SessionToken(r))
	if err != nil {
		return v, err
	}
	for _, s := range sessions {
		v.Sessions = append(v.Sessions, sessionView{
			ID:      s.ID,
			Device:  deviceLabel(r, s.UserAgent),
			Last:    s.LastSeen.UTC().Format("2 Jan 2006 15:04 UTC"),
			IP:      s.IP,
			Current: s.Current,
		})
	}
	return v, nil
}

// showAccount renders the account page with the changes fn makes to it.
func (h *handler) showAccount(w http.ResponseWriter, r *http.Request, status int, fn func(*accountView)) {
	v, err := h.accountData(w, r)
	if h.failure(w, r, err) {
		return
	}
	if fn != nil {
		fn(&v)
	}
	h.write(w, r, status, ui.T(r.Context(), "auth.account.title"), accountScreen(v), true)
}

func (h *handler) account(w http.ResponseWriter, r *http.Request) {
	h.showAccount(w, r, http.StatusOK, nil)
}

// needsConfirm sends the visitor to confirm it is them when an action needs
// a recent login. It reports whether it did.
func (h *handler) needsConfirm(w http.ResponseWriter, r *http.Request, err error) bool {
	if !errors.Is(err, auth.ErrRecentAuthRequired) {
		return false
	}
	redirect(w, r, pathConfirm+"?next="+url.QueryEscape(pathAccount))
	return true
}

func (h *handler) confirmForm(w http.ResponseWriter, r *http.Request) {
	v := h.formDefaults(w, r)
	v.Next = safeNext(r.URL.Query().Get("next"), pathAccount)
	h.page(w, r, http.StatusOK, ui.T(r.Context(), "auth.confirm.title"), confirmIdentityScreen(v, auth.CurrentUser(r.Context()).HasPassword))
}

func (h *handler) confirm(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	ctx := r.Context()
	v := h.formDefaults(w, r)
	v.Next = safeNext(r.PostFormValue("next"), pathAccount)
	title := ui.T(ctx, "auth.confirm.title")
	fresh, err := h.Auth.ConfirmIdentity(ctx, h.Auth.SessionToken(r), r.PostFormValue("password"), h.Auth.MetaFrom(r))
	var tooMany *auth.TooManyAttemptsError
	switch {
	case errors.Is(err, auth.ErrInvalidCredentials):
		v.PasswordError = ui.T(ctx, "auth.confirm.failed")
		h.page(w, r, http.StatusUnauthorized, title, confirmIdentityScreen(v, auth.CurrentUser(ctx).HasPassword))
	case errors.As(err, &tooMany):
		v.Error = ui.T(ctx, "auth.too_many", waitText(tooMany.RetryAfter))
		h.page(w, r, http.StatusTooManyRequests, title, confirmIdentityScreen(v, true))
	case err != nil:
		h.failure(w, r, err)
	default:
		h.Auth.SetSession(w, fresh)
		notify(w, r, "confirmed")
		redirect(w, r, v.Next)
	}
}

func (h *handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	fresh, err := h.Auth.ChangePassword(r.Context(), h.Auth.SessionToken(r), r.PostFormValue("password"), h.Auth.MetaFrom(r))
	switch {
	case h.needsConfirm(w, r, err):
	case errors.Is(err, auth.ErrWeakPassword):
		h.showAccount(w, r, http.StatusUnprocessableEntity, func(v *accountView) { v.PasswordError = weakMessage(r, err) })
	case err != nil:
		h.failure(w, r, err)
	default:
		h.Auth.SetSession(w, fresh)
		notify(w, r, "password-changed")
		redirect(w, r, pathAccount)
	}
}

func (h *handler) changeEmail(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	email := strings.TrimSpace(r.PostFormValue("email"))
	err := h.Auth.RequestEmailChange(r.Context(), h.Auth.SessionToken(r), email, h.Auth.MetaFrom(r))
	switch {
	case h.needsConfirm(w, r, err):
	case errors.Is(err, auth.ErrInvalidEmail):
		h.showAccount(w, r, http.StatusUnprocessableEntity, func(v *accountView) {
			v.NewEmail = email
			v.EmailError = ui.T(r.Context(), "auth.invalid_email")
			if strings.EqualFold(email, v.Email) {
				v.EmailError = ui.T(r.Context(), "auth.account.email.same")
			}
		})
	case err != nil:
		h.failure(w, r, err)
	default:
		// The same answer whether the new address is free or taken.
		notify(w, r, "email-sent")
		redirect(w, r, pathAccount)
	}
}

func (h *handler) emailConfirmForm(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	ctx := r.Context()
	h.page(w, r, http.StatusOK, ui.T(ctx, "auth.emailconfirm.title"),
		confirmScreen(ui.T(ctx, "auth.emailconfirm.title"), ui.T(ctx, "auth.emailconfirm.body"), ui.T(ctx, "auth.emailconfirm.submit"), pathEmailConfirm, r.URL.Query().Get("token")))
}

func (h *handler) emailConfirm(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	if !form(w, r) {
		return
	}
	// The link alone is not enough: the request must come from a live
	// session of the same account (the route requires a login).
	err := h.Auth.ConfirmEmailChange(r.Context(), h.Auth.SessionToken(r), r.PostFormValue("token"), h.Auth.MetaFrom(r))
	switch {
	case errors.Is(err, auth.ErrInvalidToken):
		h.badLink(w, r, pathAccount)
	case err != nil:
		h.failure(w, r, err)
	default:
		notify(w, r, "email-changed")
		redirect(w, r, pathAccount)
	}
}

func (h *handler) endSession(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	if err := h.Auth.EndSession(r.Context(), auth.CurrentUser(r.Context()), r.PostFormValue("id"), h.Auth.MetaFrom(r)); h.failure(w, r, err) {
		return
	}
	notify(w, r, "session-ended")
	redirect(w, r, pathAccount)
}

func (h *handler) endOtherSessions(w http.ResponseWriter, r *http.Request) {
	if err := h.Auth.EndOtherSessions(r.Context(), auth.CurrentUser(r.Context()), h.Auth.SessionToken(r), h.Auth.MetaFrom(r)); h.failure(w, r, err) {
		return
	}
	notify(w, r, "others-ended")
	redirect(w, r, pathAccount)
}

func (h *handler) deleteAccount(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	if r.PostFormValue("confirm") != "DELETE" {
		h.showAccount(w, r, http.StatusUnprocessableEntity, func(v *accountView) {
			v.DeleteError = ui.T(r.Context(), "auth.account.delete.mismatch")
		})
		return
	}
	err := h.Auth.DeleteAccount(r.Context(), h.Auth.SessionToken(r), h.Auth.MetaFrom(r))
	switch {
	case h.needsConfirm(w, r, err):
	case err != nil:
		h.failure(w, r, err)
	default:
		h.Auth.ClearSession(w)
		notify(w, r, "deleted")
		redirect(w, r, pathLogin)
	}
}

// ---- Google

// The cookie that holds the state of a Google login in progress. Like the
// session cookie it carries the __Host- prefix, so a sibling subdomain
// cannot plant a state of its own and steer the login; the plain name is
// used only in development over plain HTTP.
const (
	googleStateCookie         = "__Host-keel_google_state"
	googleStateCookieInsecure = "keel_google_state"
)

// stateCookieName returns the name of the Google state cookie.
func (h *handler) stateCookieName() string {
	if h.Auth.CookiesSecure() {
		return googleStateCookie
	}
	return googleStateCookieInsecure
}

// stateCookie builds the short-lived cookie that ties a Google login to the
// browser that started it.
func (h *handler) stateCookie(r *http.Request, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     h.stateCookieName(),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   h.Auth.CookiesSecure(),
		HttpOnly: true,
		// Lax, not Strict: the cookie must come back on the redirect from
		// Google, which is a cross-site navigation.
		SameSite: http.SameSiteLaxMode,
	}
}

func (h *handler) googleStart(w http.ResponseWriter, r *http.Request) {
	authURL, state, err := h.Auth.GoogleStart(r.Context())
	if h.failure(w, r, err) {
		return
	}
	http.SetCookie(w, h.stateCookie(r, state, int((10*time.Minute).Seconds())))
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, authURL, http.StatusFound)
}

func (h *handler) googleCallback(w http.ResponseWriter, r *http.Request) {
	tokenPage(w)
	cookie := ""
	if c, err := r.Cookie(h.stateCookieName()); err == nil {
		cookie = c.Value
	}
	http.SetCookie(w, h.stateCookie(r, "", -1))
	q := r.URL.Query()
	wasLoggedIn := auth.CurrentUser(r.Context()) != nil
	res, err := h.Auth.GoogleCallback(r.Context(), cookie, q.Get("state"), q.Get("code"), h.Auth.MetaFrom(r), h.Auth.SessionToken(r))
	switch {
	case errors.Is(err, auth.ErrGoogleUnverified):
		notify(w, r, "google-unverified")
		redirect(w, r, pathLogin)
	case errors.Is(err, auth.ErrGoogleConflict):
		notify(w, r, "google-existing")
		redirect(w, r, pathLogin)
	case errors.Is(err, auth.ErrSuspended):
		notify(w, r, "suspended")
		redirect(w, r, pathLogin)
	case errors.Is(err, auth.ErrInvalidToken):
		notify(w, r, "google-failed")
		redirect(w, r, pathLogin)
	case err != nil:
		h.failure(w, r, err)
	default:
		h.startBrowserSession(w, r, res)
		if wasLoggedIn && res.DeviceToken == "" {
			// A "confirm it's you" round trip: back to the account page.
			notify(w, r, "confirmed")
			redirect(w, r, pathAccount)
			return
		}
		redirect(w, r, h.AfterLogin)
	}
}
