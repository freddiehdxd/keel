package auth

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/web"
)

func cookieNamed(rec *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func TestCookiesAreLockedDown(t *testing.T) {
	w := newWorld(t)
	rec := httptest.NewRecorder()
	w.s.SetSession(rec, strings.Repeat("a", 43))
	w.s.SetDevice(rec, strings.Repeat("b", 43))
	for _, name := range []string{"__Host-keel_session", "__Host-keel_device"} {
		c := cookieNamed(rec, name)
		if c == nil {
			t.Fatalf("no %s cookie (have %v)", name, rec.Result().Cookies())
		}
		if !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
			t.Errorf("%s: Secure=%v HttpOnly=%v SameSite=%v Path=%q Domain=%q", name, c.Secure, c.HttpOnly, c.SameSite, c.Path, c.Domain)
		}
		if c.MaxAge <= 0 {
			t.Errorf("%s has no lifetime", name)
		}
	}

	rec = httptest.NewRecorder()
	w.s.ClearSession(rec)
	if c := cookieNamed(rec, "__Host-keel_session"); c == nil || c.MaxAge >= 0 || c.Value != "" {
		t.Fatalf("ClearSession: %+v", c)
	}
}

func TestInsecureCookiesAreOnlyForDevelopment(t *testing.T) {
	w := newWorld(t, func(o *Options) { o.Insecure = true })
	rec := httptest.NewRecorder()
	w.s.SetSession(rec, strings.Repeat("a", 43))
	c := cookieNamed(rec, "keel_session")
	if c == nil || c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode {
		t.Fatalf("dev cookie: %+v", c)
	}
	if cookieNamed(rec, "__Host-keel_session") != nil {
		t.Fatal("a __Host- cookie without Secure would be rejected by browsers")
	}
}

// app is a small site: a public page, a members page and an admin page.
func (w *world) app() http.Handler {
	mux := http.NewServeMux()
	say := func(text string) http.Handler {
		return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
			who := "nobody"
			if u := CurrentUser(r.Context()); u != nil {
				who = u.Email
			}
			_, _ = io.WriteString(rw, text+" for "+who)
		})
	}
	mux.Handle("/", say("public"))
	mux.Handle("/members", w.s.RequireLogin("/login")(say("members")))
	mux.Handle("/admin", w.s.RequireLogin("/login")(RequireRole(RoleAdmin)(say("admin"))))
	return web.ClientIP(w.s.LoadUser(mux))
}

