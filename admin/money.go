package admin

import (
	"context"
	"strconv"

	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// addMoney adds the payments and subscriptions sections when the site
// sells something.
func (a *Admin) addMoney(pay *payments.Service) {
	if pay == nil {
		return
	}
	a.Add(a.paymentsList())
	a.Add(a.subscriptions())
}

// paymentsList is every payment the site has received, across providers.
func (a *Admin) paymentsList() Resource {
	t := Table{
		From: "keel.payments p left join keel.users u on u.id = p.user_id",
		ID:   "p.id",
		Columns: map[string]string{
			"at": TimeExpr("coalesce(p.paid_at, p.created_at)"), "account": "coalesce(u.email, '')",
			"amount": "p.amount::text", "currency": "upper(p.currency)", "status": "p.status",
			"plan": "p.plan", "price": "p.price", "provider": "p.provider", "reference": "p.provider_id",
			"refunded": "p.refunded_amount::text",
		},
		Search:  []string{"u.email", "p.provider_id", "p.plan"},
		Filters: map[string]string{"status": "p.status", "provider": "p.provider"},
		Sorts:   map[string]string{"at": "coalesce(p.paid_at, p.created_at)", "amount": "p.amount"},
	}
	columns := []Column{
		{Key: "at", Label: "When", Kind: CellTime, Sort: true},
		{Key: "account", Label: "Account"},
		{Key: "amount", Label: "Amount (minor units)", Sort: true},
		{Key: "currency", Label: "Currency"},
		{Key: "status", Label: "Status", Kind: CellBadge, Badges: map[string]ui.BadgeKind{
			"paid": ui.BadgeSuccess, "failed": ui.BadgeDanger, "refunded": ui.BadgeWarning, "pending": ui.BadgeNotice}},
		{Key: "plan", Label: "Plan"},
		{Key: "provider", Label: "Paid through"},
		{Key: "reference", Label: "Provider's reference", Kind: CellCode},
	}
	return Resource{
		Slug: "payments", Title: "Payments", Group: GroupMoney,
		Intro:      "Every payment received, from every provider. Amounts are in the currency's smallest unit (cents). Refunds are made at the provider; they show here when the provider reports them.",
		Searchable: true,
		Columns:    columns,
		Filters: []Filter{{Key: "status", Label: "Status", Options: []ui.Option{
			{Value: "paid", Label: "Paid"}, {Value: "pending", Label: "Pending"}, {Value: "failed", Label: "Failed"},
			{Value: "refunded", Label: "Refunded"}, {Value: "expired", Label: "Expired"}}}},
		DefaultSort: ui.Sort{Key: "at", Desc: true},
		List:        SQL(a.c.Pool, t),
		Get: SQLRecord(a.c.Pool, t, "reference", append(columns[:len(columns)-1:len(columns)-1],
			Column{Key: "price", Label: "Price"}, Column{Key: "refunded", Label: "Refunded (minor units)"})...),
		Empty: "No payments yet.",
	}
}

// subscriptions is every subscription, as last read from its provider.
func (a *Admin) subscriptions() Resource {
	t := Table{
		From: "keel.subscriptions s left join keel.users u on u.id = s.user_id",
		ID:   "s.id",
		Columns: map[string]string{
			"account": "coalesce(u.email, '')", "plan": "s.plan", "price": "s.price", "status": "s.status",
			"renews":   TimeExpr("s.current_period_end"),
			"ending":   "case when s.cancel_at_period_end then 'yes' else 'no' end",
			"provider": "s.provider", "reference": "s.provider_id", "started": TimeExpr("s.created_at"),
		},
		Search:  []string{"u.email", "s.provider_id", "s.plan"},
		Filters: map[string]string{"status": "s.status"},
		Sorts:   map[string]string{"renews": "s.current_period_end", "started": "s.created_at"},
	}
	columns := []Column{
		{Key: "account", Label: "Account"},
		{Key: "plan", Label: "Plan"},
		{Key: "price", Label: "Price"},
		{Key: "status", Label: "Status", Kind: CellBadge, Badges: map[string]ui.BadgeKind{
			"active": ui.BadgeSuccess, "past_due": ui.BadgeWarning, "ended": ui.BadgeNeutral, "incomplete": ui.BadgeNotice}},
		{Key: "renews", Label: "Period ends", Kind: CellTime, Sort: true},
		{Key: "ending", Label: "Set to cancel", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"yes": ui.BadgeWarning, "no": ui.BadgeNeutral}},
		{Key: "started", Label: "Started", Kind: CellTime, Sort: true},
	}
	return Resource{
		Slug: "subscriptions", Title: "Subscriptions", Group: GroupMoney,
		Intro:      "Every subscription, as last read from its provider. Changes are made at the provider or by the customer in the billing portal.",
		Searchable: true,
		Columns:    columns,
		Filters: []Filter{{Key: "status", Label: "Status", Options: []ui.Option{
			{Value: "active", Label: "Active"}, {Value: "past_due", Label: "Payment failing"},
			{Value: "incomplete", Label: "Not started"}, {Value: "ended", Label: "Ended"}}}},
		DefaultSort: ui.Sort{Key: "started", Desc: true},
		List:        SQL(a.c.Pool, t),
		Get:         SQLRecord(a.c.Pool, t, "account", append(columns[1:len(columns):len(columns)], Column{Key: "provider", Label: "Provider"}, Column{Key: "reference", Label: "Provider's reference", Kind: CellCode})...),
		Empty:       "No subscriptions yet.",
	}
}

// Report the currency with the most paid orders. Never sum across currencies.
func (a *Admin) moneyNumbers(ctx context.Context, d *DashboardReport) error {
	var running int
	if err := a.c.Pool.QueryRow(ctx, `select count(*) from keel.subscriptions where status in ('active','past_due')`).Scan(&running); err != nil {
		return err
	}
	d.Subscriptions = Stat{Label: "Subscriptions running", Value: strconv.Itoa(running), Href: a.href("subscriptions")}
	if err := a.c.Pool.QueryRow(ctx, `select coalesce((select currency from keel.payments
        where status='paid' group by currency order by count(*) desc,currency limit 1),'')`).Scan(&d.Currency); err != nil {
		return err
	}
	if d.Currency == "" {
		d.Revenue = make([]int64, 2*d.Days)
		return nil
	}
	var err error
	d.Revenue, err = a.daily(ctx, d, `select (coalesce(paid_at,created_at) at time zone 'UTC')::date, sum(amount-refunded_amount)::bigint
        from keel.payments where status in ('paid','refunded') and coalesce(paid_at,created_at) >= $1
        and currency=$2 group by 1`, d.Currency)
	return err
}
