package payments

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/keeltest"
)

// fakeProvider is a payment provider that records what it is asked.
type fakeProvider struct {
	name      string
	recurring bool
	portal    bool

	mu        sync.Mutex
	customers int
	checkouts []CheckoutInput
	portals   []PortalInput
	cancelled []string
	cancelErr error
	deleted   []string
	deleteErr error
	// lost makes Checkout and Portal say the customer no longer exists
	// there, once for each customer id listed.
	lost     map[string]bool
	events   []Event
	parseErr error
}

func (p *fakeProvider) Name() string { return p.name }

func (p *fakeProvider) Sells(price Price) bool { return p.recurring || price.Kind() != Recurring }

func (p *fakeProvider) HasPortal() bool { return p.portal }

func (p *fakeProvider) Checkout(_ context.Context, in CheckoutInput) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lost[in.CustomerID] {
		return "", fmt.Errorf("no such customer: %w", ErrCustomerGone)
	}
	p.checkouts = append(p.checkouts, in)
	return "https://pay.example/checkout/" + in.Price.ID, nil
}

func (p *fakeProvider) Portal(_ context.Context, in PortalInput) (string, error) {
	if !p.portal {
		return "", ErrNoPortal
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.lost[in.CustomerID] {
		return "", fmt.Errorf("no such customer: %w", ErrCustomerGone)
	}
	p.portals = append(p.portals, in)
	return "https://pay.example/portal/" + in.CustomerID, nil
}

func (p *fakeProvider) ParseWebhook(_ context.Context, _ *http.Request) ([]Event, error) {
	return p.events, p.parseErr
}

// withCustomers is a provider that keeps a customer record per account.
type withCustomers struct{ *fakeProvider }

func (p withCustomers) CreateCustomer(_ context.Context, u UserRef) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.customers++
	if p.customers > 1 {
		// A second record for the same account gets a new id, as a real
		// provider gives.
		return fmt.Sprintf("cus_%d_%d", u.ID, p.customers), nil
	}
	return fmt.Sprintf("cus_%d", u.ID), nil
}

// withDeletion is a provider that can also remove a customer record, and
// with it everything the customer is still being charged for.
type withDeletion struct{ withCustomers }

func (p withDeletion) DeleteCustomer(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.deleteErr != nil {
		return p.deleteErr
	}
	p.deleted = append(p.deleted, id)
	return nil
}

func (p withCustomers) CancelSubscription(_ context.Context, id string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.cancelErr != nil {
		return p.cancelErr
	}
	p.cancelled = append(p.cancelled, id)
	return nil
}

var day = 24 * time.Hour

// catalog is the plans the tests sell.
func catalog() []Plan {
	return []Plan{
		{
			ID: "pro", Name: "Pro", Description: "For people who do this for a living.", Features: []string{"Everything"},
			Grants: []string{"pro"},
			Prices: []Price{
				{ID: "pro-monthly", Amount: 900, Currency: "usd", Every: Month, Refs: map[string]string{"card": "price_m"}},
				{ID: "pro-yearly", Amount: 9000, Currency: "usd", Every: Year, Refs: map[string]string{"card": "price_y"}},
				{ID: "pro-30d", Amount: 1000, Currency: "usd", Period: 30 * day},
				{ID: "pro-life", Amount: 19900, Currency: "usd"},
			},
		},
		{
			ID: "team", Name: "Team", Grants: []string{"pro", "team"},
			Prices: []Price{
				{ID: "team-monthly", Amount: 2900, Currency: "usd", Every: Month, Refs: map[string]string{"card": "price_t"}},
			},
		},
	}
}

type harness struct {
	t    *testing.T
	s    *Service
	pool *pgxpool.Pool
	card *fakeProvider
	slip *fakeProvider
	now  time.Time
	mu   sync.Mutex
	paid []Receipt
}

func newHarness(t *testing.T) *harness {
	t.Helper()
	h := &harness{t: t, now: time.Date(2027, 1, 10, 12, 0, 0, 0, time.UTC)}
	h.pool = keeltest.NewDB(t, Migrations)
	h.card = &fakeProvider{name: "card", recurring: true, portal: true}
	h.slip = &fakeProvider{name: "slip"}
	h.s = New(h.pool, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Plans:     catalog(),
		Providers: []Provider{withCustomers{h.card}, h.slip},
		Now: func() time.Time {
			h.mu.Lock()
			defer h.mu.Unlock()
			return h.now
		},
		OnPaid: func(_ context.Context, r Receipt) {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.paid = append(h.paid, r)
		},
	})
	return h
}

func (h *harness) advance(d time.Duration) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.now = h.now.Add(d)
}

func (h *harness) clock() time.Time {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.now
}

func (h *harness) apply(events ...Event) {
	h.t.Helper()
	if err := h.s.Apply(context.Background(), "card", events...); err != nil {
		h.t.Fatalf("apply: %v", err)
	}
}

func (h *harness) entitled(user int64, name string) bool {
	h.t.Helper()
	ok, err := h.s.Entitled(context.Background(), user, name)
	if err != nil {
		h.t.Fatalf("entitled: %v", err)
	}
	return ok
}

// expiry returns when the account's entitlement to name ends, taking the
// latest when it has several. ok is false when it has none.
func (h *harness) expiry(user int64, name string) (at time.Time, forever, ok bool) {
	h.t.Helper()
	list, err := h.s.Entitlements(context.Background(), user)
	if err != nil {
		h.t.Fatal(err)
	}
	for _, e := range list {
		if e.Name != name {
			continue
		}
		ok = true
		if e.Expires.IsZero() {
			forever = true
		} else if e.Expires.After(at) {
			at = e.Expires
		}
	}
	return at, forever, ok
}

// lastExpiry returns the latest end among the account's entitlements to
// name, whether or not they are still live.
func (h *harness) lastExpiry(user int64, name string) time.Time {
	h.t.Helper()
	var at *time.Time
	if err := h.pool.QueryRow(context.Background(), `select max(expires_at) from keel.entitlements where user_id = $1 and name = $2`, user, name).Scan(&at); err != nil {
		h.t.Fatal(err)
	}
	if at == nil {
		return time.Time{}
	}
	return at.UTC()
}

func (h *harness) count(query string, args ...any) int {
	h.t.Helper()
	var n int
	if err := h.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		h.t.Fatal(err)
	}
	return n
}

// snapshot is everything the tables hold, for "nothing changed" checks.
func (h *harness) snapshot() string {
	h.t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`select coalesce(string_agg(format('%s|%s|%s|%s|%s|%s|%s', user_id, provider_id, plan, price, status, current_period_end, cancel_at_period_end), E'\n' order by provider_id), '') from keel.subscriptions`,
		`select coalesce(string_agg(format('%s|%s|%s|%s|%s|%s|%s|%s', user_id, provider_id, plan, price, amount, status, refunded_amount, paid_at), E'\n' order by provider_id), '') from keel.payments`,
		`select coalesce(string_agg(format('%s|%s|%s|%s|%s', user_id, name, source, source_ref, expires_at), E'\n' order by name, source, source_ref), '') from keel.entitlements`,
	} {
		var s string
		if err := h.pool.QueryRow(context.Background(), q).Scan(&s); err != nil {
			h.t.Fatal(err)
		}
		b.WriteString(s + "\n--\n")
	}
	return b.String()
}

