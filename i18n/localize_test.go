package i18n

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/ui"
)

// testBundle offers English (the default) and Spanish.
func testBundle() *Bundle {
	return New(Options{
		Default:   "en",
		Languages: []string{"en", "es"},
		Names:     map[string]string{"en": "English", "es": "Español"},
		Locales:   map[string]string{"en": "en_GB", "es": "es_MX"},
		Skip:      []string{"/uploads", "/api/"},
	})
}

// site is a small site on http.ServeMux, wrapped in Localize the way a real
// one is. Every page answers with the language, the path routing saw, the
// path the visitor asked for and a link in the page's language.
func site(b *Bundle) http.Handler {
	say := func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s|%s|%s", ui.Lang(r.Context()), r.URL.Path, Original(r), Path(r.Context(), "/pricing"))
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", say)
	mux.HandleFunc("GET /pricing", say)
	mux.HandleFunc("POST /login", say)
	mux.HandleFunc("GET /docs/", say)
	mux.HandleFunc("GET /static/", say)
	mux.HandleFunc("GET /healthz", say)
	mux.HandleFunc("GET /uploads", say)
	mux.HandleFunc("GET /files/{name}", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, "%s|%s|%s|%s", ui.Lang(r.Context()), r.PathValue("name"), r.URL.EscapedPath(), Original(r))
	})
	mux.HandleFunc("GET /go", func(w http.ResponseWriter, r *http.Request) {
		to := r.URL.Query().Get("to")
		if h := r.URL.Query().Get("header"); h != "" {
			w.Header().Set(h, to)
			w.WriteHeader(http.StatusNoContent)
			return
		}
		http.Redirect(w, r, to, http.StatusSeeOther)
	})
	return b.Localize(mux)
}

// ask sends one request to the test site.
func ask(t *testing.T, h http.Handler, method, target string, headers ...string) *httptest.ResponseRecorder {
	t.Helper()
	// httptest.NewRequest refuses some of the hostile targets a real
	// connection can carry, so the address is set by hand.
	r := httptest.NewRequest(method, "/", nil)
	u, err := url.ParseRequestURI(target)
	if err != nil {
		t.Fatalf("parsing %q: %v", target, err)
	}
	r.URL = u
	r.RequestURI = target
	r.Host = "example.com"
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func body(rec *httptest.ResponseRecorder) string {
	b, _ := io.ReadAll(rec.Result().Body)
	return string(b)
}

func TestLocalizeReadsAndStripsThePrefix(t *testing.T) {
	h := site(testBundle())
	for target, want := range map[string]string{
		"/":               "en|/|/|/pricing",
		"/pricing":        "en|/pricing|/pricing|/pricing",
		"/pricing?x=1":    "en|/pricing|/pricing|/pricing",
		"/es/":            "es|/|/es/|/es/pricing",
		"/es/pricing":     "es|/pricing|/es/pricing|/es/pricing",
		"/es/pricing?x=1": "es|/pricing|/es/pricing|/es/pricing",
		"/es/docs/a/b":    "es|/docs/a/b|/es/docs/a/b|/es/pricing",
	} {
		rec := ask(t, h, "GET", target)
		if rec.Code != 200 || body(rec) != want {
			t.Errorf("GET %s = %d %q, want 200 %q", target, rec.Code, body(rec), want)
		}
	}
}

func TestLocalizeGivesEachPageOneAddress(t *testing.T) {
	h := site(testBundle())
	for target, want := range map[string]string{
		"/en/pricing":     "/pricing",
		"/en/pricing?x=1": "/pricing?x=1",
		"/en":             "/",
		"/en/":            "/",
		"/en/?a=b":        "/?a=b",
		"/es":             "/es/",
		"/es?x=1":         "/es/?x=1",
	} {
		rec := ask(t, h, "GET", target)
		if rec.Code != http.StatusPermanentRedirect || rec.Header().Get("Location") != want {
			t.Errorf("GET %s = %d to %q, want 308 to %q", target, rec.Code, rec.Header().Get("Location"), want)
		}
	}
}

// Only the languages the site lists are prefixes, written exactly as the
// site's addresses write them.
func TestLocalizeLeavesOtherPrefixesToTheRouter(t *testing.T) {
	h := site(testBundle())
	for _, target := range []string{"/fr/pricing", "/ES/pricing", "/Es/pricing", "/espricing", "/es-MX/pricing", "/e/pricing", "/%65s/pricing", "/es%2Fpricing"} {
		rec := ask(t, h, "GET", target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d %q, want the router's 404", target, rec.Code, body(rec))
		}
	}
}

func TestLocalizeLeavesSkippedPathsAlone(t *testing.T) {
	h := site(testBundle())
	chosen := []string{"Cookie", CookieName + "=es"}
	for _, target := range []string{"/static/app.css", "/healthz", "/uploads"} {
		rec := ask(t, h, "GET", target, chosen...)
		if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|"+target+"|"+target) {
			t.Errorf("GET %s = %d %q, want it untouched", target, rec.Code, body(rec))
		}
		if rec.Header().Get("Set-Cookie") != "" || rec.Header().Get("Location") != "" {
			t.Errorf("GET %s got a cookie or a redirect", target)
		}
		// A marker on a skipped path is not ours to act on.
		if rec := ask(t, h, "GET", target+"?lang=es"); rec.Code != 200 || rec.Header().Get("Set-Cookie") != "" {
			t.Errorf("GET %s?lang=es = %d, cookie %q", target, rec.Code, rec.Header().Get("Set-Cookie"))
		}
	}
	// A skipped path has no language versions.
	for _, target := range []string{"/es/static/app.css", "/en/static/app.css", "/es/healthz", "/en/uploads", "/es/api/v1/me"} {
		rec := ask(t, h, "GET", target)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s = %d to %q, want the router's 404", target, rec.Code, rec.Header().Get("Location"))
		}
	}
}

