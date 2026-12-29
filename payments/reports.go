package payments

import "github.com/freddiehdxd/keel/internal/reports"

// PaymentReports supplies the optional admin reports. Keeping their queries
// here leaves the panel usable on its own, including without our schema.
func (s *Service) PaymentReports() *reports.Set {
	if s == nil {
		return nil
	}
	return &reports.Set{
		Sections:   []reports.Section{paymentsList(), subscriptions()},
		CountLabel: "Subscriptions running", CountLink: "subscriptions",
		CountSQL: `select count(*) from keel.subscriptions where status in ('active','past_due')`,
		// Never sum across currencies. Report the one with the most paid orders.
		CurrencySQL: `select coalesce((select currency from keel.payments
        where status='paid' group by currency order by count(*) desc,currency limit 1),'')`,
		SeriesSQL: `select (coalesce(paid_at,created_at) at time zone 'UTC')::date, sum(amount-refunded_amount)::bigint
        from keel.payments where status in ('paid','refunded') and coalesce(paid_at,created_at) >= $1
        and currency=$2 group by 1`,
		SeriesLabel: "Revenue", SeriesNote: "after refunds", SeriesLink: "payments?status=paid",
		Format: FormatMoney,
	}
}

func paymentsList() reports.Section {
	columns := []reports.Column{
		{Key: "at", Label: "When", Kind: "time", Sort: true},
		{Key: "account", Label: "Account"},
		{Key: "amount", Label: "Amount (minor units)", Sort: true},
		{Key: "currency", Label: "Currency"},
		{Key: "status", Label: "Status", Kind: "badge", Badges: map[string]string{
			"paid": "success", "failed": "danger", "refunded": "warning", "pending": "notice"}},
		{Key: "plan", Label: "Plan"},
		{Key: "provider", Label: "Paid through"},
		{Key: "reference", Label: "Provider's reference", Kind: "code"},
	}
	return reports.Section{
		From: "keel.payments p left join keel.users u on u.id = p.user_id",
		ID:   "p.id",
		Expressions: map[string]string{
			"at": reports.TimeExpr("coalesce(p.paid_at, p.created_at)"), "account": "coalesce(u.email, '')",
			"amount": "p.amount::text", "currency": "upper(p.currency)", "status": "p.status",
			"plan": "p.plan", "price": "p.price", "provider": "p.provider", "reference": "p.provider_id",
			"refunded": "p.refunded_amount::text",
		},
		Search:  []string{"u.email", "p.provider_id", "p.plan"},
		Filters: map[string]string{"status": "p.status", "provider": "p.provider"},
		Sorts:   map[string]string{"at": "coalesce(p.paid_at, p.created_at)", "amount": "p.amount"},

		Slug: "payments", Title: "Payments",
		Intro: "Every payment received, from every provider. Amounts are in the currency's smallest unit (cents). Refunds are made at the provider; they show here when the provider reports them.",

		Columns: columns,
		Statuses: []reports.Option{
			{Value: "paid", Label: "Paid"}, {Value: "pending", Label: "Pending"}, {Value: "failed", Label: "Failed"},
			{Value: "refunded", Label: "Refunded"}, {Value: "expired", Label: "Expired"}},
		Order: "at",

		RecordTitle: "reference", Details: append(columns[:len(columns)-1:len(columns)-1],
			reports.Column{Key: "price", Label: "Price"}, reports.Column{Key: "refunded", Label: "Refunded (minor units)"}),
		Empty: "No payments yet.",
	}
}

func subscriptions() reports.Section {
	columns := []reports.Column{
		{Key: "account", Label: "Account"},
		{Key: "plan", Label: "Plan"},
		{Key: "price", Label: "Price"},
		{Key: "status", Label: "Status", Kind: "badge", Badges: map[string]string{
			"active": "success", "past_due": "warning", "ended": "neutral", "incomplete": "notice"}},
		{Key: "renews", Label: "Period ends", Kind: "time", Sort: true},
		{Key: "ending", Label: "Set to cancel", Kind: "badge", Badges: map[string]string{"yes": "warning", "no": "neutral"}},
		{Key: "started", Label: "Started", Kind: "time", Sort: true},
	}
	return reports.Section{
		From: "keel.subscriptions s left join keel.users u on u.id = s.user_id",
		ID:   "s.id",
		Expressions: map[string]string{
			"account": "coalesce(u.email, '')", "plan": "s.plan", "price": "s.price", "status": "s.status",
			"renews":   reports.TimeExpr("s.current_period_end"),
			"ending":   "case when s.cancel_at_period_end then 'yes' else 'no' end",
			"provider": "s.provider", "reference": "s.provider_id", "started": reports.TimeExpr("s.created_at"),
		},
		Search:  []string{"u.email", "s.provider_id", "s.plan"},
		Filters: map[string]string{"status": "s.status"},
		Sorts:   map[string]string{"renews": "s.current_period_end", "started": "s.created_at"},

		Slug: "subscriptions", Title: "Subscriptions",
		Intro: "Every subscription, as last read from its provider. Changes are made at the provider or by the customer in the billing portal.",

		Columns: columns,
		Statuses: []reports.Option{
			{Value: "active", Label: "Active"}, {Value: "past_due", Label: "Payment failing"},
			{Value: "incomplete", Label: "Not started"}, {Value: "ended", Label: "Ended"}},
		Order: "started",

		RecordTitle: "account", Details: append(columns[1:len(columns):len(columns)], reports.Column{Key: "provider", Label: "Provider"}, reports.Column{Key: "reference", Label: "Provider's reference", Kind: "code"}),
		Empty: "No subscriptions yet.",
	}
}
