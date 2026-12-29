package paymentsweb

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/payments/stripe"
	"github.com/freddiehdxd/keel/payments/stripe/stripefake"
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

func (o *outbox) all() []mail.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]mail.Message(nil), o.sent...)
}

// silent implements auth.Notifier and sends nothing.
type silent struct{}

func (silent) VerifySignUp(context.Context, string, string)           {}
func (silent) AccountExists(context.Context, string)                  {}
func (silent) PasswordReset(context.Context, string, string)          {}
func (silent) PasswordChanged(context.Context, string)                {}
func (silent) NewLogin(context.Context, string, auth.Meta, time.Time) {}
func (silent) ConfirmEmailChange(context.Context, string, string)     {}
func (silent) EmailChanged(context.Context, string)                   {}
func (silent) GoogleLinked(context.Context, string)                   {}
func (silent) TwoFactorEnabled(context.Context, string)               {}
func (silent) TwoFactorDisabled(context.Context, string)              {}
func (silent) RecoveryCodesRegenerated(context.Context, string)       {}
func (silent) RecoveryCodeUsed(context.Context, string, int)          {}

// transfer is a second provider, of the kind the screens must not trip
// over: it sells one-time and prepaid prices only, keeps no customer
// records and has no billing portal.
type transfer struct{}

func (transfer) Name() string                { return "transfer" }
func (transfer) Sells(p payments.Price) bool { return p.Kind() != payments.Recurring }
func (transfer) HasPortal() bool             { return false }
func (transfer) Portal(context.Context, payments.PortalInput) (string, error) {
	return "", payments.ErrNoPortal
}
func (transfer) Checkout(_ context.Context, in payments.CheckoutInput) (string, error) {
	if in.Price.ID == "team-life" {
		// An address of the kind Stripe really returns: a fragment full of
		// characters that must reach the browser exactly as they are.
		return transferLong, nil
	}
	return "https://transfer.example/pay/" + in.Price.ID, nil
}

const transferLong = "https://transfer.example/c/pay/cs_live_a1B2#fidkdWxOYHwnPyd1blpxYHZxWjA0S3%2FxPScpJ2N3amhWYHdzYHcnP3F3cGApJ2lkfGpwcVF8dWAnPyd2bGtiaWBabHFgaCcp"

func (transfer) ParseWebhook(context.Context, *http.Request) ([]payments.Event, error) {
	return nil, nil
}

// mux adapts http.ServeMux to Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

const testKey = "sk_test_keelFakeKey0000000000"

const password = "correct horse battery"

var day = 24 * time.Hour

func catalog() []payments.Plan {
	return []payments.Plan{
		{ID: "free", Name: "Starter", Description: "For trying things out.", Features: []string{"One project"}, Grants: []string{"starter"}},
		{
			ID: "pro", Name: "Pro", Description: "For people who do this for a living.",
			Features: []string{"Unlimited projects", "Priority support"}, Grants: []string{"pro"},
			Prices: []payments.Price{
				{ID: "pro-monthly", Amount: 900, Currency: "usd", Every: payments.Month, Refs: map[string]string{"stripe": "price_month"}},
				{ID: "pro-yearly", Amount: 9000, Currency: "usd", Every: payments.Year, Refs: map[string]string{"stripe": "price_year"}},
				{ID: "pro-30d", Amount: 1000, Currency: "usd", Period: 30 * day},
			},
		},
		{
			ID: "team", Name: "Team", Features: []string{"Everything in Pro", "Shared projects"}, Grants: []string{"pro", "team"},
			Prices: []payments.Price{
				{ID: "team-monthly", Amount: 2900, Currency: "usd", Every: payments.Month, Refs: map[string]string{"stripe": "price_team"}},
				{ID: "team-life", Amount: 49900, Currency: "usd"},
			},
		},
	}
}

type site struct {
	t      *testing.T
	srv    *httptest.Server
	auth   *auth.Service
	pay    *payments.Service
	fake   *stripefake.Server
	pool   *pgxpool.Pool
	mail   *outbox
	logs   *bytes.Buffer
	assets *web.Assets
	mux    mux
	client *http.Client
	user   *auth.User
}

type siteOptions struct {
	// providers adds the second provider next to Stripe.
	two bool
	// change edits the Config before Mount.
	change func(*Config)
	// layout is the site frame; nil uses the plain one.
	layout func(r *http.Request, p ui.Page, content templ.Component) templ.Component
}

