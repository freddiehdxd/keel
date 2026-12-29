package stripe

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	sdk "github.com/stripe/stripe-go/v87"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/payments/stripe/stripefake"
)

const testKey = "sk_test_keelFakeKey0000000000"

const (
	okURL = "https://site.example/billing/done?price=x"
	noURL = "https://site.example/pricing"
)

var day = 24 * time.Hour

type harness struct {
	t    *testing.T
	fake *stripefake.Server
	p    *Provider
	pay  *payments.Service
	pool *pgxpool.Pool
	logs *bytes.Buffer

	mu       sync.Mutex
	now      time.Time
	receipts []payments.Receipt
}

func catalog() []payments.Plan {
	return []payments.Plan{
		{
			ID: "pro", Name: "Pro", Grants: []string{"pro"},
			Prices: []payments.Price{
				{ID: "pro-monthly", Amount: 900, Currency: "usd", Every: payments.Month, Refs: map[string]string{Name: "price_month"}},
				{ID: "pro-yearly", Amount: 9000, Currency: "usd", Every: payments.Year, Refs: map[string]string{Name: "price_year"}},
				{ID: "pro-30d", Amount: 1000, Currency: "usd", Period: 30 * day},
				{ID: "pro-life", Amount: 19900, Currency: "usd"},
				{ID: "pro-life-listed", Amount: 19900, Currency: "usd", Refs: map[string]string{Name: "price_once"}},
				{ID: "pro-unlisted", Amount: 500, Currency: "usd", Every: payments.Month},
			},
		},
		{
			ID: "team", Name: "Team", Grants: []string{"pro", "team"},
			Prices: []payments.Price{{ID: "team-monthly", Amount: 2900, Currency: "usd", Every: payments.Month, Refs: map[string]string{Name: "price_team"}}},
		},
	}
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, logs: &bytes.Buffer{}, now: time.Now().UTC().Truncate(time.Second)}
	h.fake = stripefake.New(testKey)
	t.Cleanup(h.fake.Close)
	h.fake.Now = h.clock
	h.fake.AddPrice("price_month", 900, "usd", "month")
	h.fake.AddPrice("price_year", 9000, "usd", "year")
	h.fake.AddPrice("price_team", 2900, "usd", "month")
	h.fake.AddPrice("price_once", 19900, "usd", "")
	h.fake.AddPrice("price_stranger", 100, "usd", "month")

	log := slog.New(slog.NewTextHandler(h.logs, nil))
	none := int64(0)
	p, err := New(&Config{SecretKey: testKey, WebhookSecret: config.Secret(h.fake.WebhookSecret), URL: h.fake.URL, retries: &none}, config.Test, log)
	if err != nil {
		t.Fatal(err)
	}
	p.now = h.clock
	h.p = p
	h.pool = keeltest.NewDB(t, payments.Migrations)
	h.pay = payments.New(h.pool, log, payments.Options{
		Plans: catalog(), Providers: []payments.Provider{p}, Now: h.clock,
		OnPaid: func(_ context.Context, r payments.Receipt) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.receipts = append(h.receipts, r)
		},
	})
	return h
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

// request builds the webhook request Stripe would send for an event.
func (h *harness) request(e stripefake.Event) *http.Request {
	r := httptest.NewRequest("POST", "/webhooks/stripe", bytes.NewReader(e.Body))
	r.Header.Set("Stripe-Signature", h.fake.Sign(e, time.Time{}))
	return r
}

// deliver hands events to the service as webhooks, in order.
func (h *harness) deliver(events ...stripefake.Event) {
	h.t.Helper()
	for _, e := range events {
		if err := h.pay.HandleWebhook(context.Background(), Name, h.request(e)); err != nil {
			h.t.Fatalf("webhook %s: %v", e.Type, err)
		}
	}
}

func (h *harness) checkout(user payments.UserRef, price string) string {
	h.t.Helper()
	url, err := h.pay.Checkout(context.Background(), user, price, Name, okURL, noURL)
	if err != nil {
		h.t.Fatalf("checkout of %s: %v", price, err)
	}
	if !strings.HasPrefix(url, h.fake.URL+"/c/pay/cs_test_") {
		h.t.Fatalf("checkout address %q is not Stripe's", url)
	}
	return h.fake.SessionID(url)
}

func (h *harness) entitled(user int64, name string) bool {
	h.t.Helper()
	ok, err := h.pay.Entitled(context.Background(), user, name)
	if err != nil {
		h.t.Fatal(err)
	}
	return ok
}

func (h *harness) expiry(user int64, name string) time.Time {
	h.t.Helper()
	list, err := h.pay.Entitlements(context.Background(), user)
	if err != nil {
		h.t.Fatal(err)
	}
	var at time.Time
	for _, e := range list {
		if e.Name == name && e.Expires.After(at) {
			at = e.Expires
		}
	}
	return at
}

func (h *harness) payments(user int64) []payments.Payment {
	h.t.Helper()
	list, _, err := h.pay.Payments(context.Background(), user, 50, 0)
	if err != nil {
		h.t.Fatal(err)
	}
	return list
}

// last returns the newest request the stand-in received on a path.
func (h *harness) last(method, path string) stripefake.Request {
	h.t.Helper()
	reqs := h.fake.Requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Method == method && reqs[i].Path == path {
			return reqs[i]
		}
	}
	h.t.Fatalf("no %s %s reached Stripe", method, path)
	return stripefake.Request{}
}

var ana = payments.UserRef{ID: 7, Email: "ana@example.com"}

