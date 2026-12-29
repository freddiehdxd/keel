package auth

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/web"
)

// Cookie names. The __Host- prefix makes browsers accept the cookie only
// over HTTPS, only for this exact host and only with Path=/, so a sibling
// subdomain or a plain-HTTP page can never set or overwrite it. Browsers
// refuse __Host- cookies without the Secure flag, so development over plain
// HTTP uses the names without the prefix.
const (
	sessionCookie         = "__Host-keel_session"
	deviceCookie          = "__Host-keel_device"
	pendingCookie         = "__Host-keel_login"
	sessionCookieInsecure = "keel_session"
	deviceCookieInsecure  = "keel_device"
	pendingCookieInsecure = "keel_login"
)

// deviceCookieLife is how long a browser keeps its device cookie.
const deviceCookieLife = 365 * 24 * 60 * 60

// SessionCookieName returns the name of the session cookie.
func (s *Service) SessionCookieName() string {
	if s.opts.Insecure {
		return sessionCookieInsecure
	}
	return sessionCookie
}

// CookiesSecure reports whether cookies carry the Secure flag and the
// __Host- prefix. It is false only in a development build on plain HTTP.
// Packages that set cookies of their own alongside the session follow it.
func (s *Service) CookiesSecure() bool { return !s.opts.Insecure }

// DeviceCookieName returns the name of the device cookie.
func (s *Service) DeviceCookieName() string {
	if s.opts.Insecure {
		return deviceCookieInsecure
	}
	return deviceCookie
}

// cookie builds a cookie with the flags every Keel cookie has: HttpOnly so
// scripts cannot read it, SameSite=Lax so other sites' requests do not carry
// it, Secure unless running insecurely in development, and no Domain so it
// belongs to this host alone.
func (s *Service) cookie(name, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     name,
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   !s.opts.Insecure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// SetSession sets the session cookie to a token from Login.
func (s *Service) SetSession(w http.ResponseWriter, token string) {
	http.SetCookie(w, s.cookie(s.SessionCookieName(), token, int(s.opts.MaxLifetime.Seconds())))
}

// ClearSession removes the session cookie.
func (s *Service) ClearSession(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(s.SessionCookieName(), "", -1))
}

// SetDevice sets the device cookie to LoginResult.DeviceToken. Call it only
// when that token is not empty.
func (s *Service) SetDevice(w http.ResponseWriter, token string) {
	http.SetCookie(w, s.cookie(s.DeviceCookieName(), token, deviceCookieLife))
}

// PendingLoginCookieName returns the name of the cookie that holds a login
// between its first and second step.
func (s *Service) PendingLoginCookieName() string {
	if s.opts.Insecure {
		return pendingCookieInsecure
	}
	return pendingCookie
}

// SetPendingLogin stores LoginResult.PendingToken in its own cookie while
// the visitor is asked for their code. The cookie lasts five minutes, like
// the token. It is not the session cookie and logs nobody in.
func (s *Service) SetPendingLogin(w http.ResponseWriter, token string) {
	http.SetCookie(w, s.cookie(s.PendingLoginCookieName(), token, int(pendingLoginLife.Seconds())))
}

// ClearPendingLogin removes the pending-login cookie.
func (s *Service) ClearPendingLogin(w http.ResponseWriter) {
	http.SetCookie(w, s.cookie(s.PendingLoginCookieName(), "", -1))
}

// PendingLoginToken returns the request's pending-login cookie value, or "".
func (s *Service) PendingLoginToken(r *http.Request) string {
	if c, err := r.Cookie(s.PendingLoginCookieName()); err == nil {
		return c.Value
	}
	return ""
}

// SessionToken returns the request's session cookie value, or "".
func (s *Service) SessionToken(r *http.Request) string {
	if c, err := r.Cookie(s.SessionCookieName()); err == nil {
		return c.Value
	}
	return ""
}

