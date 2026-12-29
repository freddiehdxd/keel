package apiweb

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/api"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// nowhere is a mail sender that sends nothing.
type nowhere struct{}

func (nowhere) Send(context.Context, mail.Message) error { return nil }

// safeBuffer is a log sink that is safe to write from several requests.
type safeBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// mux adapts http.ServeMux to Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

const password = "correct horse battery"

// site is a running test site: the account screens of authweb, the token
// screens, and one API route behind the bearer check.
type site struct {
	t      *testing.T
	srv    *httptest.Server
	pool   *pgxpool.Pool
	auth   *auth.Service
	tokens *api.Service
	clock  *time.Time
	logged *safeBuffer
	mux    mux
	config Config
}

type siteOptions struct {
	layout         func(r *http.Request, p ui.Page, content templ.Component) templ.Component
	maxPerUser     int
	createsPerHour int
	noScopes       bool
}

func newSite(t *testing.T, o siteOptions) *site {
	t.Helper()
	pool := keeltest.NewDB(t, auth.Migrations, api.Migrations)
	r := keeltest.NewRedis(t)
	limiter := ratelimit.New(r)
	now := time.Now().UTC().Truncate(time.Second)
	s := &site{t: t, pool: pool, clock: &now, logged: &safeBuffer{}}
	clock := func() time.Time { return *s.clock }
	log := slog.New(slog.NewTextHandler(s.logged, &slog.HandlerOptions{Level: slog.LevelDebug}))
	siteURL, _ := url.Parse("https://example.com")
	s.auth = auth.New(pool, r, limiter, authweb.NewNotifier(nowhere{}, web.SiteConfig{URL: siteURL}, "Test Site", log), log, auth.Options{
		Password: auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure: true,
		Now:      clock,
	})
	scopes := []api.Scope{
		{Name: "files:read", Description: "See your files"},
		{Name: "files:write", Description: "Add and remove files"},
	}
	if o.noScopes {
		scopes = nil
	}
	s.tokens = api.New(pool, log, api.Options{Scopes: scopes, MaxPerUser: o.maxPerUser, Now: clock})
	assets, err := web.NewAssets(ui.Assets, Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	page := func(r *http.Request, title string) ui.Page {
		return ui.Page{Meta: seo.Meta{Title: title}, Assets: assets}
	}
	s.mux = mux{http.NewServeMux()}
	authweb.Mount(s.mux, authweb.Config{Auth: s.auth, Limiter: limiter, SiteName: "Test Site", Page: page, Log: log})
	s.config = Config{
		Tokens: s.tokens, Auth: s.auth, Limiter: limiter, Log: log, Page: page, Layout: o.layout,
		CreatesPerHour: o.createsPerHour, Now: clock,
	}
	Mount(s.mux, s.config)
	s.mux.Handle("GET /api/v1/me", s.tokens.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		api.JSON(w, http.StatusOK, map[string]any{"email": auth.CurrentUser(r.Context()).Email, "scopes": api.TokenFrom(r.Context()).Scopes})
	})))
	handler := web.ClientIP(web.SecureHeaders(web.SecurityOptions{Env: config.Test})(web.CSRF(s.auth.LoadUser(s.mux))))
	s.srv = httptest.NewServer(handler)
	t.Cleanup(s.srv.Close)
	return s
}

type response struct {
	status   int
	location string
	body     string
	header   http.Header
}

// browser is one visitor's browser: its own cookies, and redirects left for
// the test to see.
type browser struct {
	s *site
	c *http.Client
}