func TestASubscriptionFromCheckoutToItsEnd(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	start := h.clock()

	session := h.checkout(ana, "pro-monthly")
	form := h.last("POST", "/v1/checkout/sessions").Form
	for key, want := range map[string]string{
		"mode":                                   "subscription",
		"line_items[0][price]":                   "price_month",
		"line_items[0][quantity]":                "1",
		"client_reference_id":                    "7",
		"metadata[keel_user]":                    "7",
		"metadata[keel_price]":                   "pro-monthly",
		"subscription_data[metadata][keel_user]": "7",
		"success_url":                            okURL,
		"cancel_url":                             noURL,
	} {
		if got := form.Get(key); got != want {
			t.Errorf("checkout sent %s = %q, want %q", key, got, want)
		}
	}
	customer := form.Get("customer")
	if !strings.HasPrefix(customer, "cus_") {
		t.Fatalf("checkout sent customer %q", customer)
	}
	if c := h.last("POST", "/v1/customers").Form; c.Get("email") != "ana@example.com" || c.Get("metadata[keel_user]") != "7" {
		t.Errorf("customer created with %v", c)
	}
	if v := h.last("POST", "/v1/customers").Version; v != sdk.APIVersion {
		t.Errorf("requests carry API version %q, want the SDK's %q", v, sdk.APIVersion)
	}
	if h.entitled(7, "pro") {
		t.Fatal("entitled before paying")
	}

	// The customer pays; Stripe sends its events.
	h.deliver(h.fake.Pay(session)...)
	subID := h.fake.Subscription(session)
	if !h.entitled(7, "pro") {
		t.Fatal("not entitled after paying")
	}
	end := start.AddDate(0, 1, 0)
	sub, err := h.pay.Subscription(ctx, 7)
	if err != nil || sub == nil {
		t.Fatalf("subscription: %v %v", sub, err)
	}
	if sub.Provider != Name || sub.ProviderID != subID || sub.Plan != "pro" || sub.Price != "pro-monthly" || sub.Status != payments.Active || !sub.PeriodEnd.Equal(end) || sub.CancelAtPeriodEnd {
		t.Errorf("subscription = %+v, want pro-monthly active to %v", sub, end)
	}
	if got := h.expiry(7, "pro"); !got.Equal(end.Add(3 * day)) {
		t.Errorf("access ends %v, want the period end plus three days %v", got, end.Add(3*day))
	}
	list := h.payments(7)
	if len(list) != 1 {
		t.Fatalf("%d payments after the first invoice, want 1: %+v", len(list), list)
	}
	first := h.fake.PaymentIntent(session)
	if p := list[0]; p.ProviderID != first || p.Amount != 900 || p.Currency != "usd" || p.Status != payments.Paid || p.Plan != "pro" || p.Price != "pro-monthly" || p.SubscriptionID != subID {
		t.Errorf("payment = %+v", p)
	}
	if len(h.receipts) != 1 || h.receipts[0].Email != "ana@example.com" || h.receipts[0].Price.ID != "pro-monthly" {
		t.Errorf("receipts = %+v", h.receipts)
	}

	// A second checkout reuses the customer, and a second subscription is
	// refused before Stripe is asked.
	if _, err := h.pay.Checkout(ctx, ana, "pro-yearly", Name, okURL, noURL); !errors.Is(err, payments.ErrAlreadySubscribed) {
		t.Errorf("second subscription: %v", err)
	}
	h.checkout(ana, "pro-30d")
	if n := h.fake.Customers(); n != 1 {
		t.Errorf("%d customers in Stripe for one account", n)
	}
	if got := h.last("POST", "/v1/checkout/sessions").Form.Get("customer"); got != customer {
		t.Errorf("second checkout used customer %q, want %q", got, customer)
	}

	// The portal.
	url, err := h.pay.Portal(ctx, ana, Name, "https://site.example/billing")
	if err != nil || !strings.HasPrefix(url, h.fake.URL+"/p/session/bps_") {
		t.Fatalf("portal: %q %v", url, err)
	}
	if f := h.last("POST", "/v1/billing_portal/sessions").Form; f.Get("customer") != customer || f.Get("return_url") != "https://site.example/billing" {
		t.Errorf("portal sent %v", f)
	}

	// A month later the renewal is paid.
	h.advance(end.Sub(h.clock()))
	h.deliver(h.fake.Renew(subID)...)
	second := end.AddDate(0, 1, 0)
	if got := h.expiry(7, "pro"); !got.Equal(second.Add(3 * day)) {
		t.Errorf("after renewing, access ends %v, want %v", got, second.Add(3*day))
	}
	if list := h.payments(7); len(list) != 2 || list[0].Status != payments.Paid {
		t.Fatalf("payments after the renewal: %+v", list)
	}
	if len(h.receipts) != 2 {
		t.Errorf("%d receipts after two payments", len(h.receipts))
	}

	// The next renewal is declined: three days' grace from when it was due.
	h.advance(second.Sub(h.clock()))
	h.deliver(h.fake.FailRenewal(subID)...)
	sub, _ = h.pay.Subscription(ctx, 7)
	if sub == nil || sub.Status != payments.PastDue {
		t.Fatalf("subscription after a declined renewal = %+v", sub)
	}
	if got := h.expiry(7, "pro"); !got.Equal(second.Add(3 * day)) {
		t.Errorf("after a declined renewal, access ends %v, want three days after it was due %v", got, second.Add(3*day))
	}
	if !h.entitled(7, "pro") {
		t.Error("access ended at once when the renewal was declined")
	}
	list = h.payments(7)
	if len(list) != 3 || list[0].Status != payments.Failed || list[0].Amount != 900 {
		t.Fatalf("payments after the declined renewal: %+v", list)
	}
	failed := list[0].ProviderID
	h.advance(3*day + time.Second)
	if h.entitled(7, "pro") {
		t.Error("access outlived the grace period")
	}

	// The retry goes through: the same payment becomes paid.
	h.deliver(h.fake.PayOverdue(subID)...)
	third := second.AddDate(0, 1, 0)
	if !h.entitled(7, "pro") {
		t.Error("access did not come back with the payment")
	}
	if got := h.expiry(7, "pro"); !got.Equal(third.Add(3 * day)) {
		t.Errorf("after the retry, access ends %v, want %v", got, third.Add(3*day))
	}
	list = h.payments(7)
	if len(list) != 3 || list[0].ProviderID != failed || list[0].Status != payments.Paid {
		t.Fatalf("payments after the retry: %+v", list)
	}
	if len(h.receipts) != 3 {
		t.Errorf("%d receipts after three payments", len(h.receipts))
	}

	// The customer moves to the team plan in the portal.
	h.deliver(h.fake.SwitchPrice(subID, "price_team")...)
	if !h.entitled(7, "team") || !h.entitled(7, "pro") {
		t.Error("the team plan did not replace the pro plan")
	}

	// They cancel: access runs exactly to the end of the period.
	h.deliver(h.fake.CancelAtPeriodEnd(subID, true)...)
	sub, _ = h.pay.Subscription(ctx, 7)
	if sub == nil || !sub.CancelAtPeriodEnd || sub.Plan != "team" {
		t.Fatalf("subscription after cancelling = %+v", sub)
	}
	if got := h.expiry(7, "team"); !got.Equal(third) {
		t.Errorf("after cancelling, access ends %v, want the period end %v", got, third)
	}
	h.advance(third.Sub(h.clock()) + time.Second)
	h.deliver(h.fake.End(subID)...)
	if h.entitled(7, "team") || h.entitled(7, "pro") {
		t.Error("still entitled after the subscription ended")
	}
	if sub, _ := h.pay.Subscription(ctx, 7); sub != nil {
		t.Errorf("an ended subscription is still current: %+v", sub)
	}
}

