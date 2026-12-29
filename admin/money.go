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

// moneyNumbers returns the dashboard's revenue numbers: what was paid in
// the last days, in the currency most payments are in, and how many
// subscriptions are running.
func (a *Admin) moneyNumbers(ctx context.Context, pay *payments.Service, days int) ([]Stat, []ChartData, error) {
	if pay == nil {
		return nil, nil, nil
	}
	var currency string
	if err := a.c.Pool.QueryRow(ctx, `
		select coalesce((select currency from keel.payments where status = 'paid' group by currency order by count(*) desc limit 1), '')`).Scan(&currency); err != nil {
		return nil, nil, err
	}
	var running int
	if err := a.c.Pool.QueryRow(ctx, `select count(*) from keel.subscriptions where status in ('active', 'past_due')`).Scan(&running); err != nil {
		return nil, nil, err
	}
	stats := []Stat{{Label: "Subscriptions running", Value: strconv.Itoa(running), Href: a.href("subscriptions") + "?status=active"}}
	if currency == "" {
		return append(stats, Stat{Label: "Revenue", Value: "0", Note: "last 30 days"}), nil, nil
	}
	// The amount actually kept: what was paid less what was refunded.
	points, total, err := a.daily(ctx, days, `
		select date_trunc('day', coalesce(paid_at, created_at) at time zone 'UTC')::date, sum(amount - refunded_amount)
		from keel.payments
		where status in ('paid', 'refunded') and coalesce(paid_at, created_at) >= $1 and currency = '`+safeCurrency(currency)+`'
		group by 1`)
	if err != nil {
		return nil, nil, err
	}
	format := func(v float64) string { return payments.FormatMoney(int64(v), currency) }
	stats = append(stats, Stat{Label: "Revenue", Value: format(total), Note: "last 30 days, after refunds", Href: a.href("payments") + "?status=paid"})
	return stats, []ChartData{{Title: "Revenue", Total: format(total), Note: "in the last 30 days, after refunds", Points: points, Format: format}}, nil
}

// safeCurrency returns a currency code only if it is three letters; it is
// read from the database and put into a query's text, so it is checked
// first.
func safeCurrency(c string) string {
	if len(c) != 3 {
		return "xxx"
	}
	for i := 0; i < 3; i++ {
		if c[i] < 'a' || c[i] > 'z' {
			return "xxx"
		}
	}
	return c
}