func (s *site) browser() *browser {
	jar, _ := cookiejar.New(nil)
	return &browser{s: s, c: &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (b *browser) do(method, path string, form url.Values, headers ...string) response {
	b.s.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, b.s.srv.URL+path, body)
	if err != nil {
		b.s.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/130.0 Safari/537.36")
	for i := 0; i+1 < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(raw), header: resp.Header}
}

func (b *browser) get(path string) response { return b.do("GET", path, nil) }
func (b *browser) post(path string, form url.Values) response {
	return b.do("POST", path, form)
}

// member creates an account and returns a browser logged in to it.
func (s *site) member(email string) (*browser, *auth.User) {
	s.t.Helper()
	u, err := s.auth.CreateVerifiedUser(context.Background(), email, password, auth.RoleUser)
	if err != nil {
		s.t.Fatal(err)
	}
	b := s.browser()
	if r := b.post("/login", url.Values{"email": {email}, "password": {password}}); r.status != 303 {
		s.t.Fatalf("log in as %s: %d\n%s", email, r.status, r.body)
	}
	return b, u
}

var tokenInPage = regexp.MustCompile(`kpat_[A-Za-z0-9_-]{43}`)

// create posts the create form and returns the token the page shows.
func (b *browser) create(form url.Values) (string, response) {
	b.s.t.Helper()
	r := b.post(DefaultPath, form)
	found := tokenInPage.FindAllString(r.body, -1)
	if r.status != 200 || len(found) != 1 {
		b.s.t.Fatalf("create: status %d, %d tokens in the page\n%s", r.status, len(found), r.body)
	}
	return found[0], r
}

// useToken calls the API route with a token.
func (s *site) useToken(token string) response {
	s.t.Helper()
	req, _ := http.NewRequest("GET", s.srv.URL+"/api/v1/me", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := s.srv.Client().Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, body: string(raw), header: resp.Header}
}

// count returns how many token rows the database holds.
func (s *site) count() (n int) {
	s.t.Helper()
	if err := s.pool.QueryRow(context.Background(), `select count(*) from keel.api_tokens`).Scan(&n); err != nil {
		s.t.Fatal(err)
	}
	return n
}

func (s *site) advance(d time.Duration) { *s.clock = s.clock.Add(d) }

func TestTheTokenPageNeedsALogin(t *testing.T) {
	s := newSite(t, siteOptions{})
	b := s.browser()
	if r := b.get(DefaultPath); r.status != 303 || r.location != "/login?next=%2Faccount%2Ftokens" {
		t.Errorf("the page, logged out: %d -> %q", r.status, r.location)
	}
	for _, path := range []string{DefaultPath, DefaultPath + "/revoke", DefaultPath + "/revoke-all"} {
		if r := b.post(path, url.Values{"name": {"x"}, "id": {"1"}}); r.status != 303 || !strings.HasPrefix(r.location, "/login") {
			t.Errorf("POST %s, logged out: %d -> %q", path, r.status, r.location)
		}
	}
	if s.count() != 0 {
		t.Error("a logged-out visitor made a token")
	}
}

func TestTheTokenPage(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, _ := s.member("ana@example.com")
	r := b.get(DefaultPath)
	if r.status != 200 {
		t.Fatalf("status %d\n%s", r.status, r.body)
	}
	for _, want := range []string{
		"<title>Access tokens</title>", "Access tokens</h1>", "No tokens yet",
		`<form method="post" action="/account/tokens"`, `name="name"`, `maxlength="80"`,
		`name="scope.files:read"`, "See your files", `name="scope.files:write"`, "Add and remove files",
		`<select`, `name="expires"`, `<option value="30"`, `<option value="90" selected`, `<option value="365"`, `<option value="never"`,
		"Create token", `href="/account"`,
	} {
		if !strings.Contains(r.body, want) {
			t.Errorf("the page lacks %s", want)
		}
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", r.header.Get("Cache-Control"))
	}
	if !strings.Contains(r.body, `<meta name="robots" content="noindex`) {
		t.Error("the page may be indexed")
	}
	// Nothing on the page needs an inline script or style, and no message
	// key shows through.
	for _, bad := range []string{" style=", " onclick=", "javascript:", "<script>", "api.tokens.", "kpat_"} {
		if strings.Contains(r.body, bad) {
			t.Errorf("the page contains %q", bad)
		}
	}
}

func TestANewTokenIsShownExactlyOnce(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, u := s.member("ana@example.com")
	token, r := b.create(url.Values{"name": {"Backup script"}, "scope.files:read": {"1"}, "expires": {"30"}})

	// It is in the answer to the create request, in a field that is easy to
	// copy, and that answer may not be kept by anything.
	field := regexp.MustCompile(`<input[^>]*value="` + token + `"[^>]*>`).FindString(r.body)
	if field == "" || !strings.Contains(field, "readonly") || !strings.Contains(field, `autocomplete="off"`) || !strings.Contains(field, "data-copy-field") {
		t.Errorf("the token's field: %q", field)
	}
	for _, want := range []string{"Your new token", "It will not be shown again", "<keel-copy", "data-copy-button", `hidden`, "Backup script"} {
		if !strings.Contains(r.body, want) {
			t.Errorf("the answer lacks %s", want)
		}
	}
	if !regexp.MustCompile(`<script src="/static/js/copy\.[0-9a-f]{12}\.js" defer nonce="[^"]+"></script>`).MatchString(r.body) {
		t.Error("the copy script is missing, or has no nonce")
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", r.header.Get("Cache-Control"))
	}
	// Not in a redirect, not in a cookie, not in any header.
	if r.location != "" {
		t.Errorf("the create request redirects to %q", r.location)
	}
	secret := token[len("kpat_"):]
	for name, values := range r.header {
		for _, v := range values {
			if strings.Contains(v, secret) || strings.Contains(v, token[:11]) {
				t.Errorf("the header %s holds the token", name)
			}
		}
	}
	if len(r.header.Values("Set-Cookie")) != 0 {
		t.Errorf("the answer sets cookies: %v", r.header.Values("Set-Cookie"))
	}
	jarURL, _ := url.Parse(s.srv.URL)
	for _, c := range b.c.Jar.Cookies(jarURL) {
		if strings.Contains(c.Value, secret) {
			t.Errorf("the cookie %s holds the token", c.Name)
		}
	}

	// It works, for the account that made it, with the scopes chosen.
	if a := s.useToken(token); a.status != 200 || !strings.Contains(a.body, `"email":"ana@example.com"`) || !strings.Contains(a.body, `"scopes":["files:read"]`) {
		t.Fatalf("using the new token: %d %s", a.status, a.body)
	}

	// The page never shows it again: only its first characters.
	again := b.get(DefaultPath)
	if strings.Contains(again.body, secret) || tokenInPage.MatchString(again.body) {
		t.Error("the token is shown a second time")
	}
	for _, want := range []string{"Backup script", token[:11], "files:read", s.clock.Format("2 Jan 2006"), s.clock.Add(30 * 24 * time.Hour).Format("2 Jan 2006")} {
		if !strings.Contains(again.body, want) {
			t.Errorf("the list lacks %s", want)
		}
	}
	if strings.Contains(again.body, "No tokens yet") || strings.Contains(again.body, "Your new token") {
		t.Error("the list page still shows the empty state or the new-token box")
	}

	// The database has the hash; the log has neither.
	var hash []byte
	var owner int64
	var expires time.Time
	if err := s.pool.QueryRow(context.Background(), `select token_hash, user_id, expires_at from keel.api_tokens`).Scan(&hash, &owner, &expires); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(token))
	if hex.EncodeToString(hash) != hex.EncodeToString(sum[:]) || owner != u.ID || !expires.Equal(s.clock.Add(30*24*time.Hour)) {
		t.Errorf("the stored token: owner %d, expires %v", owner, expires)
	}
	if logged := s.logged.String(); strings.Contains(logged, secret) || strings.Contains(logged, secret[:20]) {
		t.Errorf("the log holds the token:\n%s", logged)
	}
}