func newSite(t *testing.T, o siteOptions) *site {
	t.Helper()
	s := &site{t: t, mail: &outbox{}, logs: &bytes.Buffer{}}
	s.pool = keeltest.NewDB(t, auth.Migrations, payments.Migrations)
	rd := keeltest.NewRedis(t)
	limiter := ratelimit.New(rd)
	log := slog.New(slog.NewTextHandler(s.logs, nil))
	s.auth = auth.New(s.pool, rd, limiter, silent{}, log, auth.Options{
		Password: auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure: true,
	})

	s.fake = stripefake.New(testKey)
	t.Cleanup(s.fake.Close)
	s.fake.AddPrice("price_month", 900, "usd", "month")
	s.fake.AddPrice("price_year", 9000, "usd", "year")
	s.fake.AddPrice("price_team", 2900, "usd", "month")
	sp, err := stripe.New(&stripe.Config{SecretKey: testKey, WebhookSecret: config.Secret(s.fake.WebhookSecret), URL: s.fake.URL}, config.Test, log)
	if err != nil {
		t.Fatal(err)
	}
	providers := []payments.Provider{sp}
	if o.two {
		providers = append(providers, transfer{})
	}
	s.pay = payments.New(s.pool, log, payments.Options{Plans: catalog(), Providers: providers})
	s.auth.OnDelete(s.pay.DeleteOwner)

	leave, err := os.ReadFile(filepath.Join("testdata", "leave.js"))
	if err != nil {
		t.Fatal(err)
	}
	s.assets, err = web.NewAssets(ui.Assets, fstest.MapFS{
		"css/site.css":  &fstest.MapFile{Data: []byte("body{}")},
		"test/leave.js": &fstest.MapFile{Data: leave},
	})
	if err != nil {
		t.Fatal(err)
	}
	s.mux = mux{http.NewServeMux()}
	handler := web.ClientIP(web.SecureHeaders(web.SecurityOptions{Env: config.Test})(web.CSRF(s.auth.LoadUser(s.mux))))
	s.srv = httptest.NewServer(handler)
	t.Cleanup(s.srv.Close)
	siteURL, _ := url.Parse(s.srv.URL)

	c := Config{
		Payments: s.pay,
		Limiter:  limiter,
		Log:      log,
		Page: func(r *http.Request, title string) ui.Page {
			return ui.Page{Meta: seo.Meta{Title: title}, Assets: s.assets}
		},
		Layout:   o.layout,
		Sender:   s.mail,
		SiteName: "Test Site",
		Site:     web.SiteConfig{URL: siteURL},
	}
	if o.change != nil {
		o.change(&c)
	}
	Mount(s.mux, c)
	s.mux.Handle("GET "+web.StaticPrefix, s.assets.Handler())
	s.mux.HandleFunc("GET /pricing", func(w http.ResponseWriter, r *http.Request) {
		page := ui.Page{Meta: seo.Meta{Title: "Pricing"}, Assets: s.assets}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = within(ui.Base(page), Pricing(PricingFor(r, s.pay, ""))).Render(r.Context(), w)
	})

	s.user, err = s.auth.CreateVerifiedUser(context.Background(), "ana@example.com", password, auth.RoleUser)
	if err != nil {
		t.Fatal(err)
	}
	s.client = s.newClient()
	s.logIn(s.client, "ana@example.com")
	return s
}

