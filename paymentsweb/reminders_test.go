package paymentsweb

import (
	"context"
	"io"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/web"
)

func TestReminderEmails(t *testing.T) {
	pool := keeltest.NewDB(t, payments.Migrations)
	now := time.Date(2027, 3, 1, 9, 0, 0, 0, time.UTC)
	pay := payments.New(pool, slog.New(slog.NewTextHandler(io.Discard, nil)), payments.Options{
		Now: func() time.Time { return now },
		Plans: []payments.Plan{{ID: "pro", Name: "Pro", Grants: []string{"pro"},
			Prices: []payments.Price{{ID: "pro-30d", Amount: 1000, Currency: "usd", Period: 30 * 24 * time.Hour}}}},
		Providers: []payments.Provider{transfer{}},
	})
	ctx := context.Background()
	if err := pay.Apply(ctx, "transfer", payments.PaymentSucceeded{
		EventInfo: payments.EventInfo{EventID: "evt_1", EventType: "paid"}, ProviderID: "pay_1", UserID: 7, PriceID: "pro-30d", Amount: 1000, Currency: "usd",
	}); err != nil {
		t.Fatal(err)
	}
	site, _ := url.Parse("https://example.com")
	box := &outbox{}
	c := Config{
		Payments: pay, Sender: box, SiteName: "Test Site", Site: web.SiteConfig{URL: site},
		Email: func(context.Context, int64) (string, error) { return "ada@example.com", nil },
	}

	// Nothing while weeks are left.
	if n, err := SendReminders(ctx, c); n != 0 || err != nil {
		t.Fatalf("with 30 days left: %d, %v", n, err)
	}
	now = now.Add(24 * 24 * time.Hour)
	if n, err := SendReminders(ctx, c); n != 1 || err != nil {
		t.Fatalf("with 6 days left: %d, %v", n, err)
	}
	m := box.sent[0]
	if m.To != "ada@example.com" || m.Subject != "Your Pro access ends in a few days" {
		t.Errorf("the reminder: to %q, subject %q", m.To, m.Subject)
	}
	for _, want := range []string{"31 March 2027", "https://example.com/pricing", "Renew", "does not renew by itself"} {
		if !strings.Contains(m.Text, want) || !strings.Contains(m.HTML, want) {
			t.Errorf("the reminder lacks %q:\n%s", want, m.Text)
		}
	}
	// Not twice.
	if n, _ := SendReminders(ctx, c); n != 0 {
		t.Fatalf("asked again: %d", n)
	}
	// A day left, then ended.
	now = now.Add(5*24*time.Hour + 12*time.Hour)
	SendReminders(ctx, c)
	now = now.Add(24 * time.Hour)
	SendReminders(ctx, c)
	if len(box.sent) != 3 || box.sent[1].Subject != "Your Pro access ends tomorrow" || box.sent[2].Subject != "Your Pro access has ended" {
		var subjects []string
		for _, m := range box.sent {
			subjects = append(subjects, m.Subject)
		}
		t.Fatalf("subjects: %q", subjects)
	}
}
