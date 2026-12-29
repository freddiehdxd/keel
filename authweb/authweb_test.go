package authweb

import (
	"context"
	"encoding/json"
	"github.com/a-h/templ"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// outbox collects the emails the site sends.
type outbox struct {
	mu   sync.Mutex
	sent []mail.Message
}

func (o *outbox) Send(_ context.Context, m mail.Message) error {
	if err := mail.Validate("Test Site <no-reply@example.com>", m); err != nil {
		return err
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.sent = append(o.sent, m)
	return nil
}

func (o *outbox) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.sent)
}

// last returns the newest email to an address.
func (o *outbox) last(t *testing.T, to string) mail.Message {
	t.Helper()
	o.mu.Lock()
	defer o.mu.Unlock()
	for i := len(o.sent) - 1; i >= 0; i-- {
		if strings.EqualFold(o.sent[i].To, to) {
			return o.sent[i]
		}
	}
	t.Fatalf("no email was sent to %s (%d sent in all)", to, len(o.sent))
	return mail.Message{}
}

var linkInMail = regexp.MustCompile(`https?://[^\s]+`)

// link returns the first address in an email's text that contains part.
func link(t *testing.T, m mail.Message, part string) *url.URL {
	t.Helper()
	for _, raw := range linkInMail.FindAllString(m.Text, -1) {
		if strings.Contains(raw, part) {
			u, err := url.Parse(raw)
			if err != nil {
				t.Fatal(err)
			}
			return u
		}
	}
	t.Fatalf("no link containing %q in:\n%s", part, m.Text)
	return nil
}

// mux adapts http.ServeMux to authweb.Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

// site is a running test site.
type site struct {
	t      *testing.T
	srv    *httptest.Server
	auth   *auth.Service
	mail   *outbox
	clock  *time.Time
	client *http.Client
}

type siteOptions struct {
	resolveUsername func(context.Context, string) (string, error)
	// layout is the site frame for the account screen; nil uses the plain one.
	layout    func(r *http.Request, p ui.Page, content templ.Component) templ.Component
	turnstile *cloudflare.Turnstile
	secure    bool
	// twoFactor gives the site the key two-step login needs.
	twoFactor bool
}

func newSite(t *testing.T, o siteOptions) *site {
	t.Helper()
	pool := keeltest.NewDB(t, auth.Migrations)
	r := keeltest.NewRedis(t)
	limiter := ratelimit.New(r)
	now := time.Now().UTC().Truncate(time.Second)
	s := &site{t: t, mail: &outbox{}, clock: &now}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	siteURL, _ := url.Parse("https://example.com")
	siteCfg := web.SiteConfig{URL: siteURL}
	var key auth.SecretKey
	if o.twoFactor {
		key = auth.SecretKey(strings.Repeat("k", 32))
	}
	s.auth = auth.New(pool, r, limiter, NewNotifier(s.mail, siteCfg, "Test Site", log), log, auth.Options{
		Password:  auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure:  !o.secure,
		SecretKey: key,
		Now:       func() time.Time { return *s.clock },
	})
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	m := mux{http.NewServeMux()}
	Mount(m, Config{
		ResolveUsername: o.resolveUsername,
		Auth:            s.auth,
		Turnstile:       o.turnstile,
		Limiter:         limiter,
		SiteName:        "Test Site",
		Page: func(r *http.Request, title string) ui.Page {
			return ui.Page{Meta: seo.Meta{Title: title}, Assets: assets}
		},
		Log:    log,
		Layout: o.layout,
	})
	m.Handle("GET /members", s.auth.RequireLogin(LoginPath)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "members area for "+auth.CurrentUser(r.Context()).Email)
	})))
	handler := web.ClientIP(web.SecureHeaders(web.SecurityOptions{Env: config.Test})(web.CSRF(s.auth.LoadUser(m))))
	s.srv = httptest.NewServer(handler)
	t.Cleanup(s.srv.Close)
	s.client = s.newClient()
	return s
}

// newClient returns a browser-like client with its own cookies that does not
// follow redirects, so tests can see them.
func (s *site) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

type response struct {
	status   int
	location string
	body     string
	header   http.Header
}