// Whatever the address, a redirect made here must stay on this site.
func TestLocalizeNeverRedirectsToAnotherSite(t *testing.T) {
	h := site(testBundle())
	for _, target := range []string{
		"//evil.example", "//evil.example/", "//evil.example/es/", "/en//evil.example", "/en//evil.example/",
		"/en///evil.example", "/es//evil.example", "/en/%2F%2Fevil.example", "/en/%2Fevil.example", "/en/%5Cevil.example",
		"/en/%5C%5Cevil.example", "/en/\\evil.example", "/en/\\\\evil.example", "/es/\\evil.example", "/en/.//evil.example",
		"/en/%2e%2e//evil.example", "/en/https://evil.example", "/en/https:%2F%2Fevil.example", "/en/%09/evil.example",
		"/en/%0d%0aLocation:%20https://evil.example", "/en//evil.example?lang=es", "//evil.example?lang=es", "/\\evil.example?lang=es",
		"/en/@evil.example", "/en/..//evil.example", "//evil.example?lang=en", "/en//evil.example?lang=en", "/es//evil.example?lang=en",
	} {
		for _, headers := range [][]string{nil, {"Cookie", CookieName + "=es"}} {
			rec := ask(t, h, "GET", target, headers...)
			loc := rec.Header().Get("Location")
			if loc == "" {
				continue
			}
			u, err := url.Parse(loc)
			if err != nil || u.Host != "" || u.Scheme != "" || !strings.HasPrefix(loc, "/") ||
				strings.HasPrefix(loc, "//") || strings.HasPrefix(loc, "/\\") || strings.ContainsAny(loc, "\r\n") {
				t.Errorf("GET %s (%v) redirects to %q, which leaves the site", target, headers, loc)
			}
		}
	}
}

func TestLocalizeKeepsEncodedPathsIntact(t *testing.T) {
	h := site(testBundle())
	rec := ask(t, h, "GET", "/es/files/a%2Fb")
	if rec.Code != 200 || body(rec) != "es|a/b|/files/a%2Fb|/es/files/a/b" {
		t.Errorf("an encoded slash did not survive: %d %q", rec.Code, body(rec))
	}
	rec = ask(t, h, "GET", "/es/files/caf%C3%A9")
	if rec.Code != 200 || body(rec) != "es|café|/files/caf%C3%A9|/es/files/café" {
		t.Errorf("a non-ASCII name did not survive: %d %q", rec.Code, body(rec))
	}
	// chi routes on RawPath when it is set and on Path otherwise. Both
	// must have lost the prefix.
	var raw, path string
	chiLike := testBundle().Localize(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, path = r.URL.RawPath, r.URL.Path
	}))
	ask(t, chiLike, "GET", "/es/files/a%2Fb")
	if raw != "/files/a%2Fb" || path != "/files/a/b" {
		t.Errorf("RawPath %q, Path %q", raw, path)
	}
	ask(t, chiLike, "GET", "/es/pricing")
	if raw != "" || path != "/pricing" {
		t.Errorf("RawPath %q, Path %q", raw, path)
	}
}