func TestOneTimeAndPrepaidPayments(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// A price that exists only in the site's catalog is charged at the
	// catalog's amount.
	session := h.checkout(ana, "pro-30d")
	form := h.last("POST", "/v1/checkout/sessions").Form
	for key, want := range map[string]string{
		"mode":                                          "payment",
		"line_items[0][price_data][currency]":           "usd",
		"line_items[0][price_data][unit_amount]":        "1000",
		"line_items[0][price_data][product_data][name]": "Pro",
		"line_items[0][price]":                          "",
		"payment_intent_data[metadata][keel_user]":      "7",
		"payment_intent_data[metadata][keel_price]":     "pro-30d",
		"metadata[keel_price]":                          "pro-30d",
	} {
		if got := form.Get(key); got != want {
			t.Errorf("checkout sent %s = %q, want %q", key, got, want)
		}
	}
	h.deliver(h.fake.Pay(session)...)
	if !h.entitled(7, "pro") {
		t.Fatal("not entitled after paying for a period")
	}
	first := h.clock().Add(30 * day)
	if got := h.expiry(7, "pro"); !got.Equal(first) {
		t.Errorf("the period ends %v, want %v", got, first)
	}
	list := h.payments(7)
	if len(list) != 1 || list[0].ProviderID != h.fake.PaymentIntent(session) || list[0].Amount != 1000 || list[0].Price != "pro-30d" || list[0].Status != payments.Paid || list[0].SubscriptionID != "" {
		t.Fatalf("payments = %+v", list)
	}

	// Paying again adds a period.
	h.advance(5 * day)
	again := h.checkout(ana, "pro-30d")
	h.deliver(h.fake.Pay(again)...)
	if got := h.expiry(7, "pro"); !got.Equal(first.Add(30 * day)) {
		t.Errorf("after a second period, access ends %v, want %v", got, first.Add(30*day))
	}

	// Refunding the second in part changes nothing; in full, it ends that
	// period and leaves the first.
	h.deliver(h.fake.Refund(h.fake.PaymentIntent(again), 400)...)
	if got := h.expiry(7, "pro"); !got.Equal(first.Add(30 * day)) {
		t.Errorf("a partial refund moved the end to %v", got)
	}
	h.deliver(h.fake.Refund(h.fake.PaymentIntent(again), 0)...)
	if got := h.expiry(7, "pro"); !got.Equal(first) {
		t.Errorf("after refunding the second period, access ends %v, want %v", got, first)
	}
	list = h.payments(7)
	if list[0].Status != payments.Refunded || list[0].Refunded != 1000 || list[1].Status != payments.Paid {
		t.Errorf("payments after the refund = %+v", list)
	}

	// A one-time price that is listed in Stripe is sold by its Stripe id.
	h.advance(60 * day)
	if h.entitled(7, "pro") {
		t.Fatal("still entitled after the period ran out")
	}
	life := h.checkout(ana, "pro-life-listed")
	if got := h.last("POST", "/v1/checkout/sessions").Form.Get("line_items[0][price]"); got != "price_once" {
		t.Errorf("a listed one-time price was sent as %q", got)
	}
	h.deliver(h.fake.Pay(life)...)
	h.advance(10 * 365 * day)
	if !h.entitled(7, "pro") {
		t.Fatal("a one-time purchase ran out")
	}
	if _, err := h.pay.Checkout(ctx, ana, "pro-life", Name, okURL, noURL); !errors.Is(err, payments.ErrAlreadyOwned) {
		t.Errorf("buying for good twice: %v", err)
	}
	h.deliver(h.fake.Refund(h.fake.PaymentIntent(life), 0)...)
	if h.entitled(7, "pro") {
		t.Error("still entitled after the one-time purchase was refunded")
	}
	if len(h.receipts) != 3 {
		t.Errorf("%d receipts for three payments", len(h.receipts))
	}

	// What Stripe cannot sell.
	if h.p.Sells(payments.Price{ID: "x", Every: payments.Month}) {
		t.Error("a recurring price without a Stripe id is offered")
	}
	if _, err := h.pay.Checkout(ctx, ana, "pro-unlisted", Name, okURL, noURL); !errors.Is(err, payments.ErrCannotSell) {
		t.Errorf("recurring price without a Stripe id: %v", err)
	}
	if !h.p.HasPortal() || h.p.Name() != "stripe" {
		t.Error("the provider misdescribes itself")
	}
}

