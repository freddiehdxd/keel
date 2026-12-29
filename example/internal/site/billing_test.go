package site_test

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/payments/stripe"
	"github.com/freddiehdxd/keel/payments/stripe/stripefake"

	"github.com/freddiehdxd/keel-starter/internal/site"
)

// withStripe returns a site that sells through a stand-in for Stripe.
func withStripe(t *testing.T) (*site.App, http.Handler, *stripefake.Server) {
	t.Helper()
	const key = "sk_test_example"
	fake := stripefake.New(key)
	t.Cleanup(fake.Close)
	fake.AddPrice("price_monthly", 900, "usd", "month")
	fake.AddPrice("price_yearly", 9000, "usd", "year")
	card, err := stripe.New(&stripe.Config{SecretKey: key, WebhookSecret: config.Secret(fake.WebhookSecret), URL: fake.URL},
		config.Test, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	app, h := newAppWith(t, func(p *site.Parts) {
		p.Providers = []payments.Provider{card}
		p.StripePrices = map[string]string{site.PriceProMonthly: "price_monthly", site.PriceProYearly: "price_yearly"}
	})
	return app, h, fake
}

func TestPricingPage(t *testing.T) {
	// A site with no way to take money still shows its prices.
	_, plain := newApp(t)
	rec := do(plain, "GET", "/pricing", nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "Pro") || !strings.Contains(rec.Body.String(), "$9.00") {
		t.Fatalf("the pricing page without a provider: status %d", rec.Code)
	}

	_, h, _ := withStripe(t)
	body := do(h, "GET", "/pricing", nil).Body.String()
	for _, want := range []string{"Pricing", "Pro", "$9.00", "Longer videos", "refund policy"} {
		if !strings.Contains(body, want) {
			t.Errorf("the pricing page lacks %q", want)
		}
	}
	if body := do(h, "GET", "/pricing?every=year", nil).Body.String(); !strings.Contains(body, "$90.00") {
		t.Error("the yearly price is not shown when asked for")
	}
}

func TestBuyingASubscriptionEndToEnd(t *testing.T) {
	app, h, fake := withStripe(t)
	cookie, id := login(t, app, "buyer@example.com")
	ctx := context.Background()
	// Stripe reaches the site's webhook over HTTP.
	srv := httptest.NewServer(h)
	defer srv.Close()

	if pro, _ := app.Pay.Entitled(ctx, id, site.PlanPro); pro {
		t.Fatal("entitled before paying")
	}
	rec := form(h, "/billing/checkout", cookie, "price="+site.PriceProMonthly+"&provider=stripe")
	_, target, ok := strings.Cut(rec.Header().Get("Refresh"), "; url=")
	if !ok || !strings.HasPrefix(target, fake.URL) {
		t.Fatalf("checkout: status %d, Refresh %q\n%s", rec.Code, rec.Header().Get("Refresh"), rec.Body.String())
	}
	// Nothing is granted for starting a checkout.
	if pro, _ := app.Pay.Entitled(ctx, id, site.PlanPro); pro {
		t.Fatal("entitled before the provider said so")
	}
	// The buyer pays on Stripe's page; Stripe tells the site.
	if err := fake.Deliver(srv.URL+"/webhooks/stripe", fake.Pay(fake.SessionID(target))...); err != nil {
		t.Fatal(err)
	}
	if pro, _ := app.Pay.Entitled(ctx, id, site.PlanPro); !pro {
		t.Fatal("not entitled after the payment")
	}

	// The site shows it: the members page, the billing page, the admin.
	if body := send(h, "GET", "/members", cookie, "", nil).Body.String(); !strings.Contains(body, ">Pro<") && !strings.Contains(body, "Pro\n") {
		t.Error("the members page does not show the plan")
	}
	body := send(h, "GET", "/billing", cookie, "", nil).Body.String()
	for _, want := range []string{"Pro", "$9.00"} {
		if !strings.Contains(body, want) {
			t.Errorf("the billing page lacks %q", want)
		}
	}
	// A receipt goes out through the job queue, to the account's address.
	runJobs(t, app)
	entries, _, _ := app.Mail.Log(ctx, "sent", "receipt", 10, 0)
	if len(entries) != 1 || entries[0].To != "buyer@example.com" {
		t.Errorf("receipt: %+v", entries)
	}
	boss := adminLogin(t, app, "boss@example.com")
	if body := send(h, "GET", "/admin/payments", boss, "", nil).Body.String(); !strings.Contains(body, "buyer@example.com") || !strings.Contains(body, "900") {
		t.Error("the admin's payments section does not list the payment")
	}
	if body := send(h, "GET", "/admin", boss, "", nil).Body.String(); !strings.Contains(body, "$9.00") {
		t.Error("the dashboard does not show the revenue")
	}

	// A webhook with a bad signature changes nothing.
	req := httptest.NewRequest("POST", "/webhooks/stripe", strings.NewReader(`{"id":"evt_forged","type":"customer.subscription.deleted"}`))
	req.Header.Set("Stripe-Signature", "t=1,v1=00")
	out := httptest.NewRecorder()
	h.ServeHTTP(out, req)
	if out.Code != http.StatusBadRequest {
		t.Errorf("a forged webhook: status %d", out.Code)
	}
	if pro, _ := app.Pay.Entitled(ctx, id, site.PlanPro); !pro {
		t.Error("a forged webhook took the plan away")
	}

	// Deleting the account ends the subscription at Stripe.
	sub := fake.Subscription(fake.SessionID(target))
	token := strings.TrimPrefix(cookie, app.Auth.SessionCookieName()+"=")
	if err := app.Auth.DeleteAccount(ctx, token, authMeta); err != nil {
		t.Fatal(err)
	}
	if status := fake.SubscriptionStatus(sub); status != "canceled" {
		t.Errorf("after the account was deleted the subscription is %q at Stripe", status)
	}
}

func TestThirtyDaysOfAccessAndTheReminder(t *testing.T) {
	app, h, fake := withStripe(t)
	cookie, id := login(t, app, "month@example.com")
	ctx := context.Background()
	srv := httptest.NewServer(h)
	defer srv.Close()

	rec := form(h, "/billing/checkout", cookie, "price="+site.PricePro30Days+"&provider=stripe")
	_, target, ok := strings.Cut(rec.Header().Get("Refresh"), "; url=")
	if !ok {
		t.Fatalf("checkout: status %d\n%s", rec.Code, rec.Body.String())
	}
	if err := fake.Deliver(srv.URL+"/webhooks/stripe", fake.Pay(fake.SessionID(target))...); err != nil {
		t.Fatal(err)
	}
	if pro, _ := app.Pay.Entitled(ctx, id, site.PlanPro); !pro {
		t.Fatal("not entitled after paying for thirty days")
	}
	// The access has an end; bring it near and run the daily reminder job.
	if _, err := app.Pool.Exec(ctx, `update keel.entitlements set expires_at = now() + interval '5 days' where user_id = $1`, id); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Jobs.Enqueue(ctx, "payments.reminders", nil); err != nil {
		t.Fatal(err)
	}
	runJobs(t, app)
	runJobs(t, app) // the reminder's own mail job
	entries, _, _ := app.Mail.Log(ctx, "sent", "ends in a few days", 10, 0)
	if len(entries) != 1 || entries[0].To != "month@example.com" {
		all, _, _ := app.Mail.Log(ctx, "", "", 10, 0)
		t.Fatalf("the reminder: %+v (all mail: %+v)", entries, all)
	}
}