func (s *site) do(c *http.Client, method, path string, form url.Values, headers ...string) response {
	s.t.Helper()
	var body io.Reader
	if form != nil {
		body = strings.NewReader(form.Encode())
	}
	req, err := http.NewRequest(method, s.srv.URL+path, body)
	if err != nil {
		s.t.Fatal(err)
	}
	if form != nil {
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Sec-Fetch-Site", "same-origin")
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Windows NT 10.0) Chrome/130.0 Safari/537.36")
	for i := 0; i+1 < len(headers); i += 2 {
		if headers[i] == "Host" {
			req.Host = headers[i+1]
			continue
		}
		req.Header.Set(headers[i], headers[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return response{status: resp.StatusCode, location: resp.Header.Get("Location"), body: string(raw), header: resp.Header}
}

func (s *site) get(path string) response { return s.do(s.client, "GET", path, nil) }
func (s *site) post(path string, form url.Values) response {
	return s.do(s.client, "POST", path, form)
}

const password = "correct horse battery"

// register signs up and verifies an address with a fresh browser.
func (s *site) register(email string) {
	s.t.Helper()
	c := s.newClient()
	if r := s.do(c, "POST", pathSignup, url.Values{"email": {email}}); r.status != 303 {
		s.t.Fatalf("sign up: %d\n%s", r.status, r.body)
	}
	u := link(s.t, s.mail.last(s.t, email), pathVerify)
	if r := s.do(c, "POST", pathVerify, url.Values{"token": {u.Query().Get("token")}, "password": {password}}); r.status != 303 {
		s.t.Fatalf("verify: %d\n%s", r.status, r.body)
	}
}

func (s *site) logIn(c *http.Client, email, pw string) response {
	return s.do(c, "POST", pathLogin, url.Values{"email": {email}, "password": {pw}})
}

func TestTheWholeJourney(t *testing.T) {
	s := newSite(t, siteOptions{})

	// Sign up.
	if r := s.get(pathSignup); r.status != 200 || !strings.Contains(r.body, "Create your account") {
		t.Fatalf("sign-up page: %d", r.status)
	}
	r := s.post(pathSignup, url.Values{"email": {"Ana@Example.com"}})
	if r.status != 303 || r.location != pathSignupSent {
		t.Fatalf("sign up: %d -> %q\n%s", r.status, r.location, r.body)
	}
	if r := s.get(pathSignupSent); r.status != 200 || !strings.Contains(r.body, "Check your email") {
		t.Fatalf("sent page: %d", r.status)
	}

	// The link in the email opens a page that asks for a password; only
	// posting that form uses the link.
	msg := s.mail.last(t, "Ana@Example.com")
	verify := link(t, msg, pathVerify)
	if verify.Scheme != "https" || verify.Host != "example.com" {
		t.Fatalf("the emailed link points at %s; it must use the site's own address", verify)
	}
	if !strings.Contains(msg.HTML, "Finish creating account") || !strings.Contains(msg.Subject, "Test Site") {
		t.Fatalf("verification email: %q\n%s", msg.Subject, msg.HTML)
	}
	token := verify.Query().Get("token")
	page := s.get(pathVerify + "?token=" + url.QueryEscape(token))
	if page.status != 200 || !strings.Contains(page.body, `name="token" value="`+token+`"`) || !strings.Contains(page.body, `method="post"`) ||
		!strings.Contains(page.body, `name="password"`) || !strings.Contains(page.body, "Ana@Example.com") {
		t.Fatalf("verify page: %d\n%s", page.status, page.body)
	}
	// Opening the page any number of times does not use the link.
	if again := s.get(pathVerify + "?token=" + url.QueryEscape(token)); again.status != 200 {
		t.Fatalf("opening the link a second time: %d", again.status)
	}
	if page.header.Get("Referrer-Policy") != "no-referrer" || page.header.Get("Cache-Control") != "no-store" {
		t.Errorf("a page reached by an emailed link: Referrer-Policy %q, Cache-Control %q", page.header.Get("Referrer-Policy"), page.header.Get("Cache-Control"))
	}
	// Before the button is pressed there is still no account.
	if r := s.logIn(s.newClient(), "ana@example.com", password); r.status != 401 {
		t.Fatalf("login before verifying: %d", r.status)
	}
	// A password that cannot be used is refused without spending the link.
	r = s.post(pathVerify, url.Values{"token": {token}, "password": {"short"}})
	if r.status != 422 || !strings.Contains(r.body, "use at least 10 characters") || !strings.Contains(r.body, `name="token" value="`+token+`"`) {
		t.Fatalf("weak password on the verify page: %d\n%s", r.status, r.body)
	}
	r = s.post(pathVerify, url.Values{"token": {token}, "password": {password}})
	if r.status != 303 || r.location != "/login" {
		t.Fatalf("verify: %d -> %q", r.status, r.location)
	}
	if r := s.post(pathVerify, url.Values{"token": {token}, "password": {password}}); r.status != http.StatusGone || !strings.Contains(r.body, "does not work any more") {
		t.Fatalf("using the link twice: %d", r.status)
	}
	if r := s.get(pathVerify + "?token=" + url.QueryEscape(token)); r.status != http.StatusGone {
		t.Fatalf("opening a used link: %d", r.status)
	}

	// Log in.
	if r := s.get(r.location); !strings.Contains(r.body, "Your account is ready") {
		t.Fatalf("login page does not show the notice:\n%s", r.body)
	}
	r = s.logIn(s.client, "ana@example.com", password)
	if r.status != 303 || r.location != pathAccount {
		t.Fatalf("login: %d -> %q\n%s", r.status, r.location, r.body)
	}
	account := s.get(pathAccount)
	if account.status != 200 || !strings.Contains(account.body, "You log in as Ana@Example.com.") || !strings.Contains(account.body, "Chrome on Windows") || !strings.Contains(account.body, "This device") {
		t.Fatalf("account page: %d\n%s", account.status, account.body)
	}
	if account.header.Get("Cache-Control") != "no-store" {
		t.Errorf("account page Cache-Control = %q", account.header.Get("Cache-Control"))
	}
	if r := s.get("/members"); r.status != 200 || r.body != "members area for Ana@Example.com" {
		t.Fatalf("members page: %d %q", r.status, r.body)
	}
	// A logged-in visitor is sent away from the log-in screen.
	if r := s.get(pathLogin); r.status != 303 || r.location != pathAccount {
		t.Fatalf("login page while logged in: %d -> %q", r.status, r.location)
	}

	// Change the password (the login is fresh, so no confirmation is asked).
	r = s.post(pathAccountPassword, url.Values{"password": {"short"}})
	if r.status != 422 || !strings.Contains(r.body, "use at least 10 characters") {
		t.Fatalf("weak password: %d", r.status)
	}
	r = s.post(pathAccountPassword, url.Values{"password": {"a brand new password"}})
	if r.status != 303 || r.location != "/account" {
		t.Fatalf("change password: %d -> %q\n%s", r.status, r.location, r.body)
	}
	if got := s.mail.last(t, "Ana@Example.com"); !strings.Contains(got.Subject, "password was changed") {
		t.Fatalf("no password-changed email; last was %q", got.Subject)
	}
	if r := s.get(pathAccount); r.status != 200 {
		t.Fatalf("the session did not survive its own password change: %d", r.status)
	}

	// Log out, which must be a POST.
	if r := s.get(pathLogout); r.status != http.StatusMethodNotAllowed {
		t.Fatalf("GET /logout: %d; logging out must need a POST", r.status)
	}
	r = s.post(pathLogout, url.Values{})
	if r.status != 303 || r.location != "/login" {
		t.Fatalf("logout: %d -> %q", r.status, r.location)
	}
	if r := s.get(pathAccount); r.status != 303 || r.location != "/login?next=%2Faccount" {
		t.Fatalf("account page after logout: %d -> %q", r.status, r.location)
	}

	// Reset the password.
	if r := s.post(pathForgot, url.Values{"email": {"ana@example.com"}}); r.status != 303 || r.location != pathForgotSent {
		t.Fatalf("forgot: %d -> %q", r.status, r.location)
	}
	reset := link(t, s.mail.last(t, "Ana@Example.com"), pathReset)
	resetToken := reset.Query().Get("token")
	if p := s.get(pathReset + "?token=" + url.QueryEscape(resetToken)); p.status != 200 || !strings.Contains(p.body, resetToken) || p.header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("reset page: %d", p.status)
	}
	r = s.post(pathReset, url.Values{"token": {resetToken}, "password": {"password123"}})
	if r.status != 422 || !strings.Contains(r.body, "most commonly used") || !strings.Contains(r.body, resetToken) {
		t.Fatalf("weak password on reset: %d\n%s", r.status, r.body)
	}
	r = s.post(pathReset, url.Values{"token": {resetToken}, "password": {"the third password"}})
	if r.status != 303 || r.location != "/login" {
		t.Fatalf("reset: %d -> %q", r.status, r.location)
	}
	if r := s.logIn(s.client, "ana@example.com", "the third password"); r.status != 303 {
		t.Fatalf("login with the reset password: %d", r.status)
	}

	// Delete the account.
	r = s.post(pathAccountDelete, url.Values{"confirm": {"delete"}})
	if r.status != 422 || !strings.Contains(r.body, "capital letters") {
		t.Fatalf("delete without the exact word: %d", r.status)
	}
	r = s.post(pathAccountDelete, url.Values{"confirm": {"DELETE"}})
	if r.status != 303 || r.location != "/login" {
		t.Fatalf("delete: %d -> %q\n%s", r.status, r.location, r.body)
	}
	if r := s.logIn(s.newClient(), "ana@example.com", "the third password"); r.status != 401 {
		t.Fatalf("login after deleting: %d", r.status)
	}
}

// blank removes what legitimately differs between two responses for two
// different inputs: the address the form echoes back, and the per-request
// policy nonce.
func blank(r response, email string) string {
	body := strings.ReplaceAll(r.body, email, "EMAIL")
	body = regexp.MustCompile(`nonce="[^"]+"`).ReplaceAllString(body, `nonce="N"`)
	// Headers that could give the game away: what is cached, whether a wait
	// is announced, and which cookies are set (by name).
	var cookies []string
	for _, c := range r.header.Values("Set-Cookie") {
		name, _, _ := strings.Cut(c, "=")
		cookies = append(cookies, name)
	}
	headers := "cache=" + r.header.Get("Cache-Control") + " retry=" + r.header.Get("Retry-After") +
		" referrer=" + r.header.Get("Referrer-Policy") + " cookies=" + strings.Join(cookies, ",")
	return itoa(r.status) + " " + r.location + "\n" + headers + "\n" + body
}

func TestKnownAndUnknownAddressesGetIdenticalResponses(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("known@example.com")

	known := s.do(s.newClient(), "POST", pathSignup, url.Values{"email": {"known@example.com"}})
	unknown := s.do(s.newClient(), "POST", pathSignup, url.Values{"email": {"fresh@example.com"}})
	if blank(known, "known@example.com") != blank(unknown, "fresh@example.com") {
		t.Errorf("sign up differs:\nknown:   %s\nunknown: %s", blank(known, "known@example.com"), blank(unknown, "fresh@example.com"))
	}

	known = s.logIn(s.newClient(), "known@example.com", "the wrong password")
	unknown = s.logIn(s.newClient(), "nobody@example.com", "the wrong password")
	if known.status != 401 || blank(known, "known@example.com") != blank(unknown, "nobody@example.com") {
		t.Errorf("failed login differs (status %d and %d)", known.status, unknown.status)
	}

	known = s.do(s.newClient(), "POST", pathForgot, url.Values{"email": {"known@example.com"}})
	unknown = s.do(s.newClient(), "POST", pathForgot, url.Values{"email": {"nobody@example.com"}})
	garbage := s.do(s.newClient(), "POST", pathForgot, url.Values{"email": {"not an address"}})
	if blank(known, "known@example.com") != blank(unknown, "nobody@example.com") || blank(known, "known@example.com") != blank(garbage, "not an address") {
		t.Errorf("reset request differs: %d %q / %d %q / %d %q", known.status, known.location, unknown.status, unknown.location, garbage.status, garbage.location)
	}
	// The owner of the known address was told someone tried to sign up.
	if got := s.mail.last(t, "known@example.com"); !strings.Contains(got.Subject, "Reset your") {
		t.Fatalf("last email to the known address: %q", got.Subject)
	}
}

func TestInputIsValidatedAndEscaped(t *testing.T) {
	s := newSite(t, siteOptions{})
	r := s.post(pathSignup, url.Values{"email": {`"><script>alert(1)</script>`}})
	if r.status != 422 || !strings.Contains(r.body, "Enter a valid email address") {
		t.Fatalf("malformed address: %d", r.status)
	}
	if strings.Contains(r.body, "<script>alert(1)") {
		t.Fatal("the address was echoed back unescaped")
	}
	if s.mail.count() != 0 {
		t.Fatal("an email was sent for an invalid sign-up")
	}
	// A refused password is never echoed back into the page.
	s.post(pathSignup, url.Values{"email": {"p@example.com"}})
	token := link(t, s.mail.last(t, "p@example.com"), pathVerify).Query().Get("token")
	r = s.post(pathVerify, url.Values{"token": {token}, "password": {"p@example.com"}})
	if r.status != 422 || !strings.Contains(r.body, "cannot be your email address") {
		t.Fatalf("the address as password: %d", r.status)
	}
	if strings.Contains(r.body, `value="p@example.com"`) {
		t.Fatal("the password was echoed back into the page")
	}
}

func TestReturnPathAfterLogin(t *testing.T) {
	cases := map[string]string{
		"/members":                      "/members",
		"/members?tab=2&x=y":            "/members?tab=2&x=y",
		"https://evil.example/":         pathAccount,
		"//evil.example/":               pathAccount,
		`/\evil.example`:                pathAccount,
		`\\evil.example`:                pathAccount,
		"/ok\r\nSet-Cookie: x=y":        pathAccount,
		"javascript:alert(1)":           pathAccount,
		"members":                       pathAccount,
		"":                              pathAccount,
		"/" + strings.Repeat("a", 3000): pathAccount,
	}
	for in, want := range cases {
		if got := safeNext(in, pathAccount); got != want {
			t.Errorf("safeNext(%q) = %q, want %q", in, got, want)
		}
	}

	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	// The members page sends a logged-out visitor to log in and back.
	r := s.get("/members")
	if r.status != 303 || r.location != "/login?next=%2Fmembers" {
		t.Fatalf("members logged out: %d -> %q", r.status, r.location)
	}
	form := s.get(r.location)
	if !strings.Contains(form.body, `name="next" value="/members"`) {
		t.Fatalf("the login form does not carry the return path:\n%s", form.body)
	}
	r = s.do(s.client, "POST", pathLogin, url.Values{"email": {"p@example.com"}, "password": {password}, "next": {"/members"}})
	if r.status != 303 || r.location != "/members" {
		t.Fatalf("login with a return path: %d -> %q", r.status, r.location)
	}
	c := s.newClient()
	r = s.do(c, "POST", pathLogin, url.Values{"email": {"p@example.com"}, "password": {password}, "next": {"https://evil.example/steal"}})
	if r.status != 303 || r.location != pathAccount {
		t.Fatalf("login with an outside return address: %d -> %q", r.status, r.location)
	}
	// An outside address in the query never reaches the form either.
	if form := s.do(s.newClient(), "GET", "/login?next=https%3A%2F%2Fevil.example%2F", nil); strings.Contains(form.body, "evil.example") {
		t.Fatal("an outside return address was put into the login form")
	}
}

func fakeTurnstile(t *testing.T, answer string, status int) *cloudflare.Turnstile {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if r.PostForm.Get("response") == "good-token" {
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "hostname": "example.com"})
			return
		}
		_, _ = io.WriteString(w, answer)
	}))
	t.Cleanup(srv.Close)
	// Send what would go to Cloudflare to the local server instead.
	target, _ := url.Parse(srv.URL)
	client := &http.Client{Timeout: 5 * time.Second, Transport: redirectTo{target}}
	return cloudflare.NewTurnstile(cloudflare.TurnstileConfig{SiteKey: "site-key-123", Secret: "secret"}, "example.com", client)
}