func TestTheStateComesFromStripeNotFromTheEvent(t *testing.T) {
	h := newHarness(t)
	session := h.checkout(ana, "pro-monthly")
	events := h.fake.Pay(session)
	subID := h.fake.Subscription(session)

	// Before any of those events arrives, the subscription ends at Stripe.
	// The late events all still say "active".
	ended := h.fake.End(subID)
	h.deliver(events...)
	if h.entitled(7, "pro") {
		t.Fatal("a late event that says active gave access to a subscription Stripe has ended")
	}
	// The payment itself did happen and is on record.
	if list := h.payments(7); len(list) != 1 || list[0].Status != payments.Paid {
		t.Errorf("payments = %+v", list)
	}
	h.deliver(ended...)
	if h.entitled(7, "pro") {
		t.Error("entitled after the end")
	}

	// Every event was answered by reading Stripe.
	if n := h.fake.Count("GET", "/v1/subscriptions/"); n < 4 {
		t.Errorf("the subscription was read from Stripe %d times for %d events about it", n, 4)
	}
	if got := h.last("GET", "/v1/invoices/"+h.invoiceID(events)).Form; got.Get("expand[0]") != "payments" {
		t.Errorf("the invoice was read without its payments: %v", got)
	}

	// Delivering everything again, in reverse, changes nothing.
	all := append(append([]stripefake.Event{}, events...), ended...)
	for i := len(all) - 1; i >= 0; i-- {
		h.deliver(all[i])
	}
	if h.entitled(7, "pro") || len(h.payments(7)) != 1 || len(h.receipts) != 1 {
		t.Errorf("a second delivery changed something: %d payments, %d receipts", len(h.payments(7)), len(h.receipts))
	}
}

// invoiceID finds the id of the invoice an invoice.paid event is about.
func (h *harness) invoiceID(events []stripefake.Event) string {
	h.t.Helper()
	for _, e := range events {
		if e.Type == "invoice.paid" {
			s := string(e.Body)
			i := strings.Index(s, `"id":"in_`)
			if i < 0 {
				break
			}
			s = s[i+len(`"id":"`):]
			return s[:strings.IndexByte(s, '"')]
		}
	}
	h.t.Fatal("no invoice.paid event")
	return ""
}

func TestWebhooksAreVerifiedBeforeAnythingElse(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	session := h.checkout(ana, "pro-life")
	events := h.fake.Pay(session)
	completed := events[len(events)-1]
	if completed.Type != "checkout.session.completed" {
		t.Fatalf("last event is %s", completed.Type)
	}
	before := h.fake.Count("GET", "/v1/")

	send := func(body []byte, signature string) error {
		r := httptest.NewRequest("POST", "/webhooks/stripe", bytes.NewReader(body))
		if signature != "" {
			r.Header.Set("Stripe-Signature", signature)
		}
		return h.pay.HandleWebhook(ctx, Name, r)
	}
	good := h.fake.Sign(completed, time.Time{})
	stranger := stripefake.New(testKey)
	defer stranger.Close()

	tampered := bytes.Replace(completed.Body, []byte(`"amount_total":19900`), []byte(`"amount_total":1`), 1)
	if bytes.Equal(tampered, completed.Body) {
		t.Fatal("the test did not change the body")
	}
	huge := append(append([]byte{}, completed.Body...), bytes.Repeat([]byte(" "), 1<<20)...)
	refused := map[string]error{
		"no signature":                   send(completed.Body, ""),
		"a malformed signature":          send(completed.Body, "nonsense"),
		"a signature for another body":   send(tampered, good),
		"a signature with another key":   send(completed.Body, stranger.Sign(completed, time.Time{})),
		"a signature six minutes old":    send(completed.Body, h.fake.Sign(completed, time.Now().Add(-6*time.Minute))),
		"a body over the size limit":     send(huge, h.fake.Sign(stripefake.Event{Body: huge}, time.Time{})),
		"a signed body that is no event": send([]byte(`{"hello":1}`), h.fake.Sign(stripefake.Event{Body: []byte(`{"hello":1}`)}, time.Time{})),
	}
	for name, err := range refused {
		if !errors.Is(err, payments.ErrInvalidWebhook) {
			t.Errorf("%s: %v, want ErrInvalidWebhook", name, err)
		}
		// The SDK's own message for a mismatch describes the signing
		// secret; it must not be passed on.
		if err != nil && (strings.Contains(err.Error(), h.fake.WebhookSecret) || strings.Contains(err.Error(), "ends in") || strings.Contains(err.Error(), "characters long")) {
			t.Errorf("%s: the error describes the signing secret: %v", name, err)
		}
	}
	if h.entitled(7, "pro") || len(h.payments(7)) != 0 {
		t.Fatal("a refused webhook changed something")
	}
	if after := h.fake.Count("GET", "/v1/"); after != before {
		t.Errorf("a refused webhook made %d calls to Stripe", after-before)
	}

	// A signature just inside the five minutes is accepted.
	if err := send(completed.Body, h.fake.Sign(completed, time.Now().Add(-4*time.Minute))); err != nil {
		t.Fatalf("a four-minute-old signature: %v", err)
	}
	if !h.entitled(7, "pro") {
		t.Fatal("a good webhook was not applied")
	}
}

