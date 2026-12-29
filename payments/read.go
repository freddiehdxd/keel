package payments

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// Source says where an entitlement came from.
type Source string

// The sources of an entitlement.
const (
	// FromSubscription is a running subscription.
	FromSubscription Source = "subscription"
	// FromPayment is a one-time or prepaid payment.
	FromPayment Source = "payment"
	// FromGrant is a grant made by hand, with Grant.
	FromGrant Source = "grant"
)

// PaymentStatus is the state of a payment.
type PaymentStatus string

// The states of a payment.
const (
	// Pending: started and not yet paid.
	Pending PaymentStatus = "pending"
	// Paid: the money arrived.
	Paid PaymentStatus = "paid"
	// Failed: the attempt did not go through.
	Failed PaymentStatus = "failed"
	// Refunded: all of it was given back.
	Refunded PaymentStatus = "refunded"
	// Expired: it was never paid and no longer can be.
	Expired PaymentStatus = "expired"
)

// Entitlement is one thing an account may use, and until when.
type Entitlement struct {
	// Name is what is granted, such as "pro".
	Name string
	// Source is where it came from, and SourceRef the id of that source: a
	// provider's name and its id for the subscription or payment, joined by
	// a colon, or a word for a grant.
	Source    Source
	SourceRef string
	// Expires is when it ends. The zero time means never.
	Expires time.Time
}

// Subscription is a subscription as last read from its provider.
type Subscription struct {
	// UserID is the account.
	UserID int64
	// Provider is the provider's name and ProviderID its id for the
	// subscription.
	Provider, ProviderID string
	// Plan and Price are the catalog ids.
	Plan, Price string
	// Status is the state.
	Status SubscriptionStatus
	// PeriodEnd is when the current period ends: the next renewal, or the
	// end when CancelAtPeriodEnd.
	PeriodEnd time.Time
	// CancelAtPeriodEnd is true when it will not renew.
	CancelAtPeriodEnd bool
	// CreatedAt is when it was first seen.
	CreatedAt time.Time
}

// Payment is one movement of money.
type Payment struct {
	// ID is the row's id, for links.
	ID int64
	// UserID is the account, or 0 once the account has been deleted.
	UserID int64
	// Provider is the provider's name and ProviderID its id for the
	// payment.
	Provider, ProviderID string
	// Plan and Price are the catalog ids, or "" when the payment could not
	// be matched to the catalog.
	Plan, Price string
	// Amount is in whole minor units and Currency its ISO code.
	Amount   int64
	Currency string
	// Status is the state.
	Status PaymentStatus
	// Refunded is how much has been given back.
	Refunded int64
	// SubscriptionID is the provider's id of the subscription this payment
	// was a period of, if any.
	SubscriptionID string
	// PaidAt and RefundedAt are zero until those happen.
	PaidAt, RefundedAt time.Time
	// CreatedAt is when the payment was first recorded.
	CreatedAt time.Time
}

// Standing is a plan an account holds right now, and how.
type Standing struct {
	// Plan is the plan.
	Plan Plan
	// Price is the price it was last bought at. Zero for a grant.
	Price Price
	// Source says how the account holds it.
	Source Source
	// Provider is the provider it was paid through, or "" for a grant.
	Provider string
	// Subscription is set when Source is FromSubscription.
	Subscription *Subscription
	// Expires is when access ends if nothing more happens. The zero time
	// means never. For a subscription it is the end of the grace period,
	// not the renewal date: that is Subscription.PeriodEnd.
	Expires time.Time
	// Lapsed is true for a subscription that is still running at its
	// provider while its access has ended: a renewal payment has been
	// failing for longer than the grace period. The plan is listed so that
	// the account can be shown the way to pay; it is not entitled to it.
	Lapsed bool
}