// MetaFrom gathers what the flows want to know about a request: the client
// IP (web.ClientIP must have run), the User-Agent and the device cookie.
func (s *Service) MetaFrom(r *http.Request) Meta {
	m := Meta{IP: web.ClientIPFrom(r.Context()), UserAgent: r.UserAgent()}
	if c, err := r.Cookie(s.DeviceCookieName()); err == nil {
		m.Device = c.Value
	}
	return m
}

// userKey and sessionKeyCtx are the context keys for the current user and
// session.
type (
	userKey       struct{}
	sessionKeyCtx struct{}
)

// CurrentUser returns the logged-in account, or nil. LoadUser must have run.
func CurrentUser(ctx context.Context) *User {
	u, _ := ctx.Value(userKey{}).(*User)
	return u
}

// CurrentSession returns the session of the logged-in account, or nil.
func CurrentSession(ctx context.Context) *Session {
	sess, _ := ctx.Value(sessionKeyCtx{}).(*Session)
	return sess
}

// withUser returns ctx carrying the account and session.
func withUser(ctx context.Context, sess *Session, u *User) context.Context {
	return context.WithValue(context.WithValue(ctx, userKey{}, u), sessionKeyCtx{}, sess)
}

// LoadUser reads the session cookie and, when it names a live session, puts
// the account and session in the request context for CurrentUser and
// CurrentSession, and marks the response "no-store". It never blocks a
// request for being logged out; use RequireLogin for that. A cookie that no
// longer names a session is cleared.
// If the session store cannot be reached, a request that carries a session
// cookie gets a 503: showing a logged-in person the logged-out site would be
// wrong, and so would trusting the cookie unchecked.
func (s *Service) LoadUser(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		token := s.SessionToken(r)
		if token == "" {
			next.ServeHTTP(w, r)
			return
		}
		sess, u, err := s.Authenticate(r.Context(), token)
		switch {
		case err == nil:
			// Whatever is rendered for a logged-in person is personal. Mark
			// it uncacheable by default, so that a shared cache can never
			// hand it to someone else; a handler that knows better may
			// replace the header.
			w.Header().Set("Cache-Control", "no-store")
			r = r.WithContext(withUser(r.Context(), sess, u))
		case errors.Is(err, ErrNoSession):
			s.ClearSession(w)
		default:
			w.Header().Set("Retry-After", "5")
			web.Error(w, r, http.StatusServiceUnavailable)
			return
		}
		next.ServeHTTP(w, r)
	})
}

// RequireLogin lets a request through only when someone is logged in.
// Otherwise the browser is sent to loginPath with a "next" parameter holding
// the page it wanted, so it can return after logging in (for GET requests
// only). An htmx request gets a 401 with an HX-Redirect header instead,
// because htmx would otherwise swap the login page into a corner of the
// current one. Pages behind it are marked "no-store" so shared caches and
// the back button do not keep them. LoadUser must run first.
func (s *Service) RequireLogin(loginPath string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			if CurrentUser(r.Context()) != nil {
				next.ServeHTTP(w, r)
				return
			}
			if web.IsHTMX(r) {
				web.HXRedirect(w, loginPath)
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			target := loginPath
			if r.Method == http.MethodGet || r.Method == http.MethodHead {
				target += "?next=" + url.QueryEscape(r.URL.RequestURI())
			}
			http.Redirect(w, r, target, http.StatusSeeOther)
		})
	}
}

// RequireRole lets a request through only when the logged-in account has the
// role. Anyone else, including nobody, gets a 403. Use it inside
// RequireLogin so that logged-out visitors are sent to log in first. An
// admin acting as another account never passes for RoleAdmin.
func RequireRole(role Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if u := CurrentUser(r.Context()); u != nil && u.Role == role && !(role == RoleAdmin && IsActing(r.Context())) {
				next.ServeHTTP(w, r)
				return
			}
			web.Error(w, r, http.StatusForbidden)
		})
	}
}