func TestStripeBeingDownMakesTheWebhookFailSoItIsSentAgain(t *testing.T) {
	h := newHarness(t)
	session := h.checkout(ana, "pro-life")
	events := h.fake.Pay(session)
	completed := events[len(events)-1]

	h.fake.FailNext(1)
	err := h.pay.HandleWebhook(context.Background(), Name, h.request(completed))
	if err == nil || errors.Is(err, payments.ErrInvalidWebhook) {
		t.Fatalf("with Stripe down: %v; want an error that is not about the signature", err)
	}
	if strings.Contains(err.Error(), testKey) || strings.Contains(h.logs.String(), testKey) {
		t.Error("the API key appears in an error or in the log")
	}
	if h.entitled(7, "pro") {
		t.Fatal("entitled although Stripe could not be read")
	}
	// Stripe delivers again and this time it works.
	h.deliver(completed)
	if !h.entitled(7, "pro") {
		t.Error("the second delivery was not applied")
	}
}

func TestEventsThatAreNotThisSitesAreAnsweredAndIgnored(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()

	// Event types the provider does not handle.
	session := h.checkout(ana, "pro-life")
	events := h.fake.Pay(session)
	for _, e := range events[:len(events)-1] {
		got, err := h.p.ParseWebhook(ctx, h.request(e))
		if err != nil || len(got) != 0 {
			t.Errorf("%s: %v events, %v", e.Type, got, err)
		}
	}

	// A checkout made by something else on the same Stripe account: its
	// session carries no account of this site.
	other, err := h.p.client.V1CheckoutSessions.Create(ctx, &sdk.CheckoutSessionCreateParams{
		Mode:              sdk.String("payment"),
		SuccessURL:        sdk.String("https://elsewhere.example/thanks"),
		ClientReferenceID: sdk.String("7"),
		LineItems:         []*sdk.CheckoutSessionCreateLineItemParams{{Price: sdk.String("price_once"), Quantity: sdk.Int64(1)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.deliver(h.fake.Pay(other.ID)...)
	if h.entitled(7, "pro") || len(h.payments(7)) != 0 {
		t.Error("a checkout this site did not start gave access, on the strength of a reference anyone can set")
	}

	// A subscription of a customer this site never created.
	cus, err := h.p.client.V1Customers.Create(ctx, &sdk.CustomerCreateParams{Email: sdk.String("stranger@example.com")})
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := h.p.client.V1CheckoutSessions.Create(ctx, &sdk.CheckoutSessionCreateParams{
		Mode: sdk.String("subscription"), Customer: sdk.String(cus.ID), SuccessURL: sdk.String("https://elsewhere.example/thanks"),
		LineItems: []*sdk.CheckoutSessionCreateLineItemParams{{Price: sdk.String("price_month"), Quantity: sdk.Int64(1)}},
	})
	if err != nil {
		t.Fatal(err)
	}
	h.deliver(h.fake.Pay(foreign.ID)...)
	var rows int
	if err := h.pool.QueryRow(ctx, `select (select count(*) from keel.subscriptions) + (select count(*) from keel.payments) + (select count(*) from keel.entitlements)`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows written for a stranger's subscription (%v)", rows, err)
	}

	// An event about an object Stripe does not have under this key, as when
	// a test-mode event reaches a live endpoint.
	ghost := stripefake.Event{Type: "customer.subscription.updated", Body: []byte(`{"id":"evt_ghost","object":"event","type":"customer.subscription.updated","created":1,"data":{"object":{"id":"sub_ghost","object":"subscription"}}}`)}
	if got, err := h.p.ParseWebhook(ctx, h.request(ghost)); err != nil || len(got) != 0 {
		t.Errorf("an event about a missing object: %v events, %v", got, err)
	}
}

func TestDeletingAnAccountCancelsItsSubscriptionAtStripe(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	session := h.checkout(ana, "pro-monthly")
	h.deliver(h.fake.Pay(session)...)
	subID := h.fake.Subscription(session)

	// Stripe is down: the account must not be deleted while it would still
	// be charged.
	h.fake.FailNext(1)
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.pay.DeleteOwner(ctx, tx, 7) }); !errors.Is(err, payments.ErrProvider) {
		t.Fatalf("deleting the account while Stripe is down: %v, want ErrProvider", err)
	}
	if !h.entitled(7, "pro") {
		t.Fatal("a failed deletion removed rows")
	}
	if got := h.fake.SubscriptionStatus(subID); got != "active" {
		t.Fatalf("subscription is %s", got)
	}
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.pay.DeleteOwner(ctx, tx, 7) }); err != nil {
		t.Fatal(err)
	}
	if got := h.fake.SubscriptionStatus(subID); got != "canceled" {
		t.Errorf("after deleting the account its subscription is %s at Stripe", got)
	}
	if h.entitled(7, "pro") {
		t.Error("the deleted account is still entitled")
	}
	// Cancelling what is already cancelled is fine.
	if err := h.p.CancelSubscription(ctx, subID); err != nil {
		t.Errorf("cancelling twice: %v", err)
	}
	if err := h.p.CancelSubscription(ctx, "sub_never_was"); err != nil {
		t.Errorf("cancelling what Stripe does not have: %v", err)
	}
	// Stripe's own event about the cancellation finds nobody.
	h.deliver(h.fake.End(subID)...)
	if h.entitled(7, "pro") {
		t.Error("a late event brought the deleted account back")
	}
}