// sub builds a subscription event for account 7 on the monthly price.
func (h *harness) sub(id string, status SubscriptionStatus, periodEnd time.Time, change ...func(*SubscriptionChanged)) SubscriptionChanged {
	e := SubscriptionChanged{
		EventInfo:  EventInfo{EventID: id, EventType: "customer.subscription.updated"},
		ProviderID: "sub_1", UserID: 7, PriceRef: "price_m",
		Status: status, PeriodEnd: periodEnd, PaidThrough: periodEnd, At: h.clock(),
	}
	for _, c := range change {
		c(&e)
	}
	return e
}

func paidEvent(id, payment, price string, amount int64) PaymentSucceeded {
	return PaymentSucceeded{
		EventInfo:  EventInfo{EventID: id, EventType: "checkout.session.completed"},
		ProviderID: payment, UserID: 7, PriceID: price, Amount: amount, Currency: "usd",
	}
}

func TestASubscriptionGrantsItsPlanUntilThePeriodEndsPlusGrace(t *testing.T) {
	h := newHarness(t)
	if h.entitled(7, "pro") {
		t.Fatal("entitled before paying")
	}
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end))

	if !h.entitled(7, "pro") || h.entitled(7, "team") || h.entitled(8, "pro") {
		t.Fatal("the subscription should grant pro to account 7 and nothing else")
	}
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(end.Add(3 * day)) {
		t.Errorf("entitlement ends %v, want the period end plus three days (%v)", at, end.Add(3*day))
	}
	sub, err := h.s.Subscription(context.Background(), 7)
	if err != nil || sub == nil {
		t.Fatalf("subscription: %v %v", sub, err)
	}
	if sub.Plan != "pro" || sub.Price != "pro-monthly" || sub.Status != Active || !sub.PeriodEnd.Equal(end) || sub.Provider != "card" || sub.ProviderID != "sub_1" {
		t.Errorf("subscription = %+v", sub)
	}
	if other, err := h.s.Subscription(context.Background(), 8); err != nil || other != nil {
		t.Errorf("account 8 has subscription %v (%v)", other, err)
	}
}

func TestTheSameEventDeliveredTwiceChangesNothing(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	events := []Event{
		h.sub("evt_1", Active, end),
		paidEvent("evt_2", "pi_1", "pro-30d", 1000),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_3", EventType: "invoice.paid"}, ProviderID: "pi_2", UserID: 7, PriceRef: "price_m", Amount: 900, Currency: "usd", SubscriptionID: "sub_1"},
	}
	h.apply(events...)
	before := h.snapshot()
	paidBefore := len(h.paid)
	if paidBefore != 2 {
		t.Fatalf("OnPaid ran %d times for two payments", paidBefore)
	}

	h.advance(time.Hour)
	h.apply(events...)
	h.apply(events[1])
	if after := h.snapshot(); after != before {
		t.Errorf("a second delivery changed something:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(h.paid) != paidBefore {
		t.Errorf("OnPaid ran again on a second delivery")
	}
	if n := h.count(`select count(*) from keel.payment_events`); n != 3 {
		t.Errorf("%d events recorded, want 3", n)
	}

	// The event's id alone decides: whatever arrives under an id that has
	// been applied is skipped without being looked at.
	h.apply(paidEvent("evt_2", "pi_other", "pro-life", 19900))
	if after := h.snapshot(); after != before {
		t.Errorf("an event id that was already applied was applied again:\n%s", after)
	}
}

func TestAReplayUnderANewEventIDChangesNothing(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end), paidEvent("evt_2", "pi_1", "pro-30d", 1000))
	before := h.snapshot()

	// The provider sends the same facts again as new events.
	h.apply(h.sub("evt_10", Active, end), paidEvent("evt_20", "pi_1", "pro-30d", 1000))
	if after := h.snapshot(); after != before {
		t.Errorf("a replay under new event ids changed something:\nbefore:\n%s\nafter:\n%s", before, after)
	}
	if len(h.paid) != 1 {
		t.Errorf("OnPaid ran %d times for one payment", len(h.paid))
	}
}

func TestEventsAppliedOutOfOrderEndInTheRightState(t *testing.T) {
	h := newHarness(t)
	t0 := h.clock()
	end := t0.Add(30 * day)

	// What happened at the provider: created, then cancelled at once.
	created := h.sub("evt_1", Active, end, func(e *SubscriptionChanged) { e.At = t0 })
	ended := h.sub("evt_2", Ended, end, func(e *SubscriptionChanged) { e.At = t0.Add(time.Minute) })

	// They arrive the other way round.
	h.advance(2 * time.Minute)
	h.apply(ended)
	h.apply(created)

	if h.entitled(7, "pro") {
		t.Error("the older event brought the ended subscription back")
	}
	if sub, _ := h.s.Subscription(context.Background(), 7); sub != nil {
		t.Errorf("current subscription = %+v, want none", sub)
	}
	var status string
	if err := h.pool.QueryRow(context.Background(), `select status from keel.subscriptions where provider_id = 'sub_1'`).Scan(&status); err != nil || status != "ended" {
		t.Errorf("stored status %q (%v), want ended", status, err)
	}

	// A refund that arrives before the payment it refunds.
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_3", EventType: "charge.refunded"}, ProviderID: "pi_9", UserID: 7, Amount: 19900, Refunded: 19900, Currency: "usd", Full: true})
	h.apply(paidEvent("evt_4", "pi_9", "pro-life", 19900))
	if h.entitled(7, "pro") {
		t.Error("a payment that was already refunded granted access")
	}
	var payStatus, plan string
	if err := h.pool.QueryRow(context.Background(), `select status, plan from keel.payments where provider_id = 'pi_9'`).Scan(&payStatus, &plan); err != nil || payStatus != "refunded" || plan != "pro" {
		t.Errorf("payment is %q for plan %q (%v), want refunded for pro", payStatus, plan, err)
	}
	if len(h.paid) != 0 {
		t.Error("a receipt was sent for a refunded payment")
	}

	// A failure that arrives after the success of the same payment.
	h.apply(paidEvent("evt_5", "pi_10", "pro-30d", 1000))
	h.apply(PaymentFailed{EventInfo: EventInfo{EventID: "evt_6", EventType: "x"}, ProviderID: "pi_10", UserID: 7, PriceID: "pro-30d", Amount: 1000, Currency: "usd"})
	if err := h.pool.QueryRow(context.Background(), `select status from keel.payments where provider_id = 'pi_10'`).Scan(&payStatus); err != nil || payStatus != "paid" {
		t.Errorf("a late failure turned a paid payment into %q", payStatus)
	}
	if !h.entitled(7, "pro") {
		t.Error("a late failure took the access away")
	}
}