// querier is what a pool and a transaction have in common.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Entitled reports whether the account may use name right now. This is the
// question the rest of a site asks.
func (s *Service) Entitled(ctx context.Context, userID int64, name string) (bool, error) {
	var ok bool
	err := s.pool.QueryRow(ctx, `
		select exists (
			select 1 from keel.entitlements
			where user_id = $1 and name = $2 and (expires_at is null or expires_at > $3)
		)`, userID, name, s.now()).Scan(&ok)
	return ok, err
}

// Entitlements returns everything the account may use right now. A name can
// appear more than once, from different sources.
func (s *Service) Entitlements(ctx context.Context, userID int64) ([]Entitlement, error) {
	rows, err := s.pool.Query(ctx, `
		select name, source, source_ref, expires_at from keel.entitlements
		where user_id = $1 and (expires_at is null or expires_at > $2)
		order by name, id`, userID, s.now())
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (Entitlement, error) {
		var e Entitlement
		var source string
		var expires *time.Time
		if err := row.Scan(&e.Name, &source, &e.SourceRef, &expires); err != nil {
			return e, err
		}
		e.Source = Source(source)
		if expires != nil {
			e.Expires = expires.UTC()
		}
		return e, nil
	})
}

const subscriptionColumns = `user_id, provider, provider_id, plan, price, status, current_period_end, cancel_at_period_end, created_at`

// scanSubscription reads one row of keel.subscriptions.
func scanSubscription(row pgx.Row) (Subscription, error) {
	var sub Subscription
	var status string
	var periodEnd *time.Time
	err := row.Scan(&sub.UserID, &sub.Provider, &sub.ProviderID, &sub.Plan, &sub.Price, &status, &periodEnd, &sub.CancelAtPeriodEnd, &sub.CreatedAt)
	if err != nil {
		return sub, err
	}
	sub.Status = SubscriptionStatus(status)
	sub.CreatedAt = sub.CreatedAt.UTC()
	if periodEnd != nil {
		sub.PeriodEnd = periodEnd.UTC()
	}
	return sub, nil
}