func (w *world) get(h http.Handler, path, sessionToken string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest("GET", path, nil)
	if sessionToken != "" {
		r.AddCookie(&http.Cookie{Name: w.s.SessionCookieName(), Value: sessionToken})
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestLoadUserAndRequireLogin(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	h := w.app()

	if rec := w.get(h, "/", ""); rec.Body.String() != "public for nobody" {
		t.Fatalf("public page logged out: %q", rec.Body.String())
	}
	if rec := w.get(h, "/", res.SessionToken); rec.Body.String() != "public for p@example.com" {
		t.Fatalf("public page logged in: %q", rec.Body.String())
	}

	rec := w.get(h, "/members?tab=2", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Fmembers%3Ftab%3D2" {
		t.Fatalf("logged out on a members page: %d %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = w.get(h, "/members", res.SessionToken)
	if rec.Code != 200 || rec.Body.String() != "members for p@example.com" {
		t.Fatalf("members page logged in: %d %q", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("a page behind login may be cached: Cache-Control %q", rec.Header().Get("Cache-Control"))
	}

	// An htmx request cannot follow a redirect to a full page; it is told
	// where to send the browser instead.
	rec = w.get(h, "/members", "", "HX-Request", "true")
	if rec.Code != http.StatusUnauthorized || rec.Header().Get("HX-Redirect") != "/login" {
		t.Fatalf("htmx request logged out: %d, HX-Redirect %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
}

func TestStaleSessionCookieIsClearedAndTreatedAsLoggedOut(t *testing.T) {
	w := newWorld(t)
	h := w.app()
	for _, bad := range []string{strings.Repeat("A", 43), "garbage", strings.Repeat("x", 9000)} {
		rec := w.get(h, "/", bad)
		if rec.Code != 200 || rec.Body.String() != "public for nobody" {
			t.Fatalf("bad cookie (%d chars): %d %q", len(bad), rec.Code, rec.Body.String())
		}
		if c := cookieNamed(rec, w.s.SessionCookieName()); c == nil || c.MaxAge >= 0 {
			t.Errorf("a dead session cookie (%d chars) was not cleared", len(bad))
		}
	}
	if rec := w.get(h, "/", ""); cookieNamed(rec, w.s.SessionCookieName()) != nil {
		t.Error("a cookie was set for a visitor who sent none")
	}
}

func TestRequireRole(t *testing.T) {
	w := newWorld(t)
	w.signUp("user@example.com")
	w.signUp("boss@example.com")
	if _, err := w.pool.Exec(context.Background(), `update keel.users set role = 'admin' where email_normalized = 'boss@example.com'`); err != nil {
		t.Fatal(err)
	}
	user := w.login("user@example.com", meta)
	boss := w.login("boss@example.com", Meta{IP: "198.51.100.4"})
	h := w.app()

	if rec := w.get(h, "/admin", ""); rec.Code != http.StatusSeeOther {
		t.Fatalf("logged out: %d", rec.Code)
	}
	if rec := w.get(h, "/admin", user.SessionToken); rec.Code != http.StatusForbidden || strings.Contains(rec.Body.String(), "admin for") {
		t.Fatalf("an ordinary user on the admin page: %d %q", rec.Code, rec.Body.String())
	}
	if rec := w.get(h, "/admin", boss.SessionToken); rec.Code != 200 || rec.Body.String() != "admin for boss@example.com" {
		t.Fatalf("an admin on the admin page: %d %q", rec.Code, rec.Body.String())
	}
	// RequireRole used without a logged-in user still refuses.
	bare := RequireRole(RoleAdmin)(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { rw.WriteHeader(200) }))
	rec := httptest.NewRecorder()
	bare.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("RequireRole with nobody logged in: %d", rec.Code)
	}
}

func TestRedisDownGivesA503NotALoggedOutPage(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	h := w.app()
	w.redis.Close()
	rec := w.get(h, "/members", res.SessionToken)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("with Redis down: %d; a logged-in person must not be shown as logged out", rec.Code)
	}
	if c := cookieNamed(rec, w.s.SessionCookieName()); c != nil {
		t.Fatal("the session cookie was cleared because Redis was down")
	}
	// A visitor with no cookie does not need Redis at all.
	if rec := w.get(h, "/", ""); rec.Code != 200 {
		t.Fatalf("a visitor without a cookie got %d while Redis was down", rec.Code)
	}
}

func TestMetaFromRequest(t *testing.T) {
	w := newWorld(t)
	var got Meta
	h := web.ClientIP(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { got = w.s.MetaFrom(r) }))
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "127.0.0.1:5000"
	r.Header.Set("X-Real-IP", "203.0.113.9")
	r.Header.Set("User-Agent", "Browser/9")
	r.AddCookie(&http.Cookie{Name: w.s.DeviceCookieName(), Value: strings.Repeat("d", 43)})
	h.ServeHTTP(httptest.NewRecorder(), r)
	if got.IP != "203.0.113.9" || got.UserAgent != "Browser/9" || got.Device != strings.Repeat("d", 43) {
		t.Fatalf("meta = %+v", got)
	}
}

// A page rendered for a logged-in person must not be kept by a shared cache
// and shown to someone else, even when the handler forgets to say so.
func TestPagesForALoggedInVisitorAreNotCacheable(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	h := w.app()
	if got := w.get(h, "/", res.SessionToken).Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("a public page rendered for a logged-in visitor: Cache-Control %q", got)
	}
	if got := w.get(h, "/", "").Header().Get("Cache-Control"); got != "" {
		t.Fatalf("a page for a logged-out visitor was forced to %q", got)
	}
}