// redirectTo is an HTTP transport that sends every request to one server,
// whatever address it was meant for.
type redirectTo struct{ target *url.URL }

func (rt redirectTo) RoundTrip(req *http.Request) (*http.Response, error) {
	req = req.Clone(req.Context())
	req.URL.Scheme, req.URL.Host = rt.target.Scheme, rt.target.Host
	return http.DefaultTransport.RoundTrip(req)
}

func TestBotCheckGuardsTheFormsThatSendEmail(t *testing.T) {
	s := newSite(t, siteOptions{turnstile: fakeTurnstile(t, `{"success":false}`, 200)})
	for _, p := range []string{pathSignup, pathLogin, pathForgot} {
		page := s.get(p)
		if !strings.Contains(page.body, `data-sitekey="site-key-123"`) || !strings.Contains(page.body, cloudflare.TurnstileScript) {
			t.Errorf("%s shows no bot check", p)
		}
		nonce := regexp.MustCompile(`'nonce-([^']+)'`).FindStringSubmatch(page.header.Get("Content-Security-Policy"))
		if nonce == nil || !strings.Contains(page.body, `api.js" async defer nonce="`+nonce[1]+`"`) {
			t.Errorf("%s: the bot-check script does not carry the page's nonce", p)
		}
	}
	// Without a token, or with a bad one, nothing happens.
	for _, form := range []url.Values{
		{"email": {"p@example.com"}, "password": {password}},
		{"email": {"p@example.com"}, "password": {password}, cloudflare.TurnstileField: {"bad-token"}},
	} {
		if r := s.post(pathSignup, form); r.status != 422 || !strings.Contains(r.body, "not a bot did not pass") {
			t.Fatalf("sign up without passing the check: %d", r.status)
		}
		if r := s.post(pathForgot, form); r.status != 422 {
			t.Fatalf("reset without passing the check: %d", r.status)
		}
		if r := s.post(pathLogin, form); r.status != 422 {
			t.Fatalf("login without passing the check: %d", r.status)
		}
	}
	if s.mail.count() != 0 {
		t.Fatalf("%d email(s) were sent although the bot check failed", s.mail.count())
	}
	// With a good token the form goes through.
	r := s.post(pathSignup, url.Values{"email": {"p@example.com"}, "password": {password}, cloudflare.TurnstileField: {"good-token"}})
	if r.status != 303 || s.mail.count() != 1 {
		t.Fatalf("sign up with a good token: %d, %d email(s)", r.status, s.mail.count())
	}
}