func TestExpiryChoices(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, u := s.member("ana@example.com")
	b.create(url.Values{"name": {"forever"}, "expires": {"never"}})
	b.create(url.Values{"name": {"a year"}, "expires": {"365"}})
	list, err := s.tokens.List(context.Background(), u.ID)
	if err != nil || len(list) != 2 {
		t.Fatal(list, err)
	}
	for _, tok := range list {
		switch tok.Name {
		case "forever":
			if !tok.ExpiresAt.IsZero() || len(tok.Scopes) != 0 {
				t.Errorf("forever: %+v", tok)
			}
		case "a year":
			if !tok.ExpiresAt.Equal(s.clock.Add(365 * 24 * time.Hour)) {
				t.Errorf("a year: %v", tok.ExpiresAt)
			}
		}
	}
	page := b.get(DefaultPath)
	if !strings.Contains(page.body, "Never") || !strings.Contains(page.body, "Not used yet") {
		t.Errorf("the list does not say that a token never expires or was never used")
	}
	// Once it has run out, the list says so.
	s.advance(366 * 24 * time.Hour)
	b, _ = s.loginAgain("ana@example.com")
	if page := b.get(DefaultPath); !strings.Contains(page.body, "Expired") {
		t.Error("an expired token is not marked")
	}
}