func TestLocalizeRemembersAnExplicitChoice(t *testing.T) {
	h := site(testBundle())
	rec := ask(t, h, "GET", "/pricing?a=1&lang=es&b=2")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/es/pricing?a=1&b=2" {
		t.Fatalf("choosing Spanish: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("%d cookies", len(cookies))
	}
	c := cookies[0]
	if c.Name != CookieName || c.Value != "es" || c.Path != "/" || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge < 300*24*3600 || c.Secure || c.Domain != "" {
		t.Errorf("cookie: %+v", c)
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") {
		t.Error("the answer that sets the choice may be stored")
	}

	// Choosing the default language is a choice too, from any address.
	rec = ask(t, h, "GET", "/es/pricing?lang=en")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/pricing" || rec.Result().Cookies()[0].Value != "en" {
		t.Errorf("choosing English: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = ask(t, h, "GET", "/es/?lang=es")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/es/" {
		t.Errorf("choosing Spanish on the Spanish home page: %d to %q", rec.Code, rec.Header().Get("Location"))
	}

	// A language the site does not offer is not a choice, and neither is
	// anything but a page load.
	for _, c := range []struct{ method, target string }{
		{"GET", "/pricing?lang=fr"}, {"GET", "/pricing?lang="}, {"GET", "/pricing?lang=ES"}, {"GET", "/pricing?lang=es%0d%0a"}, {"POST", "/login?lang=es"},
	} {
		rec := ask(t, h, c.method, c.target)
		if rec.Code != 200 || rec.Header().Get("Set-Cookie") != "" || !strings.HasPrefix(body(rec), "en|") {
			t.Errorf("%s %s = %d %q, cookie %q", c.method, c.target, rec.Code, body(rec), rec.Header().Get("Set-Cookie"))
		}
	}

	secure := New(Options{Languages: []string{"en", "es"}, Secure: true})
	rec = ask(t, secure.Localize(http.NotFoundHandler()), "GET", "/?lang=es")
	if c := rec.Result().Cookies()[0]; !c.Secure {
		t.Error("the cookie of an HTTPS site is not marked Secure")
	}
}

func TestLocalizeFollowsTheChoice(t *testing.T) {
	h := site(testBundle())
	chosen := []string{"Cookie", CookieName + "=es"}

	// A page load of an address without a language goes to the chosen one.
	rec := ask(t, h, "GET", "/pricing?x=1", chosen...)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/es/pricing?x=1" {
		t.Fatalf("a visitor who chose Spanish: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if !strings.Contains(rec.Header().Get("Cache-Control"), "no-store") || !strings.Contains(rec.Header().Get("Vary"), "Cookie") {
		t.Errorf("the redirect may be stored for everyone: %v", rec.Header())
	}
	rec = ask(t, h, "GET", "/", chosen...)
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/es/" {
		t.Errorf("the home page: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A form cannot be redirected without losing what it carries. It is
	// answered in the chosen language where it is.
	rec = ask(t, h, "POST", "/login", chosen...)
	if rec.Code != 200 || body(rec) != "es|/login|/login|/es/pricing" {
		t.Errorf("a form post: %d %q", rec.Code, body(rec))
	}
	// An address that names a language wins over the choice.
	rec = ask(t, h, "GET", "/es/pricing", "Cookie", CookieName+"=en")
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "es|") {
		t.Errorf("a Spanish address with an English choice: %d %q", rec.Code, body(rec))
	}
	// The default language as a choice changes nothing.
	rec = ask(t, h, "GET", "/pricing", "Cookie", CookieName+"=en")
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|") {
		t.Errorf("an English choice: %d %q", rec.Code, body(rec))
	}
	// A cookie that names no listed language is ignored.
	for _, v := range []string{"fr", "", "ES", "es/../x", strings.Repeat("e", 5000)} {
		rec = ask(t, h, "GET", "/pricing", "Cookie", CookieName+"="+v)
		if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|") {
			t.Errorf("cookie %.20q: %d %q", v, rec.Code, body(rec))
		}
	}
}

// The first visit is never moved by what the browser says it prefers.
func TestLocalizeDoesNotRedirectByBrowserLanguage(t *testing.T) {
	h := site(testBundle())
	rec := ask(t, h, "GET", "/pricing", "Accept-Language", "es-MX,es;q=0.9,en;q=0.1")
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|") {
		t.Errorf("a Spanish browser on the English address: %d %q", rec.Code, body(rec))
	}
}