func TestGraceAfterAFailedRenewal(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end))

	// The renewal is due and the card is declined. The provider has moved
	// on to the next period, but nothing has been paid for it.
	h.advance(30 * day)
	next := end.Add(30 * day)
	h.apply(
		h.sub("evt_2", PastDue, next, func(e *SubscriptionChanged) { e.PaidThrough = end }),
		PaymentFailed{EventInfo: EventInfo{EventID: "evt_3", EventType: "invoice.payment_failed"}, ProviderID: "pi_2", UserID: 7, PriceRef: "price_m", Amount: 900, Currency: "usd", SubscriptionID: "sub_1"},
	)

	if !h.entitled(7, "pro") {
		t.Fatal("access ended at once when the renewal failed; it should last three more days")
	}
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(end.Add(3 * day)) {
		t.Errorf("access ends %v, want three days after the renewal was due (%v)", at, end.Add(3*day))
	}
	sub, _ := h.s.Subscription(context.Background(), 7)
	if sub == nil || sub.Status != PastDue {
		t.Fatalf("subscription = %+v, want past due", sub)
	}
	if n := h.count(`select count(*) from keel.payments where status = 'failed' and subscription_ref = 'sub_1'`); n != 1 {
		t.Errorf("%d failed payments recorded, want 1", n)
	}

	h.advance(2 * day)
	if !h.entitled(7, "pro") {
		t.Error("access ended before the three days were up")
	}
	if st, _ := h.s.Standings(context.Background(), 7); len(st) != 1 || st[0].Lapsed || !st[0].Expires.Equal(end.Add(3*day)) {
		t.Errorf("standings during the grace period = %+v", st)
	}
	h.advance(day + time.Second)
	if h.entitled(7, "pro") {
		t.Error("access is still there after three days without payment")
	}
	// The subscription is still running at the provider, so it is still
	// listed: the account needs a way to its billing portal to pay.
	st, err := h.s.Standings(context.Background(), 7)
	if err != nil || len(st) != 1 {
		t.Fatalf("standings after the grace period: %+v %v", st, err)
	}
	if got := st[0]; !got.Lapsed || got.Plan.ID != "pro" || got.Subscription == nil || got.Subscription.Status != PastDue || !got.Expires.Equal(end.Add(3*day)) || got.Provider != "card" {
		t.Errorf("standing after the grace period = %+v", got)
	}
	if got, err := h.s.Portals(context.Background(), 7); err != nil || len(got) != 1 || got[0] != "card" {
		t.Errorf("portals = %v %v", got, err)
	}
	if got, _ := h.s.Portals(context.Background(), 8); len(got) != 0 {
		t.Errorf("portals of an account that never subscribed = %v", got)
	}

	// It stays unpaid and the provider moves it into yet another period.
	// That is not a reason to let the account back in for three more days.
	h.advance(27 * day)
	third := next.Add(30 * day)
	h.apply(h.sub("evt_3b", PastDue, third, func(e *SubscriptionChanged) { e.PaidThrough = next }))
	if h.entitled(7, "pro") {
		t.Fatal("a second unpaid period gave the account access again")
	}
	if at := h.lastExpiry(7, "pro"); !at.Equal(end.Add(3 * day)) {
		t.Errorf("while past due the end moved to %v; it must stay at %v", at, end.Add(3*day))
	}

	// The card is fixed and the retry goes through.
	h.apply(
		h.sub("evt_4", Active, next),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_5", EventType: "invoice.paid"}, ProviderID: "pi_2", UserID: 7, PriceRef: "price_m", Amount: 900, Currency: "usd", SubscriptionID: "sub_1"},
	)
	if !h.entitled(7, "pro") {
		t.Error("access did not come back when the retry was paid")
	}
	if n := h.count(`select count(*) from keel.payments where status = 'paid' and provider_id = 'pi_2'`); n != 1 {
		t.Errorf("the failed payment did not become paid")
	}
	if len(h.paid) != 1 || h.paid[0].Plan.ID != "pro" || h.paid[0].Price.ID != "pro-monthly" || h.paid[0].Payment.Amount != 900 {
		t.Errorf("receipts = %+v", h.paid)
	}
}

func TestCancelAtPeriodEnd(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end))

	// The customer cancels. The subscription runs to the end of what was
	// paid for and no further, so there is nothing to give grace for.
	h.advance(5 * day)
	h.apply(h.sub("evt_2", Active, end, func(e *SubscriptionChanged) { e.CancelAtPeriodEnd = true }))
	if !h.entitled(7, "pro") {
		t.Fatal("cancelling took the access away before the period ended")
	}
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(end) {
		t.Errorf("access ends %v, want exactly the period end %v", at, end)
	}
	sub, _ := h.s.Subscription(context.Background(), 7)
	if sub == nil || !sub.CancelAtPeriodEnd {
		t.Fatalf("subscription = %+v, want it marked as ending", sub)
	}

	// They change their mind.
	h.apply(h.sub("evt_3", Active, end))
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(end.Add(3 * day)) {
		t.Errorf("after resuming, access ends %v, want %v", at, end.Add(3*day))
	}

	// And cancel again; this time the period runs out.
	h.apply(h.sub("evt_4", Active, end, func(e *SubscriptionChanged) { e.CancelAtPeriodEnd = true }))
	h.advance(25*day + time.Second)
	if h.entitled(7, "pro") {
		t.Error("access outlived the period of a cancelled subscription")
	}
	h.apply(h.sub("evt_5", Ended, end))
	if sub, _ := h.s.Subscription(context.Background(), 7); sub != nil {
		t.Errorf("an ended subscription is still the current one: %+v", sub)
	}
}

func TestEndingASubscriptionEndsAccessAtOnce(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end))
	h.advance(day)
	h.apply(h.sub("evt_2", Ended, end))
	if h.entitled(7, "pro") {
		t.Error("access survived the end of the subscription")
	}
}

func TestChangingPlanSwapsWhatIsGranted(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(h.sub("evt_1", Active, end, func(e *SubscriptionChanged) { e.PriceRef = "price_t" }))
	if !h.entitled(7, "pro") || !h.entitled(7, "team") {
		t.Fatal("the team plan should grant pro and team")
	}
	h.advance(time.Hour)
	h.apply(h.sub("evt_2", Active, end))
	if !h.entitled(7, "pro") || h.entitled(7, "team") {
		t.Error("moving down to pro should keep pro and end team")
	}
	if sub, _ := h.s.Subscription(context.Background(), 7); sub == nil || sub.Plan != "pro" {
		t.Errorf("subscription = %+v", sub)
	}
}

func TestARefundEndsTheEntitlementThePaymentCreated(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-life", 19900))
	if !h.entitled(7, "pro") {
		t.Fatal("not entitled after paying")
	}

	// Part of it is given back: the payment stands.
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_2", EventType: "charge.refunded"}, ProviderID: "pi_1", UserID: 7, Amount: 19900, Refunded: 5000, Currency: "usd"})
	if !h.entitled(7, "pro") {
		t.Error("a partial refund ended the entitlement")
	}
	if n := h.count(`select refunded_amount from keel.payments where provider_id = 'pi_1'`); n != 5000 {
		t.Errorf("refunded amount %d, want 5000", n)
	}

	// All of it is given back.
	h.advance(time.Hour)
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_3", EventType: "charge.refunded"}, ProviderID: "pi_1", UserID: 7, Amount: 19900, Refunded: 19900, Currency: "usd", Full: true})
	if h.entitled(7, "pro") {
		t.Error("still entitled after a full refund")
	}
	list, _, err := h.s.Payments(context.Background(), 7, 10, 0)
	if err != nil || len(list) != 1 {
		t.Fatalf("payments: %v %v", list, err)
	}
	if p := list[0]; p.Status != Refunded || p.Refunded != 19900 || !p.RefundedAt.Equal(h.clock()) || p.Plan != "pro" || p.Price != "pro-life" {
		t.Errorf("payment = %+v", p)
	}

	// A refund of one payment leaves another alone.
	h.apply(paidEvent("evt_4", "pi_2", "pro-life", 19900))
	if !h.entitled(7, "pro") {
		t.Error("buying again after a refund did not grant access")
	}

	// A refund of a payment nobody here made is ignored.
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_5", EventType: "charge.refunded"}, ProviderID: "pi_other", CustomerID: "cus_unknown", Amount: 100, Refunded: 100, Currency: "usd", Full: true})
	if n := h.count(`select count(*) from keel.payments where provider_id = 'pi_other'`); n != 0 {
		t.Error("a refund for an unknown customer was recorded")
	}
}