func TestBotCheckUnavailableRefusesTheForm(t *testing.T) {
	s := newSite(t, siteOptions{turnstile: fakeTurnstile(t, `oops`, 502)})
	r := s.post(pathSignup, url.Values{"email": {"p@example.com"}, "password": {password}, cloudflare.TurnstileField: {"some-token"}})
	if r.status != http.StatusServiceUnavailable || !strings.Contains(r.body, "could not be completed") {
		t.Fatalf("with Cloudflare down: %d; the form must be refused, not let through", r.status)
	}
	if s.mail.count() != 0 {
		t.Fatal("an email was sent although the bot check could not run")
	}
}

func TestFormsAreRateLimitedByClient(t *testing.T) {
	s := newSite(t, siteOptions{})
	var last response
	for i := 0; i < 6; i++ {
		last = s.do(s.newClient(), "POST", pathSignup, url.Values{"email": {"p" + itoa(i) + "@example.com"}})
	}
	if last.status != http.StatusTooManyRequests || last.header.Get("Retry-After") == "" {
		t.Fatalf("the sixth sign-up in an hour from one client: %d", last.status)
	}
	if s.mail.count() != 5 {
		t.Fatalf("%d emails sent, want 5", s.mail.count())
	}
}

func TestLoginBackoffShowsAWaitMessage(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	c := s.newClient()
	for i := 0; i < 5; i++ {
		if r := s.logIn(c, "p@example.com", "the wrong password"); r.status != 401 {
			t.Fatalf("failure %d: %d", i+1, r.status)
		}
	}
	r := s.logIn(c, "p@example.com", password)
	if r.status != http.StatusTooManyRequests || !strings.Contains(r.body, "Too many attempts. Please wait 30 seconds") || r.header.Get("Retry-After") == "" {
		t.Fatalf("after five failures: %d\n%s", r.status, r.body)
	}
}