// newClient returns a browser-like client with its own cookies that does not
// follow redirects, so tests can see them.
func (s *site) newClient() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// logIn gives a client the session cookie of an account.
func (s *site) logIn(c *http.Client, email string) {
	s.t.Helper()
	res, err := s.auth.Login(context.Background(), email, password, auth.Meta{IP: "127.0.0.1", UserAgent: "test"})
	if err != nil {
		s.t.Fatalf("log in as %s: %v", email, err)
	}
	u, _ := url.Parse(s.srv.URL)
	c.Jar.SetCookies(u, []*http.Cookie{{Name: s.auth.SessionCookieName(), Value: res.SessionToken, Path: "/"}})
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
	for i := 0; i+1 < len(headers); i += 2 {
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

// deliver sends Stripe's events to the site's webhook endpoint.
func (s *site) deliver(events ...stripefake.Event) {
	s.t.Helper()
	if err := s.fake.Deliver(s.srv.URL+"/webhooks/stripe", events...); err != nil {
		s.t.Fatal(err)
	}
}

func (s *site) entitled(name string) bool {
	s.t.Helper()
	ok, err := s.pay.Entitled(context.Background(), s.user.ID, name)
	if err != nil {
		s.t.Fatal(err)
	}
	return ok
}

// checkout posts the buy form and returns the provider's address the
// answer leads to.
func (s *site) checkout(price, provider string) string {
	s.t.Helper()
	r := s.post("/billing/checkout", url.Values{"price": {price}, "provider": {provider}})
	if r.status != 200 {
		s.t.Fatalf("checkout of %s: %d -> %q\n%s", price, r.status, r.location, r.body)
	}
	return refreshTarget(s.t, r)
}

// refreshTarget returns where a Refresh header sends the browser.
func refreshTarget(t *testing.T, r response) string {
	t.Helper()
	_, target, ok := strings.Cut(r.header.Get("Refresh"), "; url=")
	if !ok {
		t.Fatalf("no Refresh header with an address: %q", r.header.Get("Refresh"))
	}
	return target
}

var tag = regexp.MustCompile(`<[^>]*>`)

// text strips the tags from a page, so tests can look for sentences.
func text(body string) string {
	return strings.Join(strings.Fields(tag.ReplaceAllString(body, " ")), " ")
}

func TestTheBillingRoutesNeedALogin(t *testing.T) {
	s := newSite(t, siteOptions{})
	guest := s.newClient()
	for _, c := range []struct {
		method, path string
		form         url.Values
		want         string
	}{
		{"GET", "/billing", nil, "/login?next=%2Fbilling"},
		{"GET", "/billing/done?price=pro-30d&t=1", nil, "/login?next=%2Fbilling%2Fdone%3Fprice%3Dpro-30d%26t%3D1"},
		{"POST", "/billing/checkout", url.Values{"price": {"pro-30d"}, "provider": {"stripe"}}, "/login?next=%2Fbilling"},
		{"POST", "/billing/portal", url.Values{}, "/login?next=%2Fbilling"},
	} {
		r := s.do(guest, c.method, c.path, c.form)
		if r.status != 303 || r.location != c.want {
			t.Errorf("%s %s without a login: %d -> %q, want a redirect to %q", c.method, c.path, r.status, r.location, c.want)
		}
		if r.header.Get("Cache-Control") != "no-store" {
			t.Errorf("%s %s: Cache-Control %q", c.method, c.path, r.header.Get("Cache-Control"))
		}
		// An htmx request is told where to go instead of being redirected.
		r = s.do(guest, c.method, c.path, c.form, "HX-Request", "true")
		if r.status != 401 || r.header.Get("HX-Redirect") != "/login" {
			t.Errorf("%s %s by htmx without a login: %d, HX-Redirect %q", c.method, c.path, r.status, r.header.Get("HX-Redirect"))
		}
	}
	if n := s.fake.Count("POST", "/v1/"); n != 0 {
		t.Errorf("%d calls reached Stripe without a login", n)
	}
	// Changing anything takes a POST.
	for _, path := range []string{"/billing/checkout", "/billing/portal", "/webhooks/stripe"} {
		if r := s.get(path); r.status != http.StatusMethodNotAllowed {
			t.Errorf("GET %s: %d, want 405", path, r.status)
		}
	}
	// A form posted from another site is refused.
	r := s.do(s.client, "POST", "/billing/checkout", url.Values{"price": {"pro-30d"}, "provider": {"stripe"}}, "Sec-Fetch-Site", "cross-site")
	if r.status != 403 {
		t.Errorf("a cross-site checkout post: %d, want 403", r.status)
	}
}

func TestCheckoutLeavesForTheProviderAndTheWebhookGrantsThePlan(t *testing.T) {
	s := newSite(t, siteOptions{})

	// Before paying: no plan, no payments.
	page := s.get("/billing")
	if page.status != 200 {
		t.Fatalf("billing page: %d\n%s", page.status, page.body)
	}
	if body := text(page.body); !strings.Contains(body, "You are not on a paid plan") || !strings.Contains(body, "No payments yet") || !strings.Contains(body, "Billing · Test Site") {
		t.Errorf("empty billing page:\n%s", body)
	}
	if !strings.Contains(page.body, `href="/pricing"`) || !strings.Contains(page.body, `name="robots" content="noindex`) {
		t.Errorf("the empty billing page should link to the plans and be kept out of search engines:\n%s", page.body)
	}

	// The buy form answers with a page that sends the browser on to
	// Stripe. It is not a redirect: see leave.
	started := time.Now()
	r := s.post("/billing/checkout", url.Values{"price": {"pro-monthly"}, "provider": {"stripe"}, "back": {"/pricing?every=month"}})
	if r.status != 200 {
		t.Fatalf("checkout: %d -> %q\n%s", r.status, r.location, r.body)
	}
	target := refreshTarget(t, r)
	if !strings.HasPrefix(target, s.fake.URL+"/c/pay/cs_test_") || !strings.HasPrefix(r.header.Get("Refresh"), "0; url=") {
		t.Fatalf("the checkout leads to %q", r.header.Get("Refresh"))
	}
	if !strings.Contains(r.body, `href="`+target+`"`) || !strings.Contains(text(r.body), "Taking you to the payment page") {
		t.Errorf("the page on the way out has no button to the provider:\n%s", r.body)
	}
	if r.header.Get("Cache-Control") != "no-store" || r.header.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("leaving page headers: %v", r.header)
	}
	form := s.fake.Requests()[len(s.fake.Requests())-1].Form
	done, err := url.Parse(form.Get("success_url"))
	if err != nil || done.Scheme+"://"+done.Host != s.srv.URL || done.Path != "/billing/done" || done.Query().Get("price") != "pro-monthly" {
		t.Fatalf("Stripe was told to send the customer back to %q", form.Get("success_url"))
	}
	if ts, _ := strconv.ParseInt(done.Query().Get("t"), 10, 64); ts < started.Unix() || ts > time.Now().Unix() {
		t.Errorf("the return address carries the time %d", ts)
	}
	if got := form.Get("cancel_url"); got != s.srv.URL+"/pricing?every=month" {
		t.Errorf("Stripe was told to send a customer who gives up to %q", got)
	}
	if got := form.Get("metadata[keel_user]"); got != strconv.FormatInt(s.user.ID, 10) {
		t.Errorf("checkout for account %q, want %d", got, s.user.ID)
	}

	// The customer is back before Stripe's webhook: the page waits, and
	// reloads itself.
	back := done.RequestURI()
	wait := s.get(back)
	if wait.status != 200 || !strings.Contains(text(wait.body), "Confirming your payment") {
		t.Fatalf("done page before the webhook: %d\n%s", wait.status, text(wait.body))
	}
	again := refreshTarget(t, wait)
	if !strings.HasPrefix(wait.header.Get("Refresh"), "2; url=/billing/done?") || !strings.Contains(again, "n=1") || !strings.Contains(again, "price=pro-monthly") {
		t.Errorf("the waiting page reloads to %q", wait.header.Get("Refresh"))
	}
	if s.entitled("pro") {
		t.Fatal("opening the return address granted the plan")
	}

	// Stripe's webhook arrives.
	session := s.fake.SessionID(target)
	s.deliver(s.fake.Pay(session)...)
	if !s.entitled("pro") {
		t.Fatal("the webhook did not grant the plan")
	}
	ok := s.get(again)
	if ok.status != 200 || !strings.Contains(text(ok.body), "Payment received") || !strings.Contains(text(ok.body), "You now have Pro.") || ok.header.Get("Refresh") != "" {
		t.Fatalf("done page after the webhook: %d, Refresh %q\n%s", ok.status, ok.header.Get("Refresh"), text(ok.body))
	}
	if !strings.Contains(ok.body, `href="/billing"`) {
		t.Error("the done page has no way on")
	}

	// The billing page now shows the plan and the payment.
	page = s.get("/billing")
	body := text(page.body)
	sub, err := s.pay.Subscription(context.Background(), s.user.ID)
	if err != nil || sub == nil {
		t.Fatalf("subscription: %v %v", sub, err)
	}
	renews := sub.PeriodEnd.Format("2 January 2006")
	for _, want := range []string{"Pro", "Active", "Renews on " + renews + " for $9.00 a month.", "Unlimited projects", "Manage billing", "$9.00", "Paid", "Pro, a month"} {
		if !strings.Contains(body, want) {
			t.Errorf("billing page lacks %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "You are not on a paid plan") || strings.Contains(body, "No payments yet") {
		t.Errorf("billing page still shows the empty states:\n%s", body)
	}
	if !strings.Contains(page.body, `action="/billing/portal"`) || !strings.Contains(page.body, `name="provider" value="stripe"`) {
		t.Errorf("billing page has no portal form:\n%s", page.body)
	}

	// A receipt went out, once, to the account's address.
	sent := s.mail.all()
	if len(sent) != 1 {
		t.Fatalf("%d emails sent, want one receipt", len(sent))
	}
	m := sent[0]
	if m.To != "ana@example.com" || m.Subject != "Your receipt from Test Site" {
		t.Errorf("receipt to %q: %q", m.To, m.Subject)
	}
	for _, want := range []string{"We received your payment of $9.00 for Pro (a month).", "Date: " + time.Now().UTC().Format("2 January 2006"), "Reference: " + s.fake.PaymentIntent(session), s.srv.URL + "/billing"} {
		if !strings.Contains(m.Text, want) {
			t.Errorf("receipt text lacks %q:\n%s", want, m.Text)
		}
		if !strings.Contains(m.HTML, want) {
			t.Errorf("receipt HTML lacks %q:\n%s", want, m.HTML)
		}
	}

	// A second subscription is refused with a message on the billing page.
	r = s.post("/billing/checkout", url.Values{"price": {"pro-yearly"}, "provider": {"stripe"}})
	if r.status != 303 || r.location != "/billing" {
		t.Fatalf("second subscription: %d -> %q", r.status, r.location)
	}
	if page := s.get("/billing"); !strings.Contains(text(page.body), "You already have a subscription.") {
		t.Errorf("no message about the existing subscription:\n%s", text(page.body))
	}

	// The portal.
	r = s.post("/billing/portal", url.Values{"provider": {"stripe"}})
	if r.status != 200 || !strings.HasPrefix(refreshTarget(t, r), s.fake.URL+"/p/session/bps_") {
		t.Fatalf("portal: %d %q", r.status, r.header.Get("Refresh"))
	}
	if body := text(r.body); !strings.Contains(body, "Taking you to your billing settings") || strings.Contains(body, "pay.leave") {
		t.Errorf("the page on the way to the portal:\n%s", body)
	}
	portal := s.fake.Requests()[len(s.fake.Requests())-1].Form
	if portal.Get("return_url") != s.srv.URL+"/billing" {
		t.Errorf("the portal returns to %q", portal.Get("return_url"))
	}
	// Without naming the provider, the subscription's is used.
	if r := s.post("/billing/portal", url.Values{}); r.status != 200 {
		t.Errorf("portal without a provider: %d", r.status)
	}
	// By htmx, the way out is htmx's own instruction.
	r = s.do(s.client, "POST", "/billing/portal", url.Values{}, "HX-Request", "true")
	if r.status != 200 || !strings.HasPrefix(r.header.Get("HX-Redirect"), s.fake.URL+"/p/session/") || r.header.Get("Refresh") != "" {
		t.Errorf("portal by htmx: %d, HX-Redirect %q", r.status, r.header.Get("HX-Redirect"))
	}

	// A declined renewal shows on the page.
	subID := s.fake.Subscription(session)
	s.deliver(s.fake.FailRenewal(subID)...)
	body = text(s.get("/billing").body)
	if !strings.Contains(body, "Payment failed") || !strings.Contains(body, "The last payment did not go through.") || !strings.Contains(body, "Failed") {
		t.Errorf("billing page after a declined renewal:\n%s", body)
	}
	// Cancelling shows the end.
	s.deliver(s.fake.PayOverdue(subID)...)
	s.deliver(s.fake.CancelAtPeriodEnd(subID, true)...)
	body = text(s.get("/billing").body)
	if !strings.Contains(body, "Ending") || !strings.Contains(body, "It will not renew.") {
		t.Errorf("billing page after cancelling:\n%s", body)
	}
	if len(s.mail.all()) != 2 {
		t.Errorf("%d emails after two paid invoices", len(s.mail.all()))
	}
}

func TestAWebhookWithABadSignatureIsRefusedAndChangesNothing(t *testing.T) {
	s := newSite(t, siteOptions{})
	session := s.fake.SessionID(s.checkout("pro-30d", "stripe"))
	events := s.fake.Pay(session)
	completed := events[len(events)-1]

	send := func(path string, body []byte, signature string) response {
		req, _ := http.NewRequest("POST", s.srv.URL+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		if signature != "" {
			req.Header.Set("Stripe-Signature", signature)
		}
		// A webhook carries no cookies and no browser headers.
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		raw, _ := io.ReadAll(res.Body)
		return response{status: res.StatusCode, body: string(raw), header: res.Header}
	}
	other := stripefake.New(testKey)
	defer other.Close()
	before := s.fake.Count("GET", "/v1/")
	for name, r := range map[string]response{
		"no signature":             send("/webhooks/stripe", completed.Body, ""),
		"a made-up signature":      send("/webhooks/stripe", completed.Body, "t=1,v1=00"),
		"another endpoint's key":   send("/webhooks/stripe", completed.Body, other.Sign(completed, time.Time{})),
		"a signature too old":      send("/webhooks/stripe", completed.Body, s.fake.Sign(completed, time.Now().Add(-10*time.Minute))),
		"a body that was changed":  send("/webhooks/stripe", append([]byte(" "), completed.Body...), s.fake.Sign(completed, time.Time{})),
		"a body too large to read": send("/webhooks/stripe", bytes.Repeat([]byte("x"), 3<<20), s.fake.Sign(completed, time.Time{})),
	} {
		if r.status != 400 {
			t.Errorf("%s: %d, want 400", name, r.status)
		}
		if strings.Contains(r.body, "signature") || strings.Contains(r.body, "secret") || strings.Contains(r.body, "<html") {
			t.Errorf("%s: the answer says too much: %q", name, r.body)
		}
	}
	if s.entitled("pro") {
		t.Fatal("a refused webhook granted the plan")
	}
	var rows int
	if err := s.pool.QueryRow(context.Background(), `select (select count(*) from keel.payments) + (select count(*) from keel.payment_events) + (select count(*) from keel.entitlements)`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("a refused webhook wrote %d rows (%v)", rows, err)
	}
	if after := s.fake.Count("GET", "/v1/"); after != before {
		t.Errorf("a refused webhook made %d calls to Stripe", after-before)
	}
	if len(s.mail.all()) != 0 {
		t.Error("a refused webhook sent mail")
	}
	if !strings.Contains(s.logs.String(), "a payment webhook was refused") || strings.Contains(s.logs.String(), s.fake.WebhookSecret) {
		t.Error("refusals should be logged, without the secret")
	}
	if r := send("/webhooks/nobody", completed.Body, s.fake.Sign(completed, time.Time{})); r.status != 404 {
		t.Errorf("a webhook for a provider that is not registered: %d, want 404", r.status)
	}

	// The same event with its real signature is applied.
	good := send("/webhooks/stripe", completed.Body, s.fake.Sign(completed, time.Time{}))
	if good.status != 200 || strings.TrimSpace(good.body) != "ok" {
		t.Fatalf("a good webhook: %d %q", good.status, good.body)
	}
	if !s.entitled("pro") {
		t.Fatal("a good webhook was not applied")
	}
	// Stripe delivers it again: answered 200, and nothing doubles.
	if again := send("/webhooks/stripe", completed.Body, s.fake.Sign(completed, time.Time{})); again.status != 200 {
		t.Errorf("a second delivery: %d", again.status)
	}
	if err := s.pool.QueryRow(context.Background(), `select count(*) from keel.payments`).Scan(&rows); err != nil || rows != 1 {
		t.Errorf("%d payments after two deliveries of one event", rows)
	}
	if len(s.mail.all()) != 1 {
		t.Errorf("%d receipts after two deliveries of one event", len(s.mail.all()))
	}

	// When Stripe cannot be read the answer is 500, so Stripe tries again.
	second := s.fake.Pay(s.fake.SessionID(s.checkout("pro-30d", "stripe")))
	s.fake.FailNext(10)
	last := second[len(second)-1]
	if r := send("/webhooks/stripe", last.Body, s.fake.Sign(last, time.Time{})); r.status != 500 {
		t.Errorf("a webhook while Stripe is down: %d, want 500", r.status)
	}
	s.fake.FailNext(0)
	if r := send("/webhooks/stripe", last.Body, s.fake.Sign(last, time.Time{})); r.status != 200 {
		t.Errorf("the retry: %d", r.status)
	}
	if err := s.pool.QueryRow(context.Background(), `select count(*) from keel.payments where status = 'paid'`).Scan(&rows); err != nil || rows != 2 {
		t.Errorf("%d payments after the retry, want 2", rows)
	}
}

func TestCheckoutAndPortalAreLimitedPerAccount(t *testing.T) {
	s := newSite(t, siteOptions{change: func(c *Config) { c.CheckoutsPerHour, c.PortalsPerHour = 3, 2 }})
	buy := url.Values{"price": {"pro-30d"}, "provider": {"stripe"}}
	for i := range 3 {
		if r := s.post("/billing/checkout", buy); r.status != 200 {
			t.Fatalf("checkout %d: %d", i+1, r.status)
		}
	}
	r := s.post("/billing/checkout", buy)
	if r.status != http.StatusTooManyRequests || r.header.Get("Retry-After") == "" {
		t.Fatalf("the fourth checkout in an hour: %d (Retry-After %q), want 429", r.status, r.header.Get("Retry-After"))
	}
	if n := s.fake.Count("POST", "/v1/checkout/sessions"); n != 3 {
		t.Errorf("%d checkout sessions reached Stripe, want 3", n)
	}
	for i := range 2 {
		if r := s.post("/billing/portal", url.Values{}); r.status != 200 {
			t.Fatalf("portal %d: %d", i+1, r.status)
		}
	}
	if r := s.post("/billing/portal", url.Values{}); r.status != http.StatusTooManyRequests {
		t.Errorf("the third portal visit in an hour: %d, want 429", r.status)
	}

	// The limit is per account: another account is not held up.
	if _, err := s.auth.CreateVerifiedUser(context.Background(), "ben@example.com", password, auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	ben := s.newClient()
	s.logIn(ben, "ben@example.com")
	if r := s.do(ben, "POST", "/billing/checkout", buy); r.status != 200 {
		t.Errorf("another account's checkout: %d", r.status)
	}
}

func TestWhatTheFormsCannotSendIsRefused(t *testing.T) {
	s := newSite(t, siteOptions{two: true})
	for name, form := range map[string]url.Values{
		"a price that does not exist":          {"price": {"nope"}, "provider": {"stripe"}},
		"a provider that does not exist":       {"price": {"pro-30d"}, "provider": {"nope"}},
		"a provider that cannot sell it":       {"price": {"pro-monthly"}, "provider": {"transfer"}},
		"nothing at all":                       {},
		"a price with a line break in its id":  {"price": {"pro-30d\r\nX: y"}, "provider": {"stripe"}},
		"a provider with a slash in its name":  {"price": {"pro-30d"}, "provider": {"../stripe"}},
		"a price that is somebody's HTML":      {"price": {"<script>alert(1)</script>"}, "provider": {"stripe"}},
		"a provider that is somebody's script": {"price": {"pro-30d"}, "provider": {"javascript:alert(1)"}},
	} {
		if r := s.post("/billing/checkout", form); r.status != 400 {
			t.Errorf("checkout with %s: %d, want 400", name, r.status)
		}
	}
	if n := s.fake.Count("POST", "/v1/checkout/sessions"); n != 0 {
		t.Errorf("%d checkouts reached Stripe", n)
	}
	// The address to come back to must be a path on this site.
	for _, back := range []string{"https://evil.example/", "//evil.example/", "/\\evil.example", "javascript:alert(1)", "evil"} {
		s.post("/billing/checkout", url.Values{"price": {"pro-30d"}, "provider": {"stripe"}, "back": {back}})
		reqs := s.fake.Requests()
		if got := reqs[len(reqs)-1].Form.Get("cancel_url"); got != s.srv.URL+"/pricing" {
			t.Errorf("back=%q made the cancel address %q", back, got)
		}
	}
	// The portal of a provider that has none, and before any payment.
	if r := s.post("/billing/portal", url.Values{"provider": {"transfer"}}); r.status != 400 {
		t.Errorf("portal of a provider without one: %d, want 400", r.status)
	}
	if _, err := s.auth.CreateVerifiedUser(context.Background(), "new@example.com", password, auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	fresh := s.newClient()
	s.logIn(fresh, "new@example.com")
	r := s.do(fresh, "POST", "/billing/portal", url.Values{})
	if r.status != 303 || r.location != "/billing" {
		t.Fatalf("portal before any payment: %d -> %q", r.status, r.location)
	}
	if page := s.do(fresh, "GET", "/billing", nil); !strings.Contains(text(page.body), "There is nothing to manage yet.") {
		t.Errorf("no message for an account with nothing to manage:\n%s", text(page.body))
	}
	// An oversized form.
	if r := s.post("/billing/checkout", url.Values{"price": {strings.Repeat("x", 64<<10)}, "provider": {"stripe"}}); r.status != 400 {
		t.Errorf("an oversized form: %d, want 400", r.status)
	}
	// When the provider fails, the visitor is told and nothing else happens.
	s.fake.FailNext(10)
	r = s.post("/billing/checkout", url.Values{"price": {"pro-30d"}, "provider": {"stripe"}})
	s.fake.FailNext(0)
	if r.status != 303 || r.location != "/billing" {
		t.Fatalf("checkout while Stripe is down: %d -> %q", r.status, r.location)
	}
	page := s.get("/billing")
	if body := text(page.body); !strings.Contains(body, "The payment page could not be opened. Nothing was charged.") || strings.Contains(body, "Stripe") {
		t.Errorf("message when the provider fails:\n%s", body)
	}
}

func TestTheDonePage(t *testing.T) {
	s := newSite(t, siteOptions{})
	// A price that does not exist leads back to the billing page.
	if r := s.get("/billing/done?price=nope"); r.status != 303 || r.location != "/billing" {
		t.Errorf("done page for an unknown price: %d -> %q", r.status, r.location)
	}
	// It keeps checking for a while, then says it is taking long, and
	// stops reloading.
	now := strconv.FormatInt(time.Now().Unix(), 10)
	r := s.get("/billing/done?price=pro-30d&t=" + now + "&n=19")
	if r.status != 200 || !strings.Contains(r.header.Get("Refresh"), "n=20") {
		t.Fatalf("the twentieth check: %d, Refresh %q", r.status, r.header.Get("Refresh"))
	}
	r = s.get("/billing/done?price=pro-30d&t=" + now + "&n=20")
	if r.status != 200 || r.header.Get("Refresh") != "" || !strings.Contains(text(r.body), "Still waiting for confirmation") {
		t.Fatalf("after the last check: %d, Refresh %q\n%s", r.status, r.header.Get("Refresh"), text(r.body))
	}
	for _, n := range []string{"-5", "abc", "99999999999999999999"} {
		if r := s.get("/billing/done?price=pro-30d&t=" + now + "&n=" + n); r.status != 200 {
			t.Errorf("n=%s: %d", n, r.status)
		}
	}

	// A payment made before this checkout started does not count as its
	// confirmation: buying a second period must wait for the second
	// payment.
	first := s.fake.SessionID(s.checkout("pro-30d", "stripe"))
	s.deliver(s.fake.Pay(first)...)
	if r := s.get("/billing/done?price=pro-30d&t=" + now); !strings.Contains(text(r.body), "Payment received") {
		t.Fatalf("done page after paying:\n%s", text(r.body))
	}
	if _, err := s.pool.Exec(context.Background(), `update keel.payments set paid_at = paid_at - interval '10 minutes'`); err != nil {
		t.Fatal(err)
	}
	if r := s.get("/billing/done?price=pro-30d&t=" + now); !strings.Contains(text(r.body), "Confirming your payment") {
		t.Errorf("a checkout that started ten minutes after a payment was confirmed by it:\n%s", text(r.body))
	}
	// A time in the future is not believed.
	later := strconv.FormatInt(time.Now().Add(10*time.Minute).Unix(), 10)
	if r := s.get("/billing/done?price=pro-30d&t=" + later); r.status != 200 || !strings.Contains(text(r.body), "Payment received") {
		t.Errorf("a start time in the future: %d\n%s", r.status, text(r.body))
	}
	// Another account does not see this one's payment.
	if _, err := s.auth.CreateVerifiedUser(context.Background(), "ben@example.com", password, auth.RoleUser); err != nil {
		t.Fatal(err)
	}
	ben := s.newClient()
	s.logIn(ben, "ben@example.com")
	if r := s.do(ben, "GET", "/billing/done?price=pro-30d&t="+now, nil); !strings.Contains(text(r.body), "Confirming your payment") {
		t.Errorf("another account's done page:\n%s", text(r.body))
	}
	// Nonsense for the time falls back to the last hour.
	for _, ts := range []string{"", "abc", "0", "99999999999"} {
		if r := s.get("/billing/done?price=pro-30d&t=" + ts); r.status != 200 || !strings.Contains(text(r.body), "Payment received") {
			t.Errorf("t=%q: %d\n%s", ts, r.status, text(r.body))
		}
	}
}

func TestPrepaidOnTheBillingPageWithTwoProviders(t *testing.T) {
	s := newSite(t, siteOptions{two: true})
	session := s.fake.SessionID(s.checkout("pro-30d", "stripe"))
	s.deliver(s.fake.Pay(session)...)

	page := s.get("/billing")
	body := text(page.body)
	until := time.Now().UTC().Add(30 * day).Format("2 January 2006")
	for _, want := range []string{"Pro", "Paid up", "Paid up to " + until + ".", "Pay by card", "Pay with Transfer", "Pro, for 30 days", "$10.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("billing page lacks %q:\n%s", want, body)
		}
	}
	// A prepaid plan has nothing to manage in a portal.
	if strings.Contains(page.body, `action="/billing/portal"`) {
		t.Errorf("a prepaid plan shows Manage billing:\n%s", page.body)
	}
	// One renew form for each provider that sells the price.
	for _, provider := range []string{"stripe", "transfer"} {
		if !strings.Contains(page.body, `<form method="post" action="/billing/checkout">`+fields("pro-30d", provider)) {
			t.Errorf("no renew form for %s:\n%s", provider, page.body)
		}
	}
	// A provider's address reaches the browser exactly as the provider
	// gave it, in the header and in the button.
	r := s.post("/billing/checkout", url.Values{"price": {"team-life"}, "provider": {"transfer"}})
	if got := r.header.Get("Refresh"); got != "0; url="+transferLong {
		t.Errorf("the provider's address was changed on the way:\n got %s\nwant 0; url=%s", got, transferLong)
	}
	if !strings.Contains(r.body, `href="`+strings.ReplaceAll(transferLong, "&", "&amp;")+`"`) {
		t.Errorf("the button's address was changed:\n%s", r.body)
	}
	// The other provider's checkout leaves for its own page.
	if got := s.checkout("pro-30d", "transfer"); got != "https://transfer.example/pay/pro-30d" {
		t.Errorf("the second provider's checkout leads to %q", got)
	}

	// With one provider the renew button names the price instead.
	one := newSite(t, siteOptions{})
	one.deliver(one.fake.Pay(one.fake.SessionID(one.checkout("pro-30d", "stripe")))...)
	if body := text(one.get("/billing").body); !strings.Contains(body, "Renew for $10.00 for 30 days") || strings.Contains(body, "Pay by card") {
		t.Errorf("billing page with one provider:\n%s", body)
	}

	// A plan given by hand.
	if err := one.pay.Grant(context.Background(), one.user.ID, "team", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if err := one.pay.Grant(context.Background(), one.user.ID, "pro", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if body := text(one.get("/billing").body); !strings.Contains(body, "Team") || !strings.Contains(body, "Granted") || !strings.Contains(body, "Given to you by us.") {
		t.Errorf("billing page with a granted plan:\n%s", body)
	}
}

func TestALapsedOrEndedSubscriptionStillHasAWayToItsPortal(t *testing.T) {
	s := newSite(t, siteOptions{})
	ctx := context.Background()
	session := s.fake.SessionID(s.checkout("pro-monthly", "stripe"))
	s.deliver(s.fake.Pay(session)...)
	subID := s.fake.Subscription(session)

	// The renewal fails and the grace period runs out. Stripe still has
	// the subscription and keeps trying the card.
	s.deliver(s.fake.FailRenewal(subID)...)
	if _, err := s.pool.Exec(ctx, `update keel.entitlements set expires_at = now() - interval '1 hour'`); err != nil {
		t.Fatal(err)
	}
	if s.entitled("pro") {
		t.Fatal("still entitled after the grace period")
	}
	page := s.get("/billing")
	body := text(page.body)
	if !strings.Contains(body, "Pro") || !strings.Contains(body, "Payment failed") || !strings.Contains(body, "Your plan has stopped") || strings.Contains(body, "You are not on a paid plan") {
		t.Errorf("billing page with a lapsed subscription:\n%s", body)
	}
	if strings.Count(page.body, `action="/billing/portal"`) != 1 {
		t.Errorf("a lapsed subscription needs exactly one way to the portal:\n%s", page.body)
	}
	// The pricing page does not call it the account's plan, and still
	// points to billing instead of offering a second subscription.
	if body := text(s.get("/pricing").body); strings.Contains(body, "Your plan") || !strings.Contains(body, "Manage billing") || strings.Contains(body, "Subscribe") {
		t.Errorf("pricing page with a lapsed subscription:\n%s", body)
	}

	// The subscription ends. Its invoices are still in the portal, so the
	// page keeps a way there.
	s.deliver(s.fake.End(subID)...)
	page = s.get("/billing")
	if body := text(page.body); !strings.Contains(body, "You are not on a paid plan") || !strings.Contains(body, "Manage billing") {
		t.Errorf("billing page after the subscription ended:\n%s", body)
	}
	if strings.Count(page.body, `action="/billing/portal"`) != 1 {
		t.Errorf("after the end there should be one way to the portal:\n%s", page.body)
	}
	if r := s.post("/billing/portal", url.Values{}); r.status != 200 {
		t.Errorf("portal after the end: %d", r.status)
	}
}

func TestThePaymentHistoryIsPaged(t *testing.T) {
	s := newSite(t, siteOptions{})
	var events []payments.Event
	for i := range 45 {
		events = append(events, payments.PaymentSucceeded{
			EventInfo:  payments.EventInfo{EventID: "evt_" + strconv.Itoa(i), EventType: "test"},
			ProviderID: "pi_" + strconv.Itoa(i), UserID: s.user.ID, PriceID: "pro-30d", Amount: int64(1000 + i), Currency: "usd",
		})
	}
	if err := s.pay.Apply(context.Background(), "stripe", events...); err != nil {
		t.Fatal(err)
	}
	first := s.get("/billing")
	if n := strings.Count(first.body, "<tr"); n != 21 {
		t.Errorf("the first page has %d rows, want a heading and 20 payments", n)
	}
	if !strings.Contains(first.body, `href="/billing?page=2"`) || !strings.Contains(first.body, `href="/billing?page=3"`) {
		t.Errorf("the first page has no links to the others:\n%s", first.body)
	}
	last := s.get("/billing?page=3")
	if n := strings.Count(last.body, "<tr"); n != 6 {
		t.Errorf("the last page has %d rows, want a heading and 5 payments", n)
	}
	// A page past the end shows the last one.
	if beyond := s.get("/billing?page=99"); strings.Count(beyond.body, "<tr") != 6 {
		t.Errorf("a page past the end has %d rows", strings.Count(beyond.body, "<tr"))
	}
}

func TestReceipts(t *testing.T) {
	current := "now@example.com"
	s := newSite(t, siteOptions{change: func(c *Config) {
		c.Email = func(_ context.Context, userID int64) (string, error) { return current, nil }
	}})
	ctx := context.Background()
	paid := func(id string, amount int64, price string) payments.Event {
		return payments.PaymentSucceeded{EventInfo: payments.EventInfo{EventID: "evt_" + id, EventType: "test"}, ProviderID: "pi_" + id, UserID: s.user.ID, PriceID: price, Amount: amount, Currency: "usd"}
	}
	// The site's own lookup decides where the receipt goes.
	if err := s.pay.Apply(ctx, "stripe", paid("1", 1000, "pro-30d")); err != nil {
		t.Fatal(err)
	}
	sent := s.mail.all()
	if len(sent) != 1 || sent[0].To != "now@example.com" {
		t.Fatalf("receipts: %+v", sent)
	}
	if !strings.Contains(sent[0].Text, "We received your payment of $10.00 for Pro (for 30 days).") {
		t.Errorf("receipt text:\n%s", sent[0].Text)
	}
	// A payment of nothing gets no receipt, and neither does one for an
	// account whose address nobody knows.
	current = ""
	if err := s.pay.Apply(ctx, "stripe", paid("2", 0, "pro-30d"), paid("3", 500, "pro-30d")); err != nil {
		t.Fatal(err)
	}
	if n := len(s.mail.all()); n != 1 {
		t.Errorf("%d emails, want still 1", n)
	}
	// A payment that matches nothing in the catalog still gets one.
	current = "now@example.com"
	if err := s.pay.Apply(ctx, "stripe", paid("4", 700, "gone")); err != nil {
		t.Fatal(err)
	}
	sent = s.mail.all()
	if len(sent) != 2 || !strings.Contains(sent[1].Text, "We received your payment of $7.00.") {
		t.Errorf("receipt for an unmatched payment: %+v", sent)
	}
	// Text the visitor does not control still must not become markup.
	if strings.Contains(sent[1].HTML, "<script") {
		t.Error("the receipt carries a script")
	}
}

func TestDeletingTheAccountEndsBilling(t *testing.T) {
	s := newSite(t, siteOptions{})
	session := s.fake.SessionID(s.checkout("pro-monthly", "stripe"))
	s.deliver(s.fake.Pay(session)...)
	sub := s.fake.Subscription(session)

	res, err := s.auth.Login(context.Background(), "ana@example.com", password, auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	if err := s.auth.DeleteAccount(context.Background(), res.SessionToken, auth.Meta{IP: "127.0.0.1"}); err != nil {
		t.Fatal(err)
	}
	if got := s.fake.SubscriptionStatus(sub); got != "canceled" {
		t.Errorf("after the account was deleted its subscription is %s at Stripe", got)
	}
	if s.entitled("pro") {
		t.Error("the deleted account is still entitled")
	}
	var kept int
	if err := s.pool.QueryRow(context.Background(), `select count(*) from keel.payments where user_id is null`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("%d payment rows kept without the account, want 1", kept)
	}
	if r := s.get("/billing"); r.status != 303 {
		t.Errorf("billing page of a deleted account: %d", r.status)
	}
}

func TestTheSiteLayoutIsUsed(t *testing.T) {
	s := newSite(t, siteOptions{layout: func(r *http.Request, p ui.Page, content templ.Component) templ.Component {
		return within(ui.Base(p), templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			if _, err := io.WriteString(w, `<nav id="site-nav">The site's own navigation</nav>`); err != nil {
				return err
			}
			return content.Render(ctx, w)
		}))
	}})
	r := s.get("/billing")
	if r.status != 200 || !strings.Contains(r.body, `id="site-nav"`) || !strings.Contains(text(r.body), "You are not on a paid plan") {
		t.Errorf("billing page in the site's frame: %d\n%s", r.status, r.body)
	}
	if strings.Contains(r.body, "style=") || strings.Contains(r.body, "onclick") {
		t.Error("the page has inline styles or handlers, which the policy forbids")
	}
}