func TestPrepaidPeriodsStack(t *testing.T) {
	h := newHarness(t)
	start := h.clock()
	h.apply(paidEvent("evt_1", "pi_1", "pro-30d", 1000))
	if at, forever, ok := h.expiry(7, "pro"); !ok || forever || !at.Equal(start.Add(30*day)) {
		t.Fatalf("first period ends %v (forever %v, found %v), want %v", at, forever, ok, start.Add(30*day))
	}

	// Renewing early loses nothing: the new period starts where the old
	// one ends.
	h.advance(10 * day)
	h.apply(paidEvent("evt_2", "pi_2", "pro-30d", 1000))
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(start.Add(60 * day)) {
		t.Errorf("after renewing early, access ends %v, want %v", at, start.Add(60*day))
	}

	// Renewing after it ran out starts from now.
	h.advance(100 * day)
	if h.entitled(7, "pro") {
		t.Fatal("still entitled long after both periods")
	}
	h.apply(paidEvent("evt_3", "pi_3", "pro-30d", 1000))
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(h.clock().Add(30 * day)) {
		t.Errorf("after renewing late, access ends %v, want %v", at, h.clock().Add(30*day))
	}
	if !h.entitled(7, "pro") {
		t.Error("not entitled after renewing")
	}

	// Refunding one period ends that period's entitlement only.
	h.apply(paidEvent("evt_4", "pi_4", "pro-30d", 1000))
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_5", EventType: "charge.refunded"}, ProviderID: "pi_3", UserID: 7, Amount: 1000, Refunded: 1000, Currency: "usd", Full: true})
	if !h.entitled(7, "pro") {
		t.Error("refunding one period ended the other")
	}
	if len(h.paid) != 4 {
		t.Errorf("%d receipts for four payments", len(h.paid))
	}
}

func TestAOneTimePriceLastsForever(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_1", "pi_1", "pro-life", 19900))
	h.advance(50 * 365 * day)
	if !h.entitled(7, "pro") {
		t.Fatal("a one-time purchase ran out")
	}
	if _, forever, ok := h.expiry(7, "pro"); !ok || !forever {
		t.Error("the entitlement has an end date")
	}
	st, err := h.s.Standings(context.Background(), 7)
	if err != nil || len(st) != 1 {
		t.Fatalf("standings: %+v %v", st, err)
	}
	if s := st[0]; s.Plan.ID != "pro" || s.Price.ID != "pro-life" || s.Source != FromPayment || !s.Expires.IsZero() || s.Provider != "card" {
		t.Errorf("standing = %+v", s)
	}
	// Buying it a second time is refused before any money moves.
	_, err = h.s.Checkout(context.Background(), UserRef{ID: 7, Email: "ana@example.com"}, "pro-life", "card", "https://site.example/ok", "https://site.example/no")
	if !errors.Is(err, ErrAlreadyOwned) {
		t.Errorf("buying it twice: %v, want ErrAlreadyOwned", err)
	}
}

func TestTwoDeliveriesOfOneEventAtOnceProduceOneResult(t *testing.T) {
	h := newHarness(t)
	event := paidEvent("evt_1", "pi_1", "pro-30d", 1000)
	const deliveries = 6
	var wg sync.WaitGroup
	errs := make(chan error, deliveries)
	start := make(chan struct{})
	for range deliveries {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			errs <- h.s.Apply(context.Background(), "card", event)
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Errorf("a delivery failed: %v", err)
		}
	}
	if n := h.count(`select count(*) from keel.payments`); n != 1 {
		t.Errorf("%d payment rows, want 1", n)
	}
	if n := h.count(`select count(*) from keel.entitlements`); n != 1 {
		t.Errorf("%d entitlement rows, want 1", n)
	}
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(h.clock().Add(30 * day)) {
		t.Errorf("the period was added more than once: ends %v", at)
	}
	if len(h.paid) != 1 {
		t.Errorf("OnPaid ran %d times", len(h.paid))
	}

	// The same payment under several event ids, all at once.
	h.paid = nil
	var wg2 sync.WaitGroup
	for i := range deliveries {
		wg2.Add(1)
		go func() {
			defer wg2.Done()
			_ = h.s.Apply(context.Background(), "card", paidEvent(fmt.Sprintf("evt_x%d", i), "pi_2", "pro-30d", 1000))
		}()
	}
	wg2.Wait()
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(h.clock().Add(60 * day)) {
		t.Errorf("one payment under several event ids ends at %v, want %v", at, h.clock().Add(60*day))
	}
	if len(h.paid) != 1 {
		t.Errorf("OnPaid ran %d times for one payment under several event ids", len(h.paid))
	}

	// Two different payments at once must both count.
	var wg3 sync.WaitGroup
	for i := range 2 {
		wg3.Add(1)
		go func() {
			defer wg3.Done()
			_ = h.s.Apply(context.Background(), "card", paidEvent(fmt.Sprintf("evt_y%d", i), fmt.Sprintf("pi_y%d", i), "pro-30d", 1000))
		}()
	}
	wg3.Wait()
	if at, _, _ := h.expiry(7, "pro"); !at.Equal(h.clock().Add(120 * day)) {
		t.Errorf("two payments at once end at %v, want both periods added (%v)", at, h.clock().Add(120*day))
	}
}