func TestCrossSitePostsAreRefused(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	r := s.do(s.client, "POST", pathLogout, url.Values{}, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.status != http.StatusForbidden {
		t.Fatalf("a cross-site logout: %d", r.status)
	}
	if r := s.get(pathAccount); r.status != 200 {
		t.Fatalf("the cross-site request logged the visitor out: %d", r.status)
	}
	r = s.do(s.client, "POST", pathAccountDelete, url.Values{"confirm": {"DELETE"}}, "Sec-Fetch-Site", "cross-site", "Origin", "https://evil.example")
	if r.status != http.StatusForbidden {
		t.Fatalf("a cross-site account deletion: %d", r.status)
	}
}

func TestSensitiveActionsAskToConfirmAfterTenMinutes(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	*s.clock = s.clock.Add(11 * time.Minute)

	for path, form := range map[string]url.Values{
		pathAccountPassword: {"password": {"a brand new password"}},
		pathAccountEmail:    {"email": {"new@example.com"}},
		pathAccountDelete:   {"confirm": {"DELETE"}},
	} {
		r := s.post(path, form)
		if r.status != 303 || r.location != "/account/confirm?next=%2Faccount" {
			t.Fatalf("%s with an old login: %d -> %q", path, r.status, r.location)
		}
	}
	page := s.get("/account/confirm?next=%2Faccount")
	if page.status != 200 || !strings.Contains(page.body, "Confirm it is you") || !strings.Contains(page.body, `name="password"`) {
		t.Fatalf("confirm page: %d\n%s", page.status, page.body)
	}
	if r := s.post(pathConfirm, url.Values{"password": {"the wrong password"}, "next": {"/account"}}); r.status != 401 || !strings.Contains(r.body, "That password is incorrect") {
		t.Fatalf("wrong password on confirm: %d", r.status)
	}
	r := s.post(pathConfirm, url.Values{"password": {password}, "next": {"https://evil.example/"}})
	if r.status != 303 || r.location != "/account" {
		t.Fatalf("confirm: %d -> %q", r.status, r.location)
	}
	// Now the change goes through, and the email flow completes.
	if r := s.post(pathAccountEmail, url.Values{"email": {"new@example.com"}}); r.status != 303 || r.location != "/account" {
		t.Fatalf("email change after confirming: %d -> %q", r.status, r.location)
	}
	confirm := link(t, s.mail.last(t, "new@example.com"), pathEmailConfirm)
	confirmPath := pathEmailConfirm + "?token=" + url.QueryEscape(confirm.Query().Get("token"))
	// The link alone is not enough: someone who is not logged in is sent to
	// log in first and brought back to it afterwards.
	stranger := s.newClient()
	if r := s.do(stranger, "GET", confirmPath, nil); r.status != 303 || r.location != "/login?next="+url.QueryEscape(confirmPath) {
		t.Fatalf("the email-change link without a login: %d -> %q", r.status, r.location)
	}
	if r := s.do(stranger, "POST", pathEmailConfirm, url.Values{"token": {confirm.Query().Get("token")}}); r.status != 303 || !strings.HasPrefix(r.location, "/login") {
		t.Fatalf("posting the email-change link without a login: %d -> %q", r.status, r.location)
	}
	if p := s.get(confirmPath); p.status != 200 || p.header.Get("Referrer-Policy") != "no-referrer" {
		t.Fatalf("email confirm page: %d", p.status)
	}
	if r := s.post(pathEmailConfirm, url.Values{"token": {confirm.Query().Get("token")}}); r.status != 303 || r.location != "/account" {
		t.Fatalf("email confirm: %d -> %q", r.status, r.location)
	}
	if !strings.Contains(s.get(pathAccount).body, "You log in as new@example.com.") {
		t.Fatal("the account page still shows the old address")
	}
	if got := s.mail.last(t, "p@example.com"); !strings.Contains(got.Subject, "email for your Test Site account was changed") {
		t.Fatalf("the old address was not told; last email: %q", got.Subject)
	}
}

func TestSessionsCanBeEnded(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	other := s.newClient()
	s.logIn(other, "p@example.com", password)

	page := s.get(pathAccount)
	ids := regexp.MustCompile(`name="id" value="([0-9a-f]{64})"`).FindAllStringSubmatch(page.body, -1)
	if len(ids) != 1 {
		t.Fatalf("the account page offers %d sessions to end, want 1 (not the current one)", len(ids))
	}
	if r := s.post(pathSessionEnd, url.Values{"id": {ids[0][1]}}); r.status != 303 {
		t.Fatalf("end session: %d", r.status)
	}
	if r := s.do(other, "GET", pathAccount, nil); r.status != 303 {
		t.Fatalf("the ended session still works: %d", r.status)
	}
	s.logIn(other, "p@example.com", password)
	if r := s.post(pathSessionEndOthers, url.Values{}); r.status != 303 || r.location != "/account" {
		t.Fatalf("end others: %d -> %q", r.status, r.location)
	}
	if r := s.do(other, "GET", pathAccount, nil); r.status != 303 {
		t.Fatal("'log out everywhere else' left another session")
	}
	if r := s.get(pathAccount); r.status != 200 {
		t.Fatal("'log out everywhere else' ended the current session")
	}
}

// Links in emails must never follow the Host header of the request that
// caused them: an attacker could otherwise have a reset link for someone
// else point at the attacker's own site.
func TestEmailLinksIgnoreTheRequestHost(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	r := s.do(s.newClient(), "POST", pathForgot, url.Values{"email": {"p@example.com"}}, "Host", "evil.example")
	if r.status != 303 {
		t.Fatalf("forgot: %d", r.status)
	}
	msg := s.mail.last(t, "p@example.com")
	if strings.Contains(msg.Text, "evil.example") || strings.Contains(msg.HTML, "evil.example") {
		t.Fatalf("the reset email follows the request's Host header:\n%s", msg.Text)
	}
	if u := link(t, msg, pathReset); u.Host != "example.com" {
		t.Fatalf("reset link host = %q", u.Host)
	}
}

func TestSecureCookies(t *testing.T) {
	s := newSite(t, siteOptions{secure: true})
	s.register("p@example.com")
	r := s.logIn(s.newClient(), "p@example.com", password)
	if r.status != 303 {
		t.Fatalf("login: %d", r.status)
	}
	cookies := r.header.Values("Set-Cookie")
	if len(cookies) != 2 {
		t.Fatalf("cookies = %v", cookies)
	}
	for _, c := range cookies {
		if !strings.HasPrefix(c, "__Host-keel_") {
			t.Errorf("cookie without the __Host- prefix: %s", c)
		}
		for _, flag := range []string{"Secure", "HttpOnly", "SameSite=Lax", "Path=/"} {
			if !strings.Contains(c, flag) {
				t.Errorf("cookie lacks %s: %s", flag, c)
			}
		}
		if strings.Contains(c, "Domain=") {
			t.Errorf("cookie has a Domain: %s", c)
		}
	}
}

func TestOversizedFormIsRefused(t *testing.T) {
	s := newSite(t, siteOptions{})
	r := s.post(pathSignup, url.Values{"email": {"p@example.com"}, "padding": {strings.Repeat("x", 200_000)}})
	if r.status != http.StatusBadRequest {
		t.Fatalf("a 200 KB form: %d", r.status)
	}
}

func TestScreensHaveNoInlineCode(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("p@example.com")
	s.logIn(s.client, "p@example.com", password)
	for _, p := range []string{pathAccount, pathConfirm, pathEmailConfirm + "?token=x"} {
		checkNoInline(t, p, s.get(p).body)
	}
	fresh := s.newClient()
	s.do(fresh, "POST", pathSignup, url.Values{"email": {"pending@example.com"}})
	pending := link(t, s.mail.last(t, "pending@example.com"), pathVerify).Query().Get("token")
	for _, p := range []string{pathSignup, pathSignupSent, pathLogin, pathForgot, pathForgotSent, pathVerify + "?token=" + url.QueryEscape(pending), pathReset + "?token=x"} {
		r := s.do(fresh, "GET", p, nil)
		if r.status != 200 {
			t.Errorf("%s: %d", p, r.status)
		}
		checkNoInline(t, p, r.body)
		if !strings.Contains(r.body, `<meta name="robots" content="noindex">`) {
			t.Errorf("%s may be indexed by search engines", p)
		}
	}
}

func checkNoInline(t *testing.T, name, body string) {
	t.Helper()
	if strings.Contains(body, "<style") || regexp.MustCompile(`\sstyle=`).MatchString(body) || regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(body) {
		t.Errorf("%s has an inline style or handler", name)
	}
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(tag, "src=") {
			t.Errorf("%s has an inline script: %s", name, tag)
		}
	}
}