func TestWhichKeysAreAccepted(t *testing.T) {
	type result struct{ warn, refused bool }
	for _, c := range []struct {
		key      string
		env      config.Env
		devBuild bool
		want     result
	}{
		{"sk_test_abc", config.Development, true, result{}},
		{"sk_test_abc", config.Test, false, result{}},
		{"rk_test_abc", config.Test, false, result{}},
		{"sk_test_abc", config.Production, false, result{warn: true}},
		{"sk_live_abc", config.Production, false, result{}},
		{"rk_live_abc", config.Production, false, result{}},
		{"sk_live_abc", config.Development, true, result{refused: true}},
		{"sk_live_abc", config.Test, false, result{refused: true}},
		{"rk_live_abc", config.Test, false, result{refused: true}},
		// A dev build that someone starts as production is still a dev build.
		{"sk_live_abc", config.Production, true, result{refused: true}},
		{"pk_test_abc", config.Test, false, result{refused: true}},
		{"pk_live_abc", config.Production, false, result{refused: true}},
		{"whatever", config.Production, false, result{refused: true}},
	} {
		warn, err := checkKey(c.key, c.env, c.devBuild)
		if got := (result{warn, err != nil}); got != c.want {
			t.Errorf("%s in %s (dev build %v): warn %v, error %v; want %+v", c.key[:8], c.env, c.devBuild, warn, err, c.want)
		}
		if err != nil && strings.Contains(err.Error(), c.key) {
			t.Errorf("the error repeats the key: %v", err)
		}
	}

	// New applies the rule with the build it is in.
	if _, err := New(&Config{SecretKey: "sk_live_abc", WebhookSecret: "whsec_x"}, config.Test, nil); err == nil {
		t.Error("New accepted a live key in a test run")
	}
	if _, err := New(&Config{SecretKey: "sk_test_abc"}, config.Test, nil); err == nil {
		t.Error("New accepted a configuration without a webhook secret")
	}
	if _, err := New(nil, config.Test, nil); err == nil {
		t.Error("New accepted no configuration")
	}
	var logs bytes.Buffer
	_, err := New(&Config{SecretKey: "sk_test_abc", WebhookSecret: "whsec_x"}, config.Production, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("a test key in production: %v", err)
	}
	if !strings.Contains(logs.String(), "test key") || strings.Contains(logs.String(), "sk_test_abc") {
		t.Errorf("a test key in production should be warned about, without the key: %q", logs.String())
	}
	live, err := New(&Config{SecretKey: "sk_live_abc", WebhookSecret: "whsec_x"}, config.Production, nil)
	if devmode.Compiled {
		if err == nil {
			t.Error("a dev build accepted a live key")
		}
	} else if err != nil || live == nil {
		t.Errorf("a production build refused a live key in production: %v", err)
	}
}