func TestDeletingAnAccount(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	end := h.clock().Add(30 * day)
	user := UserRef{ID: 7, Email: "ana@example.com"}
	if _, err := h.s.Checkout(ctx, user, "pro-monthly", "card", "https://site.example/ok", "https://site.example/no"); err != nil {
		t.Fatal(err)
	}
	h.apply(
		h.sub("evt_1", Active, end),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_2", EventType: "invoice.paid"}, ProviderID: "pi_1", UserID: 7, PriceRef: "price_m", Amount: 900, Currency: "usd", SubscriptionID: "sub_1"},
		paidEvent("evt_3", "pi_2", "pro-30d", 1000),
	)
	if err := h.s.Grant(ctx, 7, "beta", time.Time{}); err != nil {
		t.Fatal(err)
	}
	// Another account's rows must not be touched.
	other := h.sub("evt_4", Active, end, func(e *SubscriptionChanged) { e.UserID, e.ProviderID = 8, "sub_8" })
	h.apply(other)

	// If the provider cannot be told to stop charging, the account stays.
	h.card.cancelErr = errors.New("the provider is down")
	err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.s.DeleteOwner(ctx, tx, 7) })
	if err == nil {
		t.Fatal("the account was deleted although its subscription could not be cancelled")
	}
	if strings.Contains(err.Error(), "the provider is down") {
		t.Errorf("the error repeats the provider's message: %v", err)
	}
	if !h.entitled(7, "pro") {
		t.Fatal("a failed deletion removed rows")
	}

	h.card.cancelErr = nil
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.s.DeleteOwner(ctx, tx, 7) }); err != nil {
		t.Fatal(err)
	}
	if len(h.card.cancelled) != 1 || h.card.cancelled[0] != "sub_1" {
		t.Errorf("subscriptions cancelled at the provider: %v, want [sub_1]", h.card.cancelled)
	}
	for _, table := range []string{"keel.payment_customers", "keel.subscriptions", "keel.entitlements"} {
		if n := h.count(`select count(*) from ` + table + ` where user_id = 7`); n != 0 {
			t.Errorf("%s still has %d rows of the deleted account", table, n)
		}
	}
	if h.entitled(7, "pro") || h.entitled(7, "beta") {
		t.Error("the deleted account is still entitled")
	}
	if n := h.count(`select count(*) from keel.payments where user_id is null and status = 'paid'`); n != 2 {
		t.Errorf("%d payment rows kept without the account, want 2", n)
	}
	if n := h.count(`select count(*) from keel.payments where user_id = 7`); n != 0 {
		t.Errorf("%d payment rows still name the account", n)
	}
	if !h.entitled(8, "pro") {
		t.Error("deleting one account touched another")
	}

	// Events that arrive late for the deleted account bring nothing back.
	h.advance(time.Hour)
	h.apply(
		h.sub("evt_5", Ended, end),
		h.sub("evt_6", Active, end, func(e *SubscriptionChanged) { e.ProviderID = "sub_2" }),
		paidEvent("evt_7", "pi_3", "pro-life", 19900),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_8", EventType: "invoice.paid"}, ProviderID: "pi_4", CustomerID: "cus_7", PriceRef: "price_m", Amount: 900, Currency: "usd", SubscriptionID: "sub_1"},
	)
	if h.entitled(7, "pro") {
		t.Error("a late event gave a deleted account access")
	}
	if n := h.count(`select count(*) from keel.subscriptions where user_id = 7`) + h.count(`select count(*) from keel.payments where user_id = 7`); n != 0 {
		t.Errorf("late events brought back %d rows", n)
	}
	if _, err := h.s.Checkout(ctx, user, "pro-30d", "card", "https://site.example/ok", "https://site.example/no"); err == nil {
		t.Error("a deleted account could start a checkout")
	}

	// A checkout the account left open is paid after the deletion, and a
	// subscription starts at the provider. Nobody would ever cancel it, so
	// it is cancelled the moment the provider reports it.
	h.card.cancelled = nil
	h.apply(h.sub("evt_9", Active, end, func(e *SubscriptionChanged) { e.ProviderID, e.CustomerID = "sub_late", "cus_7" }))
	if len(h.card.cancelled) != 1 || h.card.cancelled[0] != "sub_late" {
		t.Errorf("a subscription that started for a deleted account was not cancelled at the provider: %v", h.card.cancelled)
	}
	// If the provider cannot be told, the event is not marked as applied,
	// so that its next delivery tries again.
	h.card.cancelErr = errors.New("the provider is down")
	late := h.sub("evt_10", Active, end, func(e *SubscriptionChanged) { e.ProviderID, e.CustomerID = "sub_later", "cus_7" })
	if err := h.s.Apply(ctx, "card", late); err == nil {
		t.Error("a failed cancellation was reported as applied")
	}
	h.card.cancelErr = nil
	h.apply(late)
	if len(h.card.cancelled) != 2 {
		t.Errorf("the second delivery did not cancel: %v", h.card.cancelled)
	}
	// One that has already ended needs nothing, and neither does one that
	// only claims to be the deleted account's.
	h.apply(
		h.sub("evt_11", Ended, end, func(e *SubscriptionChanged) { e.ProviderID, e.CustomerID = "sub_done", "cus_7" }),
		h.sub("evt_12", Active, end, func(e *SubscriptionChanged) { e.ProviderID, e.CustomerID = "sub_other_site", "cus_elsewhere" }),
	)
	if len(h.card.cancelled) != 2 {
		t.Errorf("cancelled more than it should: %v", h.card.cancelled)
	}
	if n := h.count(`select count(*) from keel.subscriptions where user_id = 7`); n != 0 {
		t.Errorf("late subscription events brought back %d rows", n)
	}
}

func TestDeletingAnAccountRemovesItsCustomerWhereTheProviderCan(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	// The same provider, now able to remove a customer record.
	h.s = New(h.pool, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		Plans: catalog(), Providers: []Provider{withDeletion{withCustomers{h.card}}, h.slip}, Now: h.clock,
	})
	user := UserRef{ID: 7, Email: "ana@example.com"}
	if _, err := h.s.Checkout(ctx, user, "pro-monthly", "card", "https://site.example/ok", "https://site.example/no"); err != nil {
		t.Fatal(err)
	}
	h.apply(h.sub("evt_1", Active, h.clock().Add(30*day)))

	h.card.deleteErr = errors.New("the provider is down")
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.s.DeleteOwner(ctx, tx, 7) }); !errors.Is(err, ErrProvider) {
		t.Fatalf("deleting while the provider is down: %v, want ErrProvider", err)
	}
	if !h.entitled(7, "pro") {
		t.Fatal("a failed deletion removed rows")
	}
	h.card.deleteErr = nil
	if err := pgx.BeginFunc(ctx, h.pool, func(tx pgx.Tx) error { return h.s.DeleteOwner(ctx, tx, 7) }); err != nil {
		t.Fatal(err)
	}
	// Removing the customer ends everything it was being charged for, so
	// no subscription is cancelled one by one.
	if len(h.card.deleted) != 1 || h.card.deleted[0] != "cus_7" || len(h.card.cancelled) != 0 {
		t.Errorf("deleted customers %v, cancelled subscriptions %v; want [cus_7] and none", h.card.deleted, h.card.cancelled)
	}
	if h.entitled(7, "pro") {
		t.Error("the deleted account is still entitled")
	}
	// Nothing of the address is kept, only the provider's id for the
	// customer, to recognise a late event.
	var kept int
	if err := h.pool.QueryRow(ctx, `select count(*) from keel.payment_customers_gone where provider = 'card' and provider_customer_id = 'cus_7'`).Scan(&kept); err != nil || kept != 1 {
		t.Errorf("the deleted account's customer id was not noted (%d, %v)", kept, err)
	}
}