// sendTo sends the browser to a path on this site from middleware. An htmx
// request gets the status with an HX-Redirect header instead, because htmx
// would otherwise swap the page it is sent to into a corner of the current
// one.
func sendTo(w http.ResponseWriter, r *http.Request, path string, htmxStatus int) {
	w.Header().Set("Cache-Control", "no-store")
	if web.IsHTMX(r) {
		web.HXRedirect(w, path)
		w.WriteHeader(htmxStatus)
		return
	}
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// returnPath is the page to come back to after a detour from middleware:
// the page asked for, for a GET; otherwise the page the form was on, when
// the browser says which and it is on this site. It returns "" when there is
// none.
func returnPath(r *http.Request) string {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return r.URL.RequestURI()
	}
	ref, err := url.Parse(r.Referer())
	if err != nil || ref.Host == "" || ref.Host != r.Host || !strings.HasPrefix(ref.Path, "/") || strings.HasPrefix(ref.Path, "//") {
		return ""
	}
	return ref.RequestURI()
}

// logInAgain ends the request's session and sends the browser back to where
// it was, where RequireLogin then asks for a fresh login.
func (s *Service) logInAgain(w http.ResponseWriter, r *http.Request, fallback string) {
	if err := s.Logout(r.Context(), s.SessionToken(r), s.MetaFrom(r)); err != nil {
		w.Header().Set("Retry-After", "5")
		web.Error(w, r, http.StatusServiceUnavailable)
		return
	}
	s.ClearSession(w)
	target := returnPath(r)
	if target == "" {
		target = fallback
	}
	sendTo(w, r, target, http.StatusUnauthorized)
}

// RequireTwoFactor lets a request through only when its session passed
// two-factor login (Session.TwoFactor). Use it inside RequireLogin, for the
// parts of a site that must not open on a password alone, such as an admin
// panel.
//
// An account that has not set two-factor up is sent to setupPath to do so.
// An account that has it, on a session that did not pass it, is logged out
// and sent to log in again. An admin acting as another account gets a 403,
// and so does a request with nobody logged in. Pages behind it are marked
// "no-store".
func (s *Service) RequireTwoFactor(setupPath string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			u, sess := CurrentUser(r.Context()), CurrentSession(r.Context())
			switch {
			case u == nil || sess == nil || sess.ActingAdmin != 0:
				web.Error(w, r, http.StatusForbidden)
			case sess.TwoFactor && u.TwoFactor:
				next.ServeHTTP(w, r)
			case u.TwoFactor:
				s.logInAgain(w, r, setupPath)
			default:
				sendTo(w, r, setupPath, http.StatusForbidden)
			}
		})
	}
}

// RequireFresh lets a request through only when its session is young and its
// owner proved who they are a short while ago. Use it inside RequireLogin,
// for an admin panel.
//
// A session that began more than maxAge ago is ended and the browser is
// sent to log in again: confirming identity does not make a session
// younger. A session whose last proof of identity (login, or the confirm
// screen) is older than recent is sent to confirmPath with a "next"
// parameter holding the page to return to; authweb's confirm screen is
// authweb.ConfirmPath. An admin acting as another account gets a 403, and so
// does a request with nobody logged in. Pages behind it are marked
// "no-store".
func (s *Service) RequireFresh(maxAge, recent time.Duration, confirmPath string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			sess := CurrentSession(r.Context())
			now := s.now()
			switch {
			case sess == nil || sess.ActingAdmin != 0:
				web.Error(w, r, http.StatusForbidden)
			case now.Sub(sess.CreatedAt) > maxAge:
				s.logInAgain(w, r, confirmPath)
			case now.Sub(sess.AuthAt) > recent:
				target := confirmPath
				if back := returnPath(r); back != "" {
					target += "?next=" + url.QueryEscape(back)
				}
				sendTo(w, r, target, http.StatusForbidden)
			default:
				next.ServeHTTP(w, r)
			}
		})
	}
}