// Every message a screen or email asks for must exist, and no message may be
// left behind unused.
func TestEveryMessageExistsAndIsUsed(t *testing.T) {
	used := map[string]bool{}
	keyUse := regexp.MustCompile(`"(auth\.[a-z0-9_.]+)"`)
	files, _ := filepath.Glob("*")
	for _, f := range files {
		if !(strings.HasSuffix(f, ".templ") || strings.HasSuffix(f, ".go")) || strings.HasSuffix(f, "_test.go") || strings.HasSuffix(f, "_templ.go") || f == "messages.go" {
			continue
		}
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range keyUse.FindAllStringSubmatch(string(data), -1) {
			used[m[1]] = true
			if !ui.HasMessage("en", m[1]) {
				t.Errorf("%s uses message %q, which is not in the catalog", f, m[1])
			}
		}
	}
	if len(used) < 50 {
		t.Fatalf("only %d message keys were found in use; the scan is broken", len(used))
	}
	for _, key := range ui.MessageKeys("en") {
		if strings.HasPrefix(key, "auth.") && !used[key] {
			t.Errorf("message %q is in the catalog but nothing uses it", key)
		}
	}
}

// What happened after an action is told through the flash cookie: it shows on
// the next page once, the address stays clean, and a link cannot make the
// site say it.
func TestNoticesShowOnceAndCannotBeForged(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("ana@example.com")
	const loggedOut = "You are logged out"

	if r := s.get(pathLogin + "?notice=logged-out"); r.status != 200 || strings.Contains(r.body, loggedOut) {
		t.Fatalf("a notice named in the address was shown: %d", r.status)
	}
	if r := s.logIn(s.client, "ana@example.com", password); r.status != 303 {
		t.Fatalf("login: %d", r.status)
	}
	r := s.post(pathLogout, url.Values{})
	if r.status != 303 || r.location != pathLogin {
		t.Fatalf("logout: %d -> %q", r.status, r.location)
	}
	if c := r.header.Get("Set-Cookie"); !strings.Contains(strings.Join(r.header.Values("Set-Cookie"), ";"), "keel_flash=") {
		t.Fatalf("logout set no flash cookie: %q", c)
	}
	first := s.get(pathLogin)
	if !strings.Contains(first.body, loggedOut) {
		t.Fatalf("the next page does not say what happened:\n%s", first.body)
	}
	if first.header.Get("Cache-Control") != "no-store" {
		t.Errorf("a page with a one-time message may be stored: %q", first.header.Get("Cache-Control"))
	}
	if second := s.get(pathLogin); strings.Contains(second.body, loggedOut) {
		t.Error("the message showed a second time")
	}
}

