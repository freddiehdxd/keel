package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"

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
	sessionCookieInsecure = "keel_session"
	deviceCookieInsecure  = "keel_device"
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
			h := w.Header()
			h.Set("Content-Type", "text/plain; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			h.Set("Retry-After", "5")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = io.WriteString(w, "The service is temporarily unavailable. Please try again shortly.\n")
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
// RequireLogin so that logged-out visitors are sent to log in first.
func RequireRole(role Role) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if u := CurrentUser(r.Context()); u != nil && u.Role == role {
				next.ServeHTTP(w, r)
				return
			}
			h := w.Header()
			h.Set("Content-Type", "text/plain; charset=utf-8")
			h.Set("Cache-Control", "no-store")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, "You do not have access to this page.\n")
		})
	}
}