func TestLoadConfig(t *testing.T) {
	load := func(env map[string]string) (*Config, error) {
		l := config.NewLoaderFrom(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
		cfg := LoadConfig(l)
		return cfg, l.Err()
	}
	// A site without Stripe sets nothing.
	if cfg, err := load(map[string]string{"KEEL_ENV": "production"}); cfg != nil || err != nil {
		t.Errorf("no settings: %v %v", cfg, err)
	}
	cfg, err := load(map[string]string{"KEEL_ENV": "test", "STRIPE_SECRET_KEY": "sk_test_abc", "STRIPE_WEBHOOK_SECRET": "whsec_abc"})
	if err != nil || cfg == nil || cfg.SecretKey.Reveal() != "sk_test_abc" || cfg.WebhookSecret.Reveal() != "whsec_abc" {
		t.Errorf("test settings: %+v %v", cfg, err)
	}
	if _, err := load(map[string]string{"KEEL_ENV": "test", "STRIPE_SECRET_KEY": "sk_test_abc"}); err == nil || !strings.Contains(err.Error(), "STRIPE_WEBHOOK_SECRET") {
		t.Errorf("a key without a webhook secret: %v", err)
	}
	for _, env := range []string{"development", "test"} {
		_, err := load(map[string]string{"KEEL_ENV": env, "STRIPE_SECRET_KEY": "sk_live_abc", "STRIPE_WEBHOOK_SECRET": "whsec_abc"})
		if err == nil || !strings.Contains(err.Error(), "STRIPE_SECRET_KEY") || strings.Contains(err.Error(), "sk_live_abc") {
			t.Errorf("a live key in %s: %v", env, err)
		}
	}
	_, err = load(map[string]string{"STRIPE_SECRET_KEY": "sk_live_abc", "STRIPE_WEBHOOK_SECRET": "whsec_abc"})
	if devmode.Compiled != (err != nil) {
		t.Errorf("a live key in production (dev build %v): %v", devmode.Compiled, err)
	}
}

func TestProviderErrorsReachNobody(t *testing.T) {
	h := newHarness(t)
	// A key Stripe does not accept.
	none := int64(0)
	wrong, err := New(&Config{SecretKey: "sk_test_wrongWrongWrong", WebhookSecret: "whsec_x", URL: h.fake.URL, retries: &none}, config.Test, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	pay := payments.New(h.pool, slog.New(slog.NewTextHandler(h.logs, nil)), payments.Options{Plans: catalog(), Providers: []payments.Provider{wrong}})
	_, err = pay.Checkout(context.Background(), ana, "pro-30d", Name, okURL, noURL)
	if !errors.Is(err, payments.ErrProvider) {
		t.Fatalf("checkout with a bad key: %v", err)
	}
	if strings.Contains(err.Error(), "Invalid API Key") {
		t.Errorf("the error repeats Stripe's message: %v", err)
	}
	if strings.Contains(h.logs.String(), "sk_test_wrongWrongWrong") {
		t.Error("the log holds the whole API key")
	}
}

// TestAgainstStripeTestMode runs the calls that need no customer at a
// checkout page against Stripe itself, in test mode. It needs a test-mode
// secret key in KEEL_TEST_STRIPE_KEY and is skipped without one. It creates
// one customer and one unpaid Checkout Session and moves no money.
func TestAgainstStripeTestMode(t *testing.T) {
	key := os.Getenv("KEEL_TEST_STRIPE_KEY")
	if key == "" {
		for _, s := range strings.Split(os.Getenv("KEEL_TEST_REQUIRE"), ",") {
			if strings.TrimSpace(s) == "stripe" {
				t.Fatal("KEEL_TEST_REQUIRE lists stripe but KEEL_TEST_STRIPE_KEY is not set")
			}
		}
		t.Skip("no Stripe test key configured (KEEL_TEST_STRIPE_KEY)")
	}
	if !strings.HasPrefix(key, "sk_test_") && !strings.HasPrefix(key, "rk_test_") {
		t.Fatal("KEEL_TEST_STRIPE_KEY must be a test-mode key: it starts with sk_test_ or rk_test_")
	}
	p, err := New(&Config{SecretKey: config.Secret(key), WebhookSecret: "whsec_unused_in_this_test"}, config.Test, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	user := payments.UserRef{ID: 1, Email: "keel-test@example.com"}
	customer, err := p.CreateCustomer(ctx, user)
	if err != nil || !strings.HasPrefix(customer, "cus_") {
		t.Fatalf("create customer: %q %v", customer, err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		if _, err := p.client.V1Customers.Delete(ctx, customer, nil); err != nil {
			t.Logf("could not remove the test customer %s: %v", customer, err)
		}
	})
	plan := payments.Plan{ID: "pro", Name: "Keel test plan", Grants: []string{"pro"}}
	price := payments.Price{ID: "pro-30d", Amount: 1000, Currency: "usd", Period: 30 * day}
	url, err := p.Checkout(ctx, payments.CheckoutInput{
		User: user, CustomerID: customer, Plan: plan, Price: price,
		SuccessURL: "https://example.com/billing/done", CancelURL: "https://example.com/pricing",
	})
	if err != nil || !strings.HasPrefix(url, "https://checkout.stripe.com/") {
		t.Fatalf("checkout: %q %v", url, err)
	}
	// Stripe has nothing under a made-up id, and says so in the way
	// isMissing understands.
	if _, err := p.client.V1Subscriptions.Retrieve(ctx, "sub_keel_does_not_exist", nil); !isMissing(err) {
		t.Errorf("reading a missing subscription: %v", err)
	}
	if err := p.CancelSubscription(ctx, "sub_keel_does_not_exist"); err != nil {
		t.Errorf("cancelling a missing subscription: %v", err)
	}
}

func TestAnUnpaidSubscriptionGetsItsGraceOnce(t *testing.T) {
	h := newHarness(t)
	session := h.checkout(ana, "pro-monthly")
	h.deliver(h.fake.Pay(session)...)
	subID := h.fake.Subscription(session)
	end := h.clock().AddDate(0, 1, 0)

	// The renewal is declined and nobody pays. Stripe keeps the
	// subscription past due and, a month later, moves it into the next
	// period, declined again.
	h.advance(end.Sub(h.clock()))
	h.deliver(h.fake.FailRenewal(subID)...)
	h.advance(3*day + time.Second)
	if h.entitled(7, "pro") {
		t.Fatal("access outlived the grace period")
	}
	h.advance(end.AddDate(0, 1, 0).Sub(h.clock()))
	h.deliver(h.fake.FailRenewal(subID)...)
	if h.entitled(7, "pro") {
		t.Fatal("a second unpaid period let the account back in for three days")
	}
	// Paying brings it back.
	h.deliver(h.fake.PayOverdue(subID)...)
	if !h.entitled(7, "pro") {
		t.Error("access did not come back with the payment")
	}
}

func TestAFailedChargeInTheMiddleOfAPaidPeriodKeepsThePeriod(t *testing.T) {
	h := newHarness(t)
	session := h.checkout(ana, "pro-monthly")
	h.deliver(h.fake.Pay(session)...)
	subID := h.fake.Subscription(session)
	end := h.clock().AddDate(0, 1, 0)

	// Ten days in, a charge for a change of plan is declined. The month was
	// paid for; it must not be cut short.
	h.advance(10 * day)
	h.deliver(h.fake.FailUpdate(subID)...)
	if !h.entitled(7, "pro") {
		t.Fatal("a declined charge in the middle of a paid period ended access at once")
	}
	if got := h.expiry(7, "pro"); !got.Equal(end.Add(3 * day)) {
		t.Errorf("access ends %v, want the end of the paid period plus grace %v", got, end.Add(3*day))
	}
	if sub, _ := h.pay.Subscription(context.Background(), 7); sub == nil || sub.Status != payments.PastDue {
		t.Errorf("subscription = %+v, want past due", sub)
	}
	if got := h.last("GET", "/v1/subscriptions/"+subID).Form.Get("expand[0]"); got != "latest_invoice" {
		t.Errorf("the subscription was read without its latest invoice: expand %q", got)
	}
}

func TestAChargebackEndsWhatThePaymentGranted(t *testing.T) {
	h := newHarness(t)
	session := h.checkout(ana, "pro-life")
	h.deliver(h.fake.Pay(session)...)
	if !h.entitled(7, "pro") {
		t.Fatal("not entitled after paying")
	}
	// The cardholder's bank takes the money back. No refund event is sent.
	h.deliver(h.fake.Dispute(h.fake.PaymentIntent(session))...)
	if h.entitled(7, "pro") {
		t.Fatal("still entitled for good after the payment was charged back")
	}
	list := h.payments(7)
	if len(list) != 1 || list[0].Status != payments.Refunded || list[0].Refunded != 19900 {
		t.Errorf("payment after the chargeback = %+v", list)
	}
}

func TestTwoSitesOnOneStripeAccountDoNotMixTheirAccounts(t *testing.T) {
	h := newHarness(t)
	// A second site, with its own database, the same catalog and the same
	// Stripe account. It too has an account 7, who has paid for something
	// there, so the site knows a customer of its own.
	other := payments.New(keeltest.NewDB(t, payments.Migrations), slog.New(slog.NewTextHandler(io.Discard, nil)), payments.Options{
		Plans: catalog(), Providers: []payments.Provider{h.p}, Now: h.clock,
	})
	ctx := context.Background()
	if _, err := other.Checkout(ctx, ana, "pro-30d", Name, okURL, noURL); err != nil {
		t.Fatal(err)
	}

	// Account 7 of the first site buys. Stripe sends the events to both
	// sites' endpoints.
	life := h.fake.Pay(h.checkout(ana, "pro-life"))
	subSession := h.checkout(ana, "pro-monthly")
	sub := h.fake.Pay(subSession)
	refund := h.fake.Refund(h.fake.PaymentIntent(subSession), 0)
	for _, e := range append(append(life, sub...), refund...) {
		if err := other.HandleWebhook(ctx, Name, h.request(e)); err != nil {
			t.Fatalf("the other site's webhook for %s: %v", e.Type, err)
		}
	}
	if ok, _ := other.Entitled(ctx, 7, "pro"); ok {
		t.Fatal("the other site's account 7 got what this site's account 7 paid for")
	}
	if list, _, _ := other.Payments(ctx, 7, 10, 0); len(list) != 0 {
		t.Errorf("the other site recorded %d payments that are not its own", len(list))
	}
	// The first site itself is unaffected.
	h.deliver(life...)
	if !h.entitled(7, "pro") {
		t.Error("the site whose customer paid did not grant the plan")
	}
}

func TestDeletingAnAccountDeletesItsStripeCustomer(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// Two subscription checkouts are opened in two tabs, and a one-time
	// one. Only the first is paid before the account is deleted.
	session := h.checkout(ana, "pro-monthly")
	openSub := h.checkout(ana, "pro-yearly")
	open := h.checkout(ana, "pro-30d")
	customer := h.last("POST", "/v1/checkout/sessions").Form.Get("customer")
	h.deliver(h.fake.Pay(session)...)
	subID := h.fake.Subscription(session)

	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.pay.DeleteOwner(ctx, tx, 7) }); err != nil {
		t.Fatal(err)
	}
	if !h.fake.CustomerDeleted(customer) {
		t.Fatal("the Stripe customer of a deleted account is still there")
	}
	if got := h.fake.SubscriptionStatus(subID); got != "canceled" {
		t.Errorf("the subscription is %s after its customer was deleted", got)
	}
	// Deleting it again, as a second attempt at deleting the account
	// would, is fine.
	if err := h.p.DeleteCustomer(ctx, customer); err != nil {
		t.Errorf("deleting a customer twice: %v", err)
	}

	// The open checkouts are paid after all. The one-time payment gives
	// nothing; the subscription that starts is cancelled at once.
	h.deliver(h.fake.Pay(open)...)
	h.deliver(h.fake.Pay(openSub)...)
	if h.entitled(7, "pro") {
		t.Error("a payment after the deletion gave the deleted account access")
	}
	if got := h.fake.SubscriptionStatus(h.fake.Subscription(openSub)); got != "canceled" {
		t.Errorf("a subscription that started after the deletion is %s at Stripe; nobody would ever cancel it", got)
	}
	var rows int
	if err := h.pool.QueryRow(ctx, `select (select count(*) from keel.subscriptions) + (select count(*) from keel.entitlements) + (select count(*) from keel.payment_customers)`).Scan(&rows); err != nil || rows != 0 {
		t.Errorf("%d rows of the deleted account came back (%v)", rows, err)
	}
	if !strings.Contains(h.logs.String(), "a payment arrived for a deleted account") {
		t.Error("a payment for a deleted account must be logged for someone to refund")
	}
}

func TestACustomerDeletedInTheDashboardIsReplaced(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	h.checkout(ana, "pro-30d")
	first := h.last("POST", "/v1/checkout/sessions").Form.Get("customer")
	h.fake.RemoveCustomer(first)

	if _, err := h.pay.Portal(ctx, ana, Name, "https://site.example/billing"); !errors.Is(err, payments.ErrNoCustomer) {
		t.Errorf("portal for a customer Stripe no longer has: %v, want ErrNoCustomer", err)
	}
	session := h.checkout(ana, "pro-30d")
	second := h.last("POST", "/v1/checkout/sessions").Form.Get("customer")
	if second == first || !strings.HasPrefix(second, "cus_") {
		t.Fatalf("the checkout after the loss used customer %q", second)
	}
	h.deliver(h.fake.Pay(session)...)
	if !h.entitled(7, "pro") {
		t.Error("a payment by the new customer was not counted")
	}
}