// A site can put the account screen inside its own frame. The centred
// screens keep theirs.
func TestAccountScreenUsesTheSiteLayout(t *testing.T) {
	s := newSite(t, siteOptions{layout: func(_ *http.Request, p ui.Page, content templ.Component) templ.Component {
		return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			if _, err := io.WriteString(w, "<site-frame data-title=\""+p.Title+"\">"); err != nil {
				return err
			}
			if err := content.Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, "</site-frame>")
			return err
		})
	}})
	s.register("ana@example.com")
	if r := s.get(pathLogin); strings.Contains(r.body, "<site-frame") {
		t.Error("the log-in screen was put in the site frame")
	}
	s.logIn(s.client, "ana@example.com", password)
	r := s.get(pathAccount)
	if r.status != 200 || !strings.Contains(r.body, `<site-frame data-title="Your account · Test Site">`) || !strings.Contains(r.body, "ana@example.com") {
		t.Fatalf("account page: %d\n%.600s", r.status, r.body)
	}
	if strings.Count(r.body, "<site-frame") != 1 || !strings.HasSuffix(strings.TrimSpace(r.body), "</site-frame>") {
		t.Errorf("the frame does not wrap the page exactly once")
	}
}

// Ending a session asks first, through the shared confirm dialog. Deleting
// the account keeps its typed word instead, which also works without
// scripts.
func TestSessionFormsAskFirst(t *testing.T) {
	s := newSite(t, siteOptions{})
	s.register("ana@example.com")
	s.logIn(s.client, "ana@example.com", password)
	s.logIn(s.newClient(), "ana@example.com", password)
	body := s.get(pathAccount).body
	if got := strings.Count(body, "data-keel-confirm="); got != 2 {
		t.Fatalf("%d forms ask first, want the other session and \"everywhere else\":\n%s", got, body)
	}
	i := strings.Index(body, `action="`+pathAccountDelete+`"`)
	if i < 0 {
		t.Fatal("no delete form")
	}
	tag := body[strings.LastIndex(body[:i], "<form"):]
	tag = tag[:strings.Index(tag, ">")]
	if strings.Contains(tag, "data-keel-confirm") || !strings.Contains(body, `name="confirm"`) {
		t.Errorf("the delete form should ask for its typed word, not a dialog: %s", tag)
	}
}

func TestUsernameLogin(t *testing.T) {
	const email = "member@example.com"
	s := newSite(t, siteOptions{resolveUsername: func(_ context.Context, name string) (string, error) {
		if name == "reader" {
			return email, nil
		}
		return "", nil
	}})
	s.register(email)
	if r := s.get(pathLogin); !strings.Contains(r.body, "Username or email address") || strings.Contains(r.body, `type="email"`) {
		t.Fatal("expected text login field")
	}
	if r := s.logIn(s.client, "reader", "wrong"); r.status != 401 || strings.Contains(r.body, email) {
		t.Fatalf("failed username login should not disclose email, status %d", r.status)
	}
	*s.clock = s.clock.Add(time.Minute)
	if r := s.logIn(s.client, "reader", password); r.status != 303 {
		t.Fatalf("username login status %d", r.status)
	}
	if r := s.get("/members"); !strings.Contains(r.body, email) {
		t.Fatal("wrong member")
	}
	if r := s.logIn(s.newClient(), email, password); r.status != 303 {
		t.Fatalf("email login status %d", r.status)
	}
}