// loginAgain returns a fresh browser logged in to an existing account.
func (s *site) loginAgain(email string) (*browser, response) {
	s.t.Helper()
	b := s.browser()
	r := b.post("/login", url.Values{"email": {email}, "password": {password}})
	if r.status != 303 {
		s.t.Fatalf("log in again as %s: %d", email, r.status)
	}
	return b, r
}

func TestCreatingATokenNeedsARecentLogin(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, _ := s.member("ana@example.com")
	// Ten minutes after logging in the session is still good, but not fresh.
	s.advance(11 * time.Minute)

	// The page offers to confirm instead of a form that would be refused.
	page := b.get(DefaultPath)
	if page.status != 200 || !strings.Contains(page.body, `href="/account/confirm?next=%2Faccount%2Ftokens"`) || !strings.Contains(page.body, "confirm it is you") {
		t.Fatalf("the page with a login that is not recent: %d\n%s", page.status, page.body)
	}
	if strings.Contains(page.body, `name="name"`) || strings.Contains(page.body, "Create token</button>") {
		t.Error("the create form is shown although it would be refused")
	}
	// Posting anyway makes nothing and sends the visitor to confirm.
	r := b.post(DefaultPath, url.Values{"name": {"sneaky"}, "expires": {"90"}})
	if r.status != 303 || r.location != "/account/confirm?next=%2Faccount%2Ftokens" {
		t.Fatalf("create with a login that is not recent: %d -> %q\n%s", r.status, r.location, r.body)
	}
	if tokenInPage.MatchString(r.body) || s.count() != 0 {
		t.Fatal("a token was made without a recent login")
	}

	// The confirm screen is authweb's own, and it brings the visitor back.
	confirm := b.get(r.location)
	if confirm.status != 200 || !strings.Contains(confirm.body, `name="next" value="/account/tokens"`) {
		t.Fatalf("the confirm screen: %d\n%s", confirm.status, confirm.body)
	}
	if r := b.post("/account/confirm", url.Values{"password": {"not the password"}, "next": {DefaultPath}}); r.status != 401 {
		t.Fatalf("a wrong password on the confirm screen: %d", r.status)
	}
	if r := b.post(DefaultPath, url.Values{"name": {"still sneaky"}, "expires": {"90"}}); r.status != 303 || s.count() != 0 {
		t.Fatalf("create after a failed confirmation: %d", r.status)
	}
	r = b.post("/account/confirm", url.Values{"password": {password}, "next": {DefaultPath}})
	if r.status != 303 || r.location != DefaultPath {
		t.Fatalf("confirming: %d -> %q", r.status, r.location)
	}
	back := b.get(DefaultPath)
	if !strings.Contains(back.body, `name="name"`) || strings.Contains(back.body, "/account/confirm") {
		t.Errorf("after confirming, the form is not back:\n%s", back.body)
	}
	token, _ := b.create(url.Values{"name": {"after confirming"}, "expires": {"90"}})
	if a := s.useToken(token); a.status != 200 {
		t.Errorf("the token made after confirming: %d", a.status)
	}
	// Revoking needs no fresh login: it only ever takes access away.
	s.advance(time.Hour)
	list, _ := s.tokens.List(context.Background(), mustUser(t, s, "ana@example.com"))
	if r := b.post(DefaultPath+"/revoke", url.Values{"id": {strconv.FormatInt(list[0].ID, 10)}}); r.status != 303 || r.location != DefaultPath {
		t.Fatalf("revoke an hour later: %d -> %q", r.status, r.location)
	}
	if a := s.useToken(token); a.status != 401 {
		t.Errorf("the revoked token: %d", a.status)
	}
}