// Subscription returns the account's running subscription, or nil when it
// has none. A subscription whose renewal payment is failing still counts as
// running; one that has ended does not.
func (s *Service) Subscription(ctx context.Context, userID int64) (*Subscription, error) {
	sub, err := scanSubscription(s.pool.QueryRow(ctx, `
		select `+subscriptionColumns+` from keel.subscriptions
		where user_id = $1 and status in ('active', 'past_due')
		order by updated_at desc, id desc
		limit 1`, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

const paymentColumns = `id, user_id, provider, provider_id, plan, price, amount, currency, status, refunded_amount, subscription_ref, paid_at, refunded_at, created_at`

// scanPayment reads one row of keel.payments.
func scanPayment(row pgx.Row) (Payment, error) {
	var p Payment
	var userID *int64
	var status string
	var subscription *string
	var paidAt, refundedAt *time.Time
	err := row.Scan(&p.ID, &userID, &p.Provider, &p.ProviderID, &p.Plan, &p.Price, &p.Amount, &p.Currency, &status, &p.Refunded, &subscription, &paidAt, &refundedAt, &p.CreatedAt)
	if err != nil {
		return p, err
	}
	p.Status = PaymentStatus(status)
	p.CreatedAt = p.CreatedAt.UTC()
	if userID != nil {
		p.UserID = *userID
	}
	if subscription != nil {
		p.SubscriptionID = *subscription
	}
	if paidAt != nil {
		p.PaidAt = paidAt.UTC()
	}
	if refundedAt != nil {
		p.RefundedAt = refundedAt.UTC()
	}
	return p, nil
}

// Payments returns a page of the account's payments, newest first, and how
// many it has in all.
func (s *Service) Payments(ctx context.Context, userID int64, limit, offset int) ([]Payment, int, error) {
	if limit <= 0 {
		limit = 20
	}
	if offset < 0 {
		offset = 0
	}
	var total int
	if err := s.pool.QueryRow(ctx, `select count(*) from keel.payments where user_id = $1`, userID).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.pool.Query(ctx, `
		select `+paymentColumns+` from keel.payments
		where user_id = $1
		order by created_at desc, id desc
		limit $2 offset $3`, userID, limit, offset)
	if err != nil {
		return nil, 0, err
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Payment, error) { return scanPayment(row) })
	return list, total, err
}

// PaidSince returns the account's newest payment for the price that was
// paid at or after since, or nil when there is none yet. The page a
// customer returns to after a checkout uses it to wait for the provider's
// confirmation.
func (s *Service) PaidSince(ctx context.Context, userID int64, priceID string, since time.Time) (*Payment, error) {
	p, err := scanPayment(s.pool.QueryRow(ctx, `
		select `+paymentColumns+` from keel.payments
		where user_id = $1 and price = $2 and status = 'paid' and paid_at >= $3
		order by paid_at desc, id desc
		limit 1`, userID, priceID, since))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &p, nil
}

// later returns the later of two ends, where nil means never.
func later(a, b *time.Time) *time.Time {
	if a == nil || b == nil {
		return nil
	}
	if b.After(*a) {
		return b
	}
	return a
}

// Standings returns the plans the account holds right now, in the order of
// the catalog, each with how it is held: a subscription, a payment or a
// grant. A plan held in more than one way is listed once, by the first of
// those three. A running subscription is listed even when its access has
// lapsed; see Standing.Lapsed. The billing page is built from it.
func (s *Service) Standings(ctx context.Context, userID int64) ([]Standing, error) {
	rows, err := s.pool.Query(ctx, `
		select name, source, source_ref, expires_at from keel.entitlements
		where user_id = $1 and (expires_at is null or expires_at > $2)
		order by id`, userID, s.now())
	if err != nil {
		return nil, err
	}
	type held struct {
		name    string
		expires *time.Time
	}
	// What each subscription and payment grants, by its reference, and the
	// names granted by hand.
	bySub, byPayment := map[string][]held{}, map[string][]held{}
	granted := map[string]*time.Time{}
	var paymentRefs []string
	var name, source, ref string
	var expires *time.Time
	_, err = pgx.ForEachRow(rows, []any{&name, &source, &ref, &expires}, func() error {
		var end *time.Time
		if expires != nil {
			t := expires.UTC()
			end = &t
		}
		switch Source(source) {
		case FromSubscription:
			bySub[ref] = append(bySub[ref], held{name, end})
		case FromPayment:
			if _, seen := byPayment[ref]; !seen {
				paymentRefs = append(paymentRefs, ref)
			}
			byPayment[ref] = append(byPayment[ref], held{name, end})
		case FromGrant:
			if old, seen := granted[name]; seen {
				end = later(old, end)
			}
			granted[name] = end
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	standings := map[string]*Standing{}
	ends := map[string]*time.Time{}
	add := func(planID string, st Standing, end *time.Time) {
		if old, ok := standings[planID]; ok {
			// Held twice the same way, such as two prepaid periods: one
			// entry, lasting as long as the longer.
			if old.Source == st.Source {
				ends[planID] = later(ends[planID], end)
			}
			return
		}
		standings[planID] = &st
		ends[planID] = end
	}
	// The end of what a source grants: the latest among its names.
	endOf := func(list []held) *time.Time {
		end := list[0].expires
		for _, h := range list[1:] {
			end = later(end, h.expires)
		}
		return end
	}

	// Every running subscription, whether or not its access is still live.
	subRows, err := s.pool.Query(ctx, `
		select `+subscriptionColumns+` from keel.subscriptions
		where user_id = $1 and status in ('active', 'past_due')
		order by id`, userID)
	if err != nil {
		return nil, err
	}
	subs, err := pgx.CollectRows(subRows, func(row pgx.CollectableRow) (Subscription, error) { return scanSubscription(row) })
	if err != nil {
		return nil, err
	}
	lapsed := map[string]bool{}
	for i := range subs {
		sub := subs[i]
		plan, ok := s.Plan(sub.Plan)
		if !ok {
			continue
		}
		_, price, _ := s.Price(sub.Price)
		ref := sourceRef(sub.Provider, sub.ProviderID)
		var end *time.Time
		if live, ok := bySub[ref]; ok {
			end = endOf(live)
		} else {
			// Nothing live came from it: say when the access ended.
			var ended *time.Time
			err := s.pool.QueryRow(ctx, `
				select max(expires_at) from keel.entitlements
				where user_id = $1 and source = 'subscription' and source_ref = $2`, userID, ref).Scan(&ended)
			if err != nil {
				return nil, err
			}
			if ended != nil {
				t := ended.UTC()
				end = &t
			}
			lapsed[plan.ID] = true
		}
		add(plan.ID, Standing{Plan: plan, Price: price, Source: FromSubscription, Provider: sub.Provider, Subscription: &sub}, end)
	}
	if len(paymentRefs) > 0 {
		// Newest first, so the price shown is the one last paid.
		rows, err := s.pool.Query(ctx, `
			select provider, provider_id, plan, price from keel.payments
			where user_id = $1 and provider || ':' || provider_id = any($2)
			order by paid_at desc nulls last, id desc`, userID, paymentRefs)
		if err != nil {
			return nil, err
		}
		var provider, id, planID, priceID string
		_, err = pgx.ForEachRow(rows, []any{&provider, &id, &planID, &priceID}, func() error {
			plan, ok := s.Plan(planID)
			if !ok {
				return nil
			}
			_, price, _ := s.Price(priceID)
			add(plan.ID, Standing{Plan: plan, Price: price, Source: FromPayment, Provider: provider}, endOf(byPayment[sourceRef(provider, id)]))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	for _, plan := range s.plans {
		if _, ok := standings[plan.ID]; ok {
			continue
		}
		// A plan is held by grant when every name it grants was granted.
		// It lasts as long as the first of them to end.
		all := true
		var end *time.Time
		for i, name := range plan.Grants {
			e, ok := granted[name]
			if !ok {
				all = false
				break
			}
			if i == 0 || (e != nil && (end == nil || e.Before(*end))) {
				end = e
			}
		}
		if all {
			add(plan.ID, Standing{Plan: plan, Source: FromGrant}, end)
		}
	}

	var out []Standing
	for _, plan := range s.plans {
		if st, ok := standings[plan.ID]; ok {
			if end := ends[plan.ID]; end != nil {
				st.Expires = *end
			}
			st.Lapsed = st.Source == FromSubscription && lapsed[plan.ID]
			out = append(out, *st)
		}
	}
	return out, nil
}

// Portals returns the names of the providers whose billing portal holds
// something of the account's: those that have a portal and that the account
// has had a subscription with, running or ended. Invoices of an ended
// subscription are still there.
func (s *Service) Portals(ctx context.Context, userID int64) ([]string, error) {
	rows, err := s.pool.Query(ctx, `select distinct provider from keel.subscriptions where user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	had, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var names []string
	for _, p := range s.providers {
		if p.HasPortal() && slices.Contains(had, p.Name()) {
			names = append(names, p.Name())
		}
	}
	return names, nil
}

// holdsForGood reports whether the account already holds, without an end
// and through a payment, every name in names.
func (s *Service) holdsForGood(ctx context.Context, q querier, userID int64, names []string) (bool, error) {
	rows, err := q.Query(ctx, `
		select distinct name from keel.entitlements
		where user_id = $1 and source = 'payment' and expires_at is null and name = any($2)`, userID, names)
	if err != nil {
		return false, err
	}
	have, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return false, err
	}
	for _, name := range names {
		if !slices.Contains(have, name) {
			return false, nil
		}
	}
	return true, nil
}