// A form or a script on a Spanish page that posts to an address without a
// language is answered in Spanish: the page it came from says so.
func TestLocalizeAnswersFormsInTheLanguageOfTheirPage(t *testing.T) {
	h := site(testBundle())
	from := func(page string) []string { return []string{"Referer", page} }

	rec := ask(t, h, "POST", "/login", from("http://example.com/es/login")...)
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "es|/login|/login") {
		t.Errorf("a form on a Spanish page: %d %q", rec.Code, body(rec))
	}
	rec = ask(t, h, "POST", "/login", from("http://example.com/es")...)
	if !strings.HasPrefix(body(rec), "es|") {
		t.Errorf("a form on the Spanish home page: %q", body(rec))
	}
	// The page it came from wins over an older choice.
	rec = ask(t, h, "POST", "/login", "Referer", "http://example.com/login", "Cookie", CookieName+"=es")
	if !strings.HasPrefix(body(rec), "en|") {
		t.Errorf("a form on an English page, Spanish choice: %q", body(rec))
	}
	// Another site's page says nothing about this one.
	for _, page := range []string{"http://evil.example/es/login", "http://example.com.evil.example/es/", "nonsense", "http://example.com:99999/es/", "/es/login"} {
		rec = ask(t, h, "POST", "/login", from(page)...)
		if !strings.HasPrefix(body(rec), "en|") {
			t.Errorf("a form from %s: %q", page, body(rec))
		}
	}
	// A script's request is answered where it is, in the page's language.
	rec = ask(t, h, "GET", "/pricing", "Referer", "http://example.com/es/x", "Sec-Fetch-Mode", "cors")
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "es|/pricing|/pricing") {
		t.Errorf("a script's request from a Spanish page: %d %q", rec.Code, body(rec))
	}
	// A link is a page load: the address decides, not the page before.
	rec = ask(t, h, "GET", "/pricing", "Referer", "http://example.com/es/x", "Sec-Fetch-Mode", "navigate")
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|") {
		t.Errorf("a link from a Spanish page to an English address: %d %q", rec.Code, body(rec))
	}
	rec = ask(t, h, "GET", "/pricing", from("http://example.com/es/x")...)
	if rec.Code != 200 || !strings.HasPrefix(body(rec), "en|") {
		t.Errorf("the same from an old browser: %d %q", rec.Code, body(rec))
	}
}

// A redirect made by a handler, or by the router, keeps the visitor in the
// language they are reading.
func TestLocalizeKeepsRedirectsInTheLanguage(t *testing.T) {
	h := site(testBundle())
	q := url.QueryEscape
	for _, c := range []struct{ target, want string }{
		{"/es/go?to=" + q("/pricing"), "/es/pricing"},
		{"/es/go?to=" + q("/pricing?a=1#top"), "/es/pricing?a=1#top"},
		{"/es/go?to=" + q("/"), "/es/"},
		{"/go?to=" + q("/pricing"), "/pricing"},
		{"/es/go?to=" + q("/es/pricing"), "/es/pricing"},
		{"/es/go?to=" + q("/en/pricing"), "/en/pricing"},
		{"/es/go?to=" + q("/static/app.css"), "/static/app.css"},
		{"/es/go?to=" + q("/uploads/1"), "/uploads/1"},
		{"/es/go?to=" + q("https://other.example/x"), "https://other.example/x"},
		{"/es/go?to=" + q("//other.example/x"), "//other.example/x"},
		{"/es/go?to=" + q("pricing"), "/es/pricing"},
		{"/es/go?header=HX-Redirect&to=" + q("/login"), "/es/login"},
		{"/es/go?header=HX-Location&to=" + q("/login"), "/es/login"},
		{"/es/go?header=HX-Location&to=" + q(`{"path":"/login"}`), `{"path":"/login"}`},
		{"/es/go?header=HX-Push-Url&to=" + q("/items/2"), "/es/items/2"},
		{"/es/go?header=HX-Push-Url&to=false", "false"},
		{"/es/go?header=HX-Replace-Url&to=" + q("/items/3"), "/es/items/3"},
		{"/go?header=HX-Redirect&to=" + q("/login"), "/login"},
	} {
		rec := ask(t, h, "GET", c.target)
		name := "Location"
		if u, _ := url.Parse(c.target); u.Query().Get("header") != "" {
			name = u.Query().Get("header")
		}
		if got := rec.Header().Get(name); got != c.want {
			t.Errorf("GET %s: %s is %q, want %q", c.target, name, got, c.want)
		}
	}
	// The router's own redirect to a folder's address.
	rec := ask(t, h, "GET", "/es/docs")
	if rec.Code/100 != 3 || rec.Header().Get("Location") != "/es/docs/" {
		t.Errorf("GET /es/docs = %d to %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestLocalizePassesFlushAndUnwrapThrough(t *testing.T) {
	var flushed bool
	h := testBundle().Localize(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Location", "/next")
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("Flush: %v", err)
		}
		flushed = true
	}))
	rec := ask(t, h, "GET", "/es/stream")
	if !flushed || !rec.Flushed || rec.Header().Get("Location") != "/es/next" {
		t.Errorf("flushed %v, recorder flushed %v, Location %q", flushed, rec.Flushed, rec.Header().Get("Location"))
	}
}

func TestOriginalAndPathWithoutTheMiddleware(t *testing.T) {
	r := httptest.NewRequest("GET", "/pricing?x=1", nil)
	if Original(r) != "/pricing" {
		t.Errorf("Original = %q", Original(r))
	}
	if got := Path(r.Context(), "/pricing"); got != "/pricing" {
		t.Errorf("Path = %q", got)
	}
	if From(r.Context()) != nil {
		t.Error("a bundle appeared from nowhere")
	}
}