func TestACustomerRecordThatIsGoneAtTheProviderIsMadeAgain(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	user := UserRef{ID: 7, Email: "ana@example.com"}
	const ok, no = "https://site.example/ok", "https://site.example/no"
	if _, err := h.s.Checkout(ctx, user, "pro-30d", "card", ok, no); err != nil {
		t.Fatal(err)
	}
	// Somebody deletes the customer in the provider's dashboard.
	h.card.lost = map[string]bool{"cus_7": true}
	if _, err := h.s.Portal(ctx, user, "card", ok); !errors.Is(err, ErrNoCustomer) {
		t.Errorf("portal for a customer the provider no longer has: %v, want ErrNoCustomer", err)
	}
	url, err := h.s.Checkout(ctx, user, "pro-30d", "card", ok, no)
	if err != nil || url == "" {
		t.Fatalf("checkout after the customer was lost: %q %v", url, err)
	}
	if h.card.customers != 2 {
		t.Errorf("%d customers created, want a second one", h.card.customers)
	}
	last := h.card.checkouts[len(h.card.checkouts)-1]
	if last.CustomerID == "cus_7" || last.CustomerID == "" {
		t.Errorf("the new checkout used customer %q", last.CustomerID)
	}
	// The new record is the account's from now on.
	h.apply(PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_1", EventType: "x"}, ProviderID: "pi_1", UserID: 7, CustomerID: last.CustomerID, PriceID: "pro-30d", Amount: 1000, Currency: "usd"})
	if !h.entitled(7, "pro") {
		t.Error("a payment by the new customer record was not counted")
	}
}

func TestAnEventMustNameACustomerOfThisSite(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	end := h.clock().Add(30 * day)
	if _, err := h.s.Checkout(ctx, UserRef{ID: 7, Email: "ana@example.com"}, "pro-monthly", "card", "https://site.example/a", "https://site.example/b"); err != nil {
		t.Fatal(err)
	}

	// Another site that shares the provider account has an account 7 of its
	// own. Its events reach this site too, carrying "account 7" and a
	// customer this site never created. They are not this site's.
	h.apply(
		h.sub("evt_1", Active, end, func(e *SubscriptionChanged) { e.CustomerID = "cus_of_the_other_site" }),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_2", EventType: "x"}, ProviderID: "pi_1", UserID: 7, CustomerID: "cus_of_the_other_site", PriceID: "pro-life", Amount: 19900, Currency: "usd"},
		PaymentRefunded{EventInfo: EventInfo{EventID: "evt_3", EventType: "x"}, ProviderID: "pi_2", UserID: 7, CustomerID: "cus_of_the_other_site", Amount: 100, Refunded: 100, Currency: "usd", Full: true},
	)
	if h.entitled(7, "pro") {
		t.Fatal("an event for another site's customer gave this site's account access")
	}
	if n := h.count(`select count(*) from keel.subscriptions`) + h.count(`select count(*) from keel.payments`) + h.count(`select count(*) from keel.entitlements`); n != 0 {
		t.Errorf("%d rows written for another site's customer", n)
	}
	// A customer of this site with somebody else's account id is not
	// believed either.
	h.apply(h.sub("evt_4", Active, end, func(e *SubscriptionChanged) { e.UserID, e.CustomerID = 8, "cus_7" }))
	if h.entitled(8, "pro") || h.entitled(7, "pro") {
		t.Error("an event whose account and customer do not belong together was applied")
	}
	// The real thing.
	h.apply(h.sub("evt_5", Active, end, func(e *SubscriptionChanged) { e.CustomerID = "cus_7" }))
	if !h.entitled(7, "pro") {
		t.Error("an event for this site's own customer was not applied")
	}

	// A refund of a charge this site knows nothing about leaves no record,
	// even for a customer it knows: the customer can have been charged for
	// something else.
	h.apply(PaymentRefunded{EventInfo: EventInfo{EventID: "evt_6", EventType: "x"}, ProviderID: "pi_other", CustomerID: "cus_7", Amount: 100, Refunded: 100, Currency: "usd", Full: true})
	if n := h.count(`select count(*) from keel.payments where provider_id = 'pi_other'`); n != 0 {
		t.Error("a refund of a charge that is not this site's was recorded")
	}
}

func TestCheckoutCreatesTheCustomerOnceAndReusesIt(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	user := UserRef{ID: 7, Email: "ana@example.com"}
	const ok, no = "https://site.example/ok", "https://site.example/no"

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := h.s.Checkout(ctx, user, "pro-30d", "card", ok, no); err != nil {
				t.Errorf("checkout: %v", err)
			}
		}()
	}
	wg.Wait()
	url, err := h.s.Checkout(ctx, user, "pro-monthly", "card", ok, no)
	if err != nil || url != "https://pay.example/checkout/pro-monthly" {
		t.Fatalf("checkout: %q %v", url, err)
	}
	if h.card.customers != 1 {
		t.Errorf("the provider was asked to create %d customers for one account", h.card.customers)
	}
	if len(h.card.checkouts) != 5 {
		t.Fatalf("%d checkouts reached the provider", len(h.card.checkouts))
	}
	for _, in := range h.card.checkouts {
		if in.CustomerID != "cus_7" || in.User != user || in.SuccessURL != ok || in.CancelURL != no {
			t.Errorf("checkout input = %+v", in)
		}
	}
	last := h.card.checkouts[4]
	if last.Plan.ID != "pro" || last.Price.ID != "pro-monthly" {
		t.Errorf("checkout for %s / %s", last.Plan.ID, last.Price.ID)
	}

	// What is refused.
	for _, c := range []struct {
		price, provider string
		want            error
	}{
		{"nope", "card", ErrUnknownPrice},
		{"pro-30d", "nope", ErrUnknownProvider},
		{"pro-monthly", "slip", ErrCannotSell},
	} {
		if _, err := h.s.Checkout(ctx, user, c.price, c.provider, ok, no); !errors.Is(err, c.want) {
			t.Errorf("checkout of %s with %s: %v, want %v", c.price, c.provider, err, c.want)
		}
	}
	// A provider without customer records gets none.
	if _, err := h.s.Checkout(ctx, user, "pro-30d", "slip", ok, no); err != nil {
		t.Fatal(err)
	}
	if got := h.slip.checkouts[0].CustomerID; got != "" {
		t.Errorf("a provider without customers was given customer %q", got)
	}

	// With a subscription running, a second one is refused.
	h.apply(h.sub("evt_1", Active, h.clock().Add(30*day)))
	if _, err := h.s.Checkout(ctx, user, "pro-yearly", "card", ok, no); !errors.Is(err, ErrAlreadySubscribed) {
		t.Errorf("second subscription: %v, want ErrAlreadySubscribed", err)
	}
	if _, err := h.s.Checkout(ctx, user, "pro-30d", "card", ok, no); err != nil {
		t.Errorf("a prepaid period next to a subscription: %v", err)
	}

	// The portal.
	url, err = h.s.Portal(ctx, user, "card", "https://site.example/billing")
	if err != nil || url != "https://pay.example/portal/cus_7" {
		t.Errorf("portal: %q %v", url, err)
	}
	if got := h.card.portals[0]; got.ReturnURL != "https://site.example/billing" || got.User != user {
		t.Errorf("portal input = %+v", got)
	}
	if _, err := h.s.Portal(ctx, user, "slip", "https://site.example/billing"); !errors.Is(err, ErrNoPortal) {
		t.Errorf("portal of a provider without one: %v", err)
	}
	if _, err := h.s.Portal(ctx, UserRef{ID: 99, Email: "new@example.com"}, "card", "https://site.example/billing"); !errors.Is(err, ErrNoCustomer) {
		t.Errorf("portal for an account that never paid: %v", err)
	}

	// The address receipts go to follows the account.
	h.apply(paidEvent("evt_2", "pi_1", "pro-30d", 1000))
	if len(h.paid) != 1 || h.paid[0].Email != "ana@example.com" || h.paid[0].UserID != 7 {
		t.Fatalf("receipt = %+v", h.paid)
	}
	if _, err := h.s.Portal(ctx, UserRef{ID: 7, Email: "new-ana@example.com"}, "card", "https://site.example/billing"); err != nil {
		t.Fatal(err)
	}
	h.apply(paidEvent("evt_3", "pi_2", "pro-30d", 1000))
	if h.paid[1].Email != "new-ana@example.com" {
		t.Errorf("receipt went to %q after the address changed", h.paid[1].Email)
	}
}

