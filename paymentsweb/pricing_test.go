package paymentsweb

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// card is a stand-in for the card provider in rendering tests: it sells
// everything that has its reference and has a portal.
type card struct{}

func (card) Name() string { return "stripe" }
func (card) Sells(p payments.Price) bool {
	return p.Kind() != payments.Recurring || p.Refs["stripe"] != ""
}
func (card) HasPortal() bool { return true }
func (card) Checkout(context.Context, payments.CheckoutInput) (string, error) {
	return "", nil
}
func (card) Portal(context.Context, payments.PortalInput) (string, error) { return "", nil }
func (card) ParseWebhook(context.Context, *http.Request) ([]payments.Event, error) {
	return nil, nil
}

// service returns a Service for rendering: the cards read only the catalog
// and the providers, never the database.
func service(plans []payments.Plan, providers ...payments.Provider) *payments.Service {
	return payments.New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), payments.Options{Plans: plans, Providers: providers})
}

func render(t *testing.T, p PricingProps) string {
	t.Helper()
	var buf bytes.Buffer
	if err := Pricing(p).Render(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

// cards splits the rendered pricing into one piece of markup for each plan.
func cards(t *testing.T, html string) []string {
	t.Helper()
	parts := strings.Split(html, `<li class="flex flex-col gap-6`)
	if len(parts) < 2 {
		t.Fatalf("no plan cards in:\n%s", html)
	}
	return parts[1:]
}

// fields is the hidden fields of a buy form.
func fields(price, provider string) string {
	return `<input type="hidden" name="price" value="` + price + `"> <input type="hidden" name="provider" value="` + provider + `">`
}

func TestPricingWithOneProvider(t *testing.T) {
	pay := service(catalog(), card{})

	// A visitor without an account: prices, and links to log in.
	html := render(t, PricingProps{Payments: pay, LoginHref: "/login?next=%2Fpricing"})
	list := cards(t, html)
	if len(list) != 3 {
		t.Fatalf("%d cards, want 3", len(list))
	}
	if got := text(list[0]); !strings.Contains(got, "Starter") || !strings.Contains(got, "Free") || !strings.Contains(got, "One project") || strings.Contains(got, "Log in") {
		t.Errorf("the free plan's card: %s", got)
	}
	if got := text(list[1]); !strings.Contains(got, "Pro For people who do this for a living. $9.00 a month") || !strings.Contains(got, "Unlimited projects") || !strings.Contains(got, "Or $10.00 for 30 days") {
		t.Errorf("the Pro card: %s", got)
	}
	if got := text(list[2]); !strings.Contains(got, "$29.00 a month") || !strings.Contains(got, "Or $499.00 once") {
		t.Errorf("the Team card: %s", got)
	}
	if strings.Contains(html, "<form") || strings.Count(html, `href="/login?next=%2Fpricing"`) != 4 {
		t.Errorf("a visitor without an account should get four links to log in and no forms:\n%s", html)
	}
	// The switch: two links, the monthly one marked.
	if !strings.Contains(html, `<a href="?every=month" aria-current="true"`) || !strings.Contains(html, `<a href="?every=year" class=`) {
		t.Errorf("the monthly and yearly links:\n%s", html)
	}
	if strings.Contains(html, "<script") || strings.Contains(html, "style=") || strings.Contains(html, "onclick") || strings.Contains(html, "hx-") {
		t.Errorf("the cards must work without scripts and carry no inline styles:\n%s", html)
	}

	// With an account: a form for each price, posting to the billing path.
	html = render(t, PricingProps{Payments: pay, LoggedIn: true, Back: "/pricing"})
	list = cards(t, html)
	if strings.Count(html, `<form method="post" action="/billing/checkout">`) != 4 || strings.Count(html, `name="back" value="/pricing"`) != 4 {
		t.Errorf("want four buy forms that return to /pricing:\n%s", html)
	}
	if !strings.Contains(list[1], fields("pro-monthly", "stripe")) || !strings.Contains(list[1], fields("pro-30d", "stripe")) || strings.Contains(list[1], "pro-yearly") {
		t.Errorf("the Pro card's forms:\n%s", list[1])
	}
	if got := text(list[1]); !strings.Contains(got, "Subscribe") || !strings.Contains(got, "Buy") || strings.Contains(got, "Pay by card") {
		t.Errorf("with one provider the buttons say what they do, not how to pay: %s", got)
	}
	if strings.Count(list[1], "bg-accent text-accent-ink") != 1 {
		t.Errorf("a card has one main button:\n%s", list[1])
	}

	// Yearly: the plans that have a yearly price show it, the others keep
	// their monthly one.
	html = render(t, PricingProps{Payments: pay, LoggedIn: true, Every: payments.Year, SwitchHref: func(e payments.Interval) string { return "/pricing?every=" + string(e) }})
	list = cards(t, html)
	if got := text(list[1]); !strings.Contains(got, "$90.00 a year") || strings.Contains(got, "$9.00 a month") {
		t.Errorf("the Pro card, yearly: %s", got)
	}
	if !strings.Contains(list[1], fields("pro-yearly", "stripe")) || strings.Contains(list[1], "pro-monthly") {
		t.Errorf("the Pro card's forms, yearly:\n%s", list[1])
	}
	if got := text(list[2]); !strings.Contains(got, "$29.00 a month") {
		t.Errorf("the Team card, yearly: %s", got)
	}
	if !strings.Contains(html, `<a href="/pricing?every=year" aria-current="true"`) || !strings.Contains(html, `<a href="/pricing?every=month" class=`) {
		t.Errorf("the switch, yearly:\n%s", html)
	}

	// An account with a subscription changes plan in the portal: recurring
	// prices lead to the billing page, the others can still be bought.
	html = render(t, PricingProps{Payments: pay, LoggedIn: true, Subscribed: true, Current: []string{"pro"}, Path: "/account/billing"})
	list = cards(t, html)
	if got := text(list[1]); !strings.Contains(got, "Your plan") || !strings.Contains(got, "Manage billing") || strings.Contains(got, "Subscribe") {
		t.Errorf("the card of the plan the account is on: %s", got)
	}
	if strings.Contains(text(list[2]), "Your plan") {
		t.Errorf("a plan the account is not on is marked as its plan: %s", text(list[2]))
	}
	if strings.Count(html, `href="/account/billing"`) != 2 || strings.Count(html, `<form method="post" action="/account/billing/checkout">`) != 2 {
		t.Errorf("with a subscription: two links to billing and two forms, under the mounted path:\n%s", html)
	}
}

func TestPricingWithTwoProviders(t *testing.T) {
	pay := service(catalog(), card{}, transfer{})
	html := render(t, PricingProps{Payments: pay, LoggedIn: true})
	list := cards(t, html)

	// The recurring price is sold by the one provider that can renew; its
	// button says what it does.
	pro := list[1]
	if !strings.Contains(pro, fields("pro-monthly", "stripe")) || strings.Contains(pro, fields("pro-monthly", "transfer")) {
		t.Errorf("the subscription must be offered by the card provider only:\n%s", pro)
	}
	// The prepaid price is sold by both, in the order they were registered,
	// each button saying how to pay.
	first, second := strings.Index(pro, fields("pro-30d", "stripe")), strings.Index(pro, fields("pro-30d", "transfer"))
	if first < 0 || second < 0 || first > second {
		t.Errorf("the prepaid price needs a button for each provider, in order:\n%s", pro)
	}
	if got := text(pro); !strings.Contains(got, "Subscribe") || !strings.Contains(got, "Pay by card") || !strings.Contains(got, "Pay with Transfer") {
		t.Errorf("the Pro card's buttons: %s", got)
	}
	team := list[2]
	if !strings.Contains(team, fields("team-life", "stripe")) || !strings.Contains(team, fields("team-life", "transfer")) || strings.Contains(team, fields("team-monthly", "transfer")) {
		t.Errorf("the Team card's forms:\n%s", team)
	}
	if n := strings.Count(html, "<form"); n != 6 {
		t.Errorf("%d forms, want 6: two subscriptions, and two prices with two providers each", n)
	}

	// A site can name its provider's button.
	ui.Register(ui.DefaultLang, map[string]string{"pay.provider.transfer": "Pay by bank transfer"})
	if got := text(render(t, PricingProps{Payments: pay, LoggedIn: true})); !strings.Contains(got, "Pay by bank transfer") || strings.Contains(got, "Pay with Transfer") {
		t.Errorf("a registered provider label is not used: %s", got)
	}
}

func TestPricingForCatalogsOfOtherShapes(t *testing.T) {
	// Only yearly prices: no switch, and yearly is what shows.
	yearly := service([]payments.Plan{{ID: "pro", Name: "Pro", Grants: []string{"pro"}, Prices: []payments.Price{
		{ID: "pro-yearly", Amount: 9000, Currency: "eur", Every: payments.Year, Refs: map[string]string{"stripe": "price_y"}},
	}}}, card{})
	html := render(t, PricingProps{Payments: yearly, LoggedIn: true, Every: payments.Month})
	if strings.Contains(html, "every=") || !strings.Contains(text(html), "€90.00 a year") {
		t.Errorf("a catalog with only yearly prices:\n%s", html)
	}

	// Only a one-time price: it is the main price.
	once := service([]payments.Plan{{ID: "book", Name: "The book", Grants: []string{"book"}, Prices: []payments.Price{{ID: "book", Amount: 2500, Currency: "gbp"}}}}, transfer{})
	html = render(t, PricingProps{Payments: once, LoggedIn: true})
	if got := text(html); !strings.Contains(got, "£25.00 once") || !strings.Contains(got, "Buy") || strings.Contains(got, "Or ") {
		t.Errorf("a plan with one one-time price: %s", got)
	}
	if !strings.Contains(html, fields("book", "transfer")) {
		t.Errorf("the form:\n%s", html)
	}

	// A price nobody can sell says so and has no button: a recurring price
	// where the only provider cannot renew, and a catalog with no provider.
	html = render(t, PricingProps{Payments: service(catalog(), transfer{}), LoggedIn: true})
	list := cards(t, html)
	if got := text(list[1]); !strings.Contains(got, "$9.00 a month Not on sale right now.") || !strings.Contains(got, "Buy") {
		t.Errorf("a subscription no provider can sell: %s", got)
	}
	if strings.Contains(html, "pro-monthly") || strings.Contains(html, "team-monthly") {
		t.Errorf("a form for a price nobody can sell:\n%s", html)
	}
	if html := render(t, PricingProps{Payments: service(catalog()), LoggedIn: true}); strings.Contains(html, "<form") || strings.Count(text(html), "Not on sale right now.") != 4 {
		t.Errorf("a catalog without providers:\n%s", text(html))
	}

	// Names and descriptions are text, never markup.
	hostile := service([]payments.Plan{{ID: "x", Name: `<script>alert(1)</script>`, Description: `"><img src=x>`, Features: []string{`<b>bold</b>`}, Grants: []string{"x"}}})
	if html := render(t, PricingProps{Payments: hostile}); strings.Contains(html, "<script>") || strings.Contains(html, "<img") || strings.Contains(html, "<b>") {
		t.Errorf("catalog text was not escaped:\n%s", html)
	}
	// A hostile address for the switch or the log-in link does not become a
	// script link.
	html = render(t, PricingProps{Payments: service(catalog(), card{}), LoginHref: "javascript:alert(1)", SwitchHref: func(payments.Interval) string { return "javascript:alert(2)" }})
	if strings.Contains(html, "javascript:") {
		t.Errorf("a script address reached the page:\n%s", html)
	}
}

func TestPricingForReadsTheRequest(t *testing.T) {
	s := newSite(t, siteOptions{})
	// With an account and no plan: forms, monthly by default.
	r := s.get("/pricing")
	if r.status != 200 || !strings.Contains(r.body, fields("pro-monthly", "stripe")) || !strings.Contains(r.body, `name="back" value="/pricing"`) {
		t.Fatalf("pricing page: %d\n%s", r.status, r.body)
	}
	if !strings.Contains(r.body, `<a href="/pricing?every=month" aria-current="true"`) || !strings.Contains(r.body, `<a href="/pricing?every=year" class=`) {
		t.Errorf("the switch on the pricing page:\n%s", r.body)
	}
	r = s.get("/pricing?every=year&ref=ad")
	if !strings.Contains(r.body, fields("pro-yearly", "stripe")) || !strings.Contains(r.body, `name="back" value="/pricing?every=year&amp;ref=ad"`) {
		t.Errorf("yearly pricing page:\n%s", r.body)
	}
	if !strings.Contains(r.body, `href="/pricing?every=month&amp;ref=ad"`) {
		t.Errorf("the switch drops the page's other parameters:\n%s", r.body)
	}
	if r := s.get("/pricing?every=fortnight"); !strings.Contains(r.body, fields("pro-monthly", "stripe")) {
		t.Errorf("an unknown interval should fall back to monthly:\n%s", r.body)
	}

	// Without an account: links to log in that come back here.
	guest := s.do(s.newClient(), "GET", "/pricing?every=year", nil)
	if strings.Contains(guest.body, "<form") || !strings.Contains(guest.body, `href="/login?next=%2Fpricing%3Fevery%3Dyear"`) {
		t.Errorf("pricing page without an account:\n%s", guest.body)
	}

	// With a subscription: the plan is marked and recurring prices lead to
	// billing.
	session := s.fake.SessionID(s.checkout("pro-monthly", "stripe"))
	s.deliver(s.fake.Pay(session)...)
	r = s.get("/pricing")
	if body := text(r.body); !strings.Contains(body, "Your plan") || !strings.Contains(body, "Manage billing") || strings.Contains(body, "Subscribe") {
		t.Errorf("pricing page with a subscription:\n%s", body)
	}
}

// Every message key the package's code and templates name must be
// registered, or a visitor would be shown the key.
func TestEveryMessageKeyIsRegistered(t *testing.T) {
	key := regexp.MustCompile(`"(pay\.[a-z0-9_.]+)"`)
	files, err := filepath.Glob("*")
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for _, name := range files {
		if !(strings.HasSuffix(name, ".templ") || strings.HasSuffix(name, ".go")) || strings.HasSuffix(name, "_test.go") || strings.HasSuffix(name, "_templ.go") {
			continue
		}
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range key.FindAllStringSubmatch(string(data), -1) {
			k := m[1]
			if strings.HasSuffix(k, ".") {
				// A prefix that the code completes, such as "pay.provider.".
				continue
			}
			seen++
			if !ui.HasMessage(ui.DefaultLang, k) {
				t.Errorf("%s uses the message key %q, which is not registered", name, k)
			}
		}
	}
	if seen < 60 {
		t.Errorf("only %d message keys found; the check did not look in the right place", seen)
	}
	for _, k := range ui.MessageKeys(ui.DefaultLang) {
		if strings.HasPrefix(k, "pay.") && strings.ContainsAny(ui.T(context.Background(), k), "—–") {
			t.Errorf("message %q contains a dash that is not a hyphen", k)
		}
	}
}