// mustUser returns the id of an account.
func mustUser(t *testing.T, s *site, email string) int64 {
	t.Helper()
	var id int64
	if err := s.pool.QueryRow(context.Background(), `select id from keel.users where email_normalized = $1`, email).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestOneAccountCannotSeeOrRevokeAnothersTokens(t *testing.T) {
	s := newSite(t, siteOptions{})
	ana, anaUser := s.member("ana@example.com")
	ben, _ := s.member("ben@example.com")
	token, _ := ana.create(url.Values{"name": {"Ana's own thing"}, "expires": {"90"}})
	list, _ := s.tokens.List(context.Background(), anaUser.ID)
	id := strconv.FormatInt(list[0].ID, 10)

	// Ben's page shows nothing of Ana's.
	page := ben.get(DefaultPath)
	if strings.Contains(page.body, "Ana&#39;s own thing") || strings.Contains(page.body, "Ana's own thing") || strings.Contains(page.body, token[:11]) || !strings.Contains(page.body, "No tokens yet") {
		t.Errorf("ben sees ana's token:\n%s", page.body)
	}
	// Ben asking to revoke Ana's token changes nothing.
	r := ben.post(DefaultPath+"/revoke", url.Values{"id": {id}})
	if r.status != 303 || r.location != DefaultPath {
		t.Fatalf("ben's revoke: %d -> %q", r.status, r.location)
	}
	if after := ben.get(DefaultPath); !strings.Contains(after.body, "That token does not exist any more") {
		t.Errorf("ben was not told the token is not there:\n%s", after.body)
	}
	if r := ben.post(DefaultPath+"/revoke-all", url.Values{}); r.status != 303 {
		t.Fatalf("ben's revoke all: %d", r.status)
	}
	if a := s.useToken(token); a.status != 200 {
		t.Fatalf("ana's token after ben tried to revoke it: %d", a.status)
	}
	// Ids that are not numbers are refused quietly.
	for _, bad := range []string{"", "abc", "1 or 1=1", "-1"} {
		if r := ben.post(DefaultPath+"/revoke", url.Values{"id": {bad}}); r.status != 303 {
			t.Errorf("revoke with the id %q: %d", bad, r.status)
		}
	}
	if a := s.useToken(token); a.status != 200 {
		t.Fatal("ana's token stopped working")
	}

	// Ana's own page shows it, with a button that asks before revoking.
	page = ana.get(DefaultPath)
	if !strings.Contains(page.body, "Ana&#39;s own thing") || !strings.Contains(page.body, `action="/account/tokens/revoke"`) ||
		!strings.Contains(page.body, `name="id" value="`+id+`"`) || !strings.Contains(page.body, "data-keel-confirm=") {
		t.Errorf("ana's page:\n%s", page.body)
	}
	if r := ana.post(DefaultPath+"/revoke", url.Values{"id": {id}}); r.status != 303 || r.location != DefaultPath {
		t.Fatalf("ana's revoke: %d -> %q", r.status, r.location)
	}
	after := ana.get(DefaultPath)
	if !strings.Contains(after.body, "The token was revoked") || strings.Contains(after.body, token[:11]) || !strings.Contains(after.body, "No tokens yet") {
		t.Errorf("after revoking:\n%s", after.body)
	}
	if a := s.useToken(token); a.status != 401 {
		t.Errorf("the revoked token got %d", a.status)
	}
}

func TestRevokingEveryToken(t *testing.T) {
	s := newSite(t, siteOptions{})
	ana, _ := s.member("ana@example.com")
	ben, _ := s.member("ben@example.com")
	first, _ := ana.create(url.Values{"name": {"one"}, "expires": {"90"}})
	// One token: no need for a button that ends them all.
	if page := ana.get(DefaultPath); strings.Contains(page.body, "/revoke-all") {
		t.Error("the revoke-all button shows with one token")
	}
	second, _ := ana.create(url.Values{"name": {"two"}, "expires": {"never"}})
	bens, _ := ben.create(url.Values{"name": {"ben's"}, "expires": {"90"}})
	page := ana.get(DefaultPath)
	if !strings.Contains(page.body, `action="/account/tokens/revoke-all"`) {
		t.Fatal("no revoke-all button with two tokens")
	}
	if r := ana.post(DefaultPath+"/revoke-all", url.Values{}); r.status != 303 || r.location != DefaultPath {
		t.Fatalf("revoke all: %d -> %q", r.status, r.location)
	}
	if after := ana.get(DefaultPath); !strings.Contains(after.body, "All your tokens were revoked") || !strings.Contains(after.body, "No tokens yet") {
		t.Errorf("after revoking all:\n%s", after.body)
	}
	for _, tok := range []string{first, second} {
		if a := s.useToken(tok); a.status != 401 {
			t.Errorf("a token survived: %d", a.status)
		}
	}
	if a := s.useToken(bens); a.status != 200 {
		t.Errorf("another account's token was revoked: %d", a.status)
	}
}

func TestWhatCannotBeCreatedIsExplained(t *testing.T) {
	s := newSite(t, siteOptions{maxPerUser: 2})
	b, _ := s.member("ana@example.com")
	cases := []struct {
		what string
		form url.Values
		say  string
	}{
		{"no name", url.Values{"name": {"  "}, "expires": {"90"}, "scope.files:write": {"1"}}, "Give the token a name"},
		{"a long name", url.Values{"name": {strings.Repeat("n", 81)}, "expires": {"30"}}, "Give the token a name"},
		{"an expiry that is not offered", url.Values{"name": {"x"}, "expires": {"9999"}}, "Choose one of the expiry times"},
		{"no expiry", url.Values{"name": {"x"}}, "Choose one of the expiry times"},
	}
	for _, c := range cases {
		r := b.post(DefaultPath, c.form)
		if r.status != 422 || !strings.Contains(r.body, c.say) || tokenInPage.MatchString(r.body) {
			t.Errorf("%s: %d\n%s", c.what, r.status, r.body)
		}
	}
	if s.count() != 0 {
		t.Fatal("a refused token was stored")
	}
	// What was filled in is kept, so the visitor fixes one thing.
	r := b.post(DefaultPath, url.Values{"name": {"  "}, "expires": {"30"}, "scope.files:write": {"1"}})
	if !regexp.MustCompile(`name="scope\.files:write"[^>]*checked`).MatchString(r.body) || regexp.MustCompile(`name="scope\.files:read"[^>]*checked`).MatchString(r.body) ||
		!strings.Contains(r.body, `<option value="30" selected`) || !strings.Contains(r.body, `aria-invalid="true"`) {
		t.Errorf("the form lost what was filled in:\n%s", r.body)
	}
	// A scope the site does not offer is simply not a field of the form.
	token, _ := b.create(url.Values{"name": {"one"}, "expires": {"90"}, "scope.admin": {"1"}, "scope.files:read": {"1"}})
	if a := s.useToken(token); !strings.Contains(a.body, `"scopes":["files:read"]`) {
		t.Errorf("scopes of the token: %s", a.body)
	}
	b.create(url.Values{"name": {"two"}, "expires": {"90"}})
	r = b.post(DefaultPath, url.Values{"name": {"three"}, "expires": {"90"}})
	if r.status != 422 || !strings.Contains(r.body, "as many tokens as an account may have") || tokenInPage.MatchString(r.body) || s.count() != 2 {
		t.Errorf("a third token with a limit of two: %d\n%s", r.status, r.body)
	}
}

func TestCreatingTokensIsRateLimited(t *testing.T) {
	s := newSite(t, siteOptions{createsPerHour: 2})
	ana, _ := s.member("ana@example.com")
	ben, _ := s.member("ben@example.com")
	// Tries that are refused for what was typed do not use up the limit.
	for i := 0; i < 4; i++ {
		if r := ana.post(DefaultPath, url.Values{"name": {""}, "expires": {"90"}}); r.status != 422 {
			t.Fatalf("an empty name: %d", r.status)
		}
	}
	ana.create(url.Values{"name": {"one"}, "expires": {"90"}})
	ana.create(url.Values{"name": {"two"}, "expires": {"90"}})
	r := ana.post(DefaultPath, url.Values{"name": {"three"}, "expires": {"90"}})
	if r.status != 429 || !strings.Contains(r.body, "too many tokens in a short time") || r.header.Get("Retry-After") == "" || tokenInPage.MatchString(r.body) {
		t.Errorf("a third token in an hour: %d Retry-After=%q\n%s", r.status, r.header.Get("Retry-After"), r.body)
	}
	if s.count() != 2 {
		t.Errorf("%d tokens stored", s.count())
	}
	// The limit is per account.
	ben.create(url.Values{"name": {"ben's"}, "expires": {"90"}})
}

func TestRequestsFromOtherSitesAreRefused(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, _ := s.member("ana@example.com")
	r := b.do("POST", DefaultPath, url.Values{"name": {"planted"}, "expires": {"never"}}, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.status != 403 || tokenInPage.MatchString(r.body) || s.count() != 0 {
		t.Errorf("a cross-site create: %d", r.status)
	}
	// Reading the page must never make a token either.
	if r := b.get(DefaultPath + "?name=planted&expires=never"); r.status != 200 || s.count() != 0 {
		t.Errorf("GET with form fields in the address: %d, %d tokens", r.status, s.count())
	}
}

func TestATokenCannotManageTokens(t *testing.T) {
	s := newSite(t, siteOptions{})
	b, u := s.member("ana@example.com")
	token, _ := b.create(url.Values{"name": {"one"}, "expires": {"90"}})

	// A site that mounted the screens behind the bearer check by mistake:
	// the token is an account, but it is not a person at a browser.
	wrong := mux{http.NewServeMux()}
	c := s.config
	c.Path = "/api/v1/tokens"
	Mount(guarded{wrong, s.tokens.Authenticate}, c)
	srv := httptest.NewServer(wrong)
	defer srv.Close()
	for _, call := range []struct{ method, path, body string }{
		{"GET", "/api/v1/tokens", ""},
		{"POST", "/api/v1/tokens", "name=second&expires=never"},
		{"POST", "/api/v1/tokens/revoke-all", ""},
	} {
		req, _ := http.NewRequest(call.method, srv.URL+call.path, strings.NewReader(call.body))
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		res, err := srv.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		raw, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != http.StatusForbidden || tokenInPage.Match(raw) {
			t.Errorf("%s %s with a token: %d", call.method, call.path, res.StatusCode)
		}
	}
	if list, _ := s.tokens.List(context.Background(), u.ID); len(list) != 1 {
		t.Errorf("the account has %d tokens, want the 1 it made in the browser", len(list))
	}
}

// guarded puts every route behind a middleware.
type guarded struct {
	mux
	wrap func(http.Handler) http.Handler
}

func (g guarded) Method(method, pattern string, h http.Handler) {
	g.mux.Method(method, pattern, g.wrap(h))
}

func TestTheSitesLayoutAndPathAreUsed(t *testing.T) {
	frame := func(r *http.Request, p ui.Page, content templ.Component) templ.Component {
		return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			if _, err := io.WriteString(w, `<html><body><nav>site frame</nav>`); err != nil {
				return err
			}
			if err := content.Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, `</body></html>`)
			return err
		})
	}
	s := newSite(t, siteOptions{layout: frame, noScopes: true})
	c := s.config
	c.Path, c.SiteName = "/settings/api", "Test Site"
	var title string
	c.Page = func(r *http.Request, t string) ui.Page {
		title = t
		return s.config.Page(r, t)
	}
	Mount(s.mux, c)
	b, _ := s.member("ana@example.com")
	r := b.get("/settings/api")
	if title != "Access tokens · Test Site" {
		t.Errorf("the page's title is %q", title)
	}
	if r.status != 200 || !strings.Contains(r.body, "<nav>site frame</nav>") || !strings.Contains(r.body, `action="/settings/api"`) {
		t.Fatalf("the page at its own path: %d\n%s", r.status, r.body)
	}
	// The site's frame has its own way back, so the plain page's link is
	// left out; and a site with no scopes shows no scope choices.
	if strings.Contains(r.body, "Back to your account") || strings.Contains(r.body, "scope.") {
		t.Errorf("the framed page:\n%s", r.body)
	}
	s.advance(11 * time.Minute)
	if r := b.post("/settings/api", url.Values{"name": {"x"}, "expires": {"90"}}); r.status != 303 || r.location != "/account/confirm?next=%2Fsettings%2Fapi" {
		t.Errorf("the confirm round trip from another path: %d -> %q", r.status, r.location)
	}
}

func TestMountChecksItsConfig(t *testing.T) {
	s := newSite(t, siteOptions{})
	for name, change := range map[string]func(*Config){
		"no token service": func(c *Config) { c.Tokens = nil },
		"no auth service":  func(c *Config) { c.Auth = nil },
		"no limiter":       func(c *Config) { c.Limiter = nil },
		"no page function": func(c *Config) { c.Page = nil },
		"a relative path":  func(c *Config) { c.Path = "tokens" },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("Mount accepted a config with %s", name)
				}
			}()
			c := s.config
			change(&c)
			Mount(mux{http.NewServeMux()}, c)
		}()
	}
}