func TestGrantAndRevoke(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	if err := h.s.Grant(ctx, 7, "pro", time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !h.entitled(7, "pro") {
		t.Fatal("a grant did not entitle")
	}
	st, _ := h.s.Standings(ctx, 7)
	if len(st) != 1 || st[0].Plan.ID != "pro" || st[0].Source != FromGrant || !st[0].Expires.IsZero() {
		t.Errorf("standings = %+v", st)
	}
	// Granting again with an end replaces the first.
	until := h.clock().Add(7 * day)
	if err := h.s.Grant(ctx, 7, "pro", until); err != nil {
		t.Fatal(err)
	}
	if at, forever, _ := h.expiry(7, "pro"); forever || !at.Equal(until) {
		t.Errorf("grant ends %v (forever %v), want %v", at, forever, until)
	}
	h.advance(8 * day)
	if h.entitled(7, "pro") {
		t.Error("a grant outlived its end")
	}

	// Revoke ends a grant and leaves what was paid for.
	if err := h.s.Grant(ctx, 7, "pro", time.Time{}); err != nil {
		t.Fatal(err)
	}
	h.apply(paidEvent("evt_1", "pi_1", "pro-life", 19900))
	if err := h.s.Revoke(ctx, 7, "pro"); err != nil {
		t.Fatal(err)
	}
	if n := h.count(`select count(*) from keel.entitlements where user_id = 7 and source = 'grant'`); n != 0 {
		t.Error("the grant is still there after Revoke")
	}
	if !h.entitled(7, "pro") {
		t.Error("Revoke took away what was paid for")
	}
	if err := h.s.Grant(ctx, 7, "", time.Time{}); err == nil {
		t.Error("an empty name was granted")
	}
	if err := h.s.Grant(ctx, 0, "pro", time.Time{}); err == nil {
		t.Error("a grant to account 0 was accepted")
	}
}

func TestStandingsAndPaymentHistory(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	end := h.clock().Add(30 * day)
	if st, err := h.s.Standings(ctx, 7); err != nil || len(st) != 0 {
		t.Fatalf("standings before paying: %v %v", st, err)
	}
	h.apply(h.sub("evt_1", Active, end, func(e *SubscriptionChanged) { e.PriceRef = "price_t" }))
	for i := range 5 {
		h.advance(time.Minute)
		h.apply(PaymentSucceeded{
			EventInfo:  EventInfo{EventID: fmt.Sprintf("evt_p%d", i), EventType: "invoice.paid"},
			ProviderID: fmt.Sprintf("pi_%d", i), UserID: 7, PriceRef: "price_t", Amount: 2900, Currency: "usd", SubscriptionID: "sub_1",
		})
	}
	h.advance(time.Minute)
	h.apply(paidEvent("evt_2", "pi_pre", "pro-30d", 1000))

	st, err := h.s.Standings(ctx, 7)
	if err != nil || len(st) != 2 {
		t.Fatalf("standings: %+v %v", st, err)
	}
	// In catalog order: pro (prepaid), then team (subscription).
	if s := st[0]; s.Plan.ID != "pro" || s.Source != FromPayment || s.Price.ID != "pro-30d" || !s.Expires.Equal(h.clock().Add(30*day)) || s.Subscription != nil {
		t.Errorf("first standing = %+v", s)
	}
	if s := st[1]; s.Plan.ID != "team" || s.Source != FromSubscription || s.Price.ID != "team-monthly" || s.Subscription == nil || !s.Subscription.PeriodEnd.Equal(end) || !s.Expires.Equal(end.Add(3*day)) || s.Provider != "card" {
		t.Errorf("second standing = %+v", s)
	}

	page, total, err := h.s.Payments(ctx, 7, 4, 0)
	if err != nil || total != 6 || len(page) != 4 {
		t.Fatalf("first page: %d of %d (%v)", len(page), total, err)
	}
	if page[0].ProviderID != "pi_pre" || page[1].ProviderID != "pi_4" || page[0].Plan != "pro" || page[1].Plan != "team" || page[1].Status != Paid || !page[0].PaidAt.Equal(h.clock()) {
		t.Errorf("newest payments = %+v", page[:2])
	}
	rest, _, err := h.s.Payments(ctx, 7, 4, 4)
	if err != nil || len(rest) != 2 || rest[1].ProviderID != "pi_0" {
		t.Errorf("second page: %+v (%v)", rest, err)
	}
	if list, total, _ := h.s.Payments(ctx, 8, 10, 0); len(list) != 0 || total != 0 {
		t.Error("another account sees these payments")
	}

	since := h.clock().Add(-time.Minute)
	if p, err := h.s.PaidSince(ctx, 7, "pro-30d", since); err != nil || p == nil || p.ProviderID != "pi_pre" {
		t.Errorf("PaidSince: %+v %v", p, err)
	}
	if p, _ := h.s.PaidSince(ctx, 7, "pro-30d", h.clock().Add(time.Minute)); p != nil {
		t.Error("PaidSince found a payment from before the moment asked about")
	}
	if p, _ := h.s.PaidSince(ctx, 8, "pro-30d", since); p != nil {
		t.Error("PaidSince found another account's payment")
	}
}

func TestEventsNobodyCanBeFoundForAreIgnored(t *testing.T) {
	h := newHarness(t)
	end := h.clock().Add(30 * day)
	h.apply(
		// No account id and a customer nobody here created.
		h.sub("evt_1", Active, end, func(e *SubscriptionChanged) { e.UserID, e.CustomerID = 0, "cus_stranger" }),
		PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_2", EventType: "x"}, ProviderID: "pi_1", CustomerID: "cus_stranger", PriceID: "pro-life", Amount: 1, Currency: "usd"},
		// A price that is not in the catalog.
		h.sub("evt_3", Active, end, func(e *SubscriptionChanged) { e.PriceRef = "price_unknown" }),
	)
	if n := h.count(`select count(*) from keel.subscriptions`) + h.count(`select count(*) from keel.payments`) + h.count(`select count(*) from keel.entitlements`); n != 0 {
		t.Errorf("%d rows were written for events that belong to nobody", n)
	}

	// The customer is found through the record made at checkout.
	if _, err := h.s.Checkout(context.Background(), UserRef{ID: 7, Email: "ana@example.com"}, "pro-monthly", "card", "https://site.example/a", "https://site.example/b"); err != nil {
		t.Fatal(err)
	}
	h.apply(h.sub("evt_4", Active, end, func(e *SubscriptionChanged) { e.UserID, e.CustomerID = 0, "cus_7" }))
	if !h.entitled(7, "pro") {
		t.Error("an event that names only the customer was not matched to the account")
	}

	// A subscription that moves to a price the catalog does not know keeps
	// its plan, and still follows the provider's status.
	h.advance(time.Hour)
	h.apply(h.sub("evt_5", Ended, end, func(e *SubscriptionChanged) { e.PriceRef = "price_unknown" }))
	if h.entitled(7, "pro") {
		t.Error("a subscription on an unknown price did not end")
	}

	// A payment for a price the catalog does not know is still recorded.
	h.apply(PaymentSucceeded{EventInfo: EventInfo{EventID: "evt_6", EventType: "x"}, ProviderID: "pi_2", UserID: 7, PriceID: "gone", Amount: 500, Currency: "usd"})
	if n := h.count(`select count(*) from keel.payments where provider_id = 'pi_2' and status = 'paid' and plan = ''`); n != 1 {
		t.Error("a payment for an unknown price was not recorded")
	}
	if err := h.s.Apply(context.Background(), "card", PaymentSucceeded{ProviderID: "pi_3", UserID: 7}); err == nil {
		t.Error("an event without an id was accepted")
	}
}

func TestOldEventRecordsCanBePruned(t *testing.T) {
	h := newHarness(t)
	h.apply(paidEvent("evt_old", "pi_1", "pro-30d", 1000))
	h.advance(40 * day)
	h.apply(paidEvent("evt_new", "pi_2", "pro-30d", 1000))
	n, err := h.s.PruneEvents(context.Background(), 30*day)
	if err != nil || n != 1 {
		t.Fatalf("pruned %d (%v), want 1", n, err)
	}
	if left := h.count(`select count(*) from keel.payment_events where event_id = 'evt_new'`); left != 1 {
		t.Error("a recent event record was pruned")
	}
	// A pruned event that is delivered yet again still changes nothing,
	// because the payment itself is counted once.
	before := h.snapshot()
	h.apply(paidEvent("evt_old", "pi_1", "pro-30d", 1000))
	if after := h.snapshot(); after != before {
		t.Errorf("an event delivered again after its record was pruned changed something:\n%s", after)
	}
	if _, err := h.s.PruneEvents(context.Background(), time.Hour); err == nil {
		t.Error("pruning records younger than a week was allowed; providers retry for days")
	}
}

func TestHandleWebhook(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	req := func() *http.Request { return httptest.NewRequest("POST", "/webhooks/card", strings.NewReader("{}")) }

	h.card.events = []Event{paidEvent("evt_1", "pi_1", "pro-life", 19900)}
	if err := h.s.HandleWebhook(ctx, "card", req()); err != nil {
		t.Fatal(err)
	}
	if !h.entitled(7, "pro") {
		t.Error("the webhook's event was not applied")
	}
	if err := h.s.HandleWebhook(ctx, "nope", req()); !errors.Is(err, ErrUnknownProvider) {
		t.Errorf("unknown provider: %v", err)
	}
	h.card.events, h.card.parseErr = []Event{paidEvent("evt_2", "pi_2", "pro-30d", 1000)}, fmt.Errorf("%w: wrong signature", ErrInvalidWebhook)
	if err := h.s.HandleWebhook(ctx, "card", req()); !errors.Is(err, ErrInvalidWebhook) {
		t.Errorf("bad signature: %v", err)
	}
	if n := h.count(`select count(*) from keel.payments`); n != 1 {
		t.Error("a webhook that failed verification changed something")
	}
}

func TestTheCatalog(t *testing.T) {
	h := newHarness(t)
	if got := h.s.Providers(); len(got) != 2 || got[0] != "card" || got[1] != "slip" {
		t.Errorf("providers = %v", got)
	}
	if !h.s.HasPortal("card") || h.s.HasPortal("slip") || h.s.HasPortal("nope") {
		t.Error("HasPortal is wrong")
	}
	if got := h.s.Sellers("pro-monthly"); len(got) != 1 || got[0] != "card" {
		t.Errorf("sellers of the monthly price = %v", got)
	}
	if got := h.s.Sellers("pro-30d"); len(got) != 2 {
		t.Errorf("sellers of the prepaid price = %v", got)
	}
	if got := h.s.Sellers("nope"); len(got) != 0 {
		t.Errorf("sellers of nothing = %v", got)
	}
	plan, price, ok := h.s.Price("pro-yearly")
	if !ok || plan.ID != "pro" || price.Amount != 9000 || price.Kind() != Recurring {
		t.Errorf("Price = %+v %+v %v", plan, price, ok)
	}
	if p, ok := h.s.Plan("team"); !ok || p.Name != "Team" {
		t.Errorf("Plan = %+v %v", p, ok)
	}
	if len(h.s.Plans()) != 2 {
		t.Error("Plans")
	}
	for kind, p := range map[PriceKind]Price{Recurring: {Every: Year}, Prepaid: {Period: day}, OneTime: {}} {
		if p.Kind() != kind {
			t.Errorf("%+v is %s, want %s", p, p.Kind(), kind)
		}
	}

	// A price limited to some providers is sold by those only.
	limited := New(h.pool, slog.Default(), Options{
		Plans:     []Plan{{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "a-once", Amount: 100, Currency: "usd", Providers: []string{"slip"}}}}},
		Providers: []Provider{h.card, h.slip},
	})
	if got := limited.Sellers("a-once"); len(got) != 1 || got[0] != "slip" {
		t.Errorf("sellers of a limited price = %v", got)
	}

	bad := map[string][]Plan{
		"two plans with one id":      {{ID: "a", Name: "A", Grants: []string{"a"}}, {ID: "a", Name: "B", Grants: []string{"a"}}},
		"two prices with one id":     {{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "p", Currency: "usd"}, {ID: "p", Currency: "usd"}}}},
		"a plan that grants nothing": {{ID: "a", Name: "A"}},
		"both recurring and prepaid": {{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "p", Currency: "usd", Every: Month, Period: day}}}},
		"a bad currency":             {{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "p", Currency: "dollars"}}}},
		"a negative amount":          {{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "p", Currency: "usd", Amount: -1}}}},
		"an unknown interval":        {{ID: "a", Name: "A", Grants: []string{"a"}, Prices: []Price{{ID: "p", Currency: "usd", Every: "fortnight"}}}},
		"a plan without an id":       {{Name: "A", Grants: []string{"a"}}},
	}
	for name, plans := range bad {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("a catalog with %s was accepted", name)
				}
			}()
			New(h.pool, slog.Default(), Options{Plans: plans})
		}()
	}
}

func TestFormatMoney(t *testing.T) {
	for _, c := range []struct {
		amount   int64
		currency string
		want     string
	}{
		{900, "usd", "$9.00"},
		{9, "USD", "$0.09"},
		{0, "usd", "$0.00"},
		{123456789, "usd", "$1,234,567.89"},
		{-1050, "usd", "-$10.50"},
		{1999, "eur", "€19.99"},
		{500, "gbp", "£5.00"},
		{900, "jpy", "¥900"},
		{1234567, "krw", "1,234,567 KRW"},
		{1500, "chf", "15.00 CHF"},
		{12345, "kwd", "12.345 KWD"},
		{100000, "clp", "100,000 CLP"},
	} {
		if got := FormatMoney(c.amount, c.currency); got != c.want {
			t.Errorf("FormatMoney(%d, %q) = %q, want %q", c.amount, c.currency, got, c.want)
		}
	}
}
