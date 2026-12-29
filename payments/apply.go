package payments

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// HandleWebhook passes a webhook request to the named provider, which
// verifies and reads it, and applies the events it holds. The error wraps
// ErrUnknownProvider when no such provider is registered, and
// ErrInvalidWebhook when the request failed the provider's check; answer
// those with 404 and 400. Any other error means the events could not be
// applied: answer 500, so that the provider delivers again later.
func (s *Service) HandleWebhook(ctx context.Context, provider string, r *http.Request) error {
	p, ok := s.byName[provider]
	if !ok {
		return ErrUnknownProvider
	}
	events, err := p.ParseWebhook(ctx, r)
	if err != nil {
		return err
	}
	return s.Apply(ctx, provider, events...)
}

// Apply applies events from the named provider, in order, each in its own
// transaction. The transaction first records the event's id; an event whose
// id is already recorded is skipped, so a provider may deliver as often as
// it likes. Applying is also safe to repeat under a new event id: a payment
// is counted once by the provider's id for it, and a subscription event
// describes a whole state.
//
// Apply returns at the first event that fails. The events before it stay
// applied, and a second delivery picks up where this one stopped.
func (s *Service) Apply(ctx context.Context, provider string, events ...Event) error {
	for _, ev := range events {
		if err := s.applyOne(ctx, provider, ev); err != nil {
			return err
		}
	}
	return nil
}

// applyOne applies one event in one transaction.
func (s *Service) applyOne(ctx context.Context, provider string, ev Event) error {
	if ev == nil {
		return errors.New("payments: a nil event")
	}
	info := ev.Info()
	if info.EventID == "" {
		return errors.New("payments: an event has no id")
	}
	var paid *Receipt
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		paid = nil
		now := s.now()
		tag, err := tx.Exec(ctx, `
			insert into keel.payment_events (provider, event_id, type, received_at)
			values ($1, $2, $3, $4)
			on conflict (provider, event_id) do nothing`, provider, info.EventID, info.EventType, now)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			// Delivered before. A delivery that is being applied right now
			// holds the row until it commits, so this one waited for it.
			return nil
		}
		switch e := ev.(type) {
		case SubscriptionChanged:
			return s.applySubscription(ctx, tx, provider, e, now)
		case *SubscriptionChanged:
			return s.applySubscription(ctx, tx, provider, *e, now)
		case PaymentSucceeded:
			paid, err = s.applyPaid(ctx, tx, provider, e, now)
			return err
		case *PaymentSucceeded:
			paid, err = s.applyPaid(ctx, tx, provider, *e, now)
			return err
		case PaymentFailed:
			return s.applyFailed(ctx, tx, provider, e, now)
		case *PaymentFailed:
			return s.applyFailed(ctx, tx, provider, *e, now)
		case PaymentRefunded:
			return s.applyRefunded(ctx, tx, provider, e, now)
		case *PaymentRefunded:
			return s.applyRefunded(ctx, tx, provider, *e, now)
		}
		return errors.New("payments: an event of a type this package does not know")
	})
	if err != nil {
		return err
	}
	if paid != nil {
		s.mu.RLock()
		hooks := s.onPaid
		s.mu.RUnlock()
		for _, fn := range hooks {
			fn(ctx, *paid)
		}
	}
	return nil
}

// lockUser makes every change to one account's rows wait its turn until the
// transaction ends. Without it two payments applied at the same moment
// would both extend a prepaid period from the same end.
func lockUser(ctx context.Context, tx pgx.Tx, userID int64) error {
	_, err := tx.Exec(ctx, `select pg_advisory_xact_lock(hashtextextended($1, 0))`, "keel.payments.user:"+strconv.FormatInt(userID, 10))
	return err
}

// account works out which account an event is for, takes that account's
// lock, and returns its id. It returns 0 when the event is not for an
// account of this site, or for one that has been deleted: such an event is
// ignored. goneCustomer is true when the event names the customer record of
// a deleted account.
//
// An event that names a customer is believed only if this site created that
// customer, and only for the account it was created for. The account id an
// event carries is not enough by itself: a provider account can be shared
// by two sites that each have an account 7.
func (s *Service) account(ctx context.Context, tx pgx.Tx, provider string, userID int64, customerID string) (id int64, goneCustomer bool, err error) {
	if customerID != "" {
		var owner int64
		err := tx.QueryRow(ctx, `
			select user_id from keel.payment_customers
			where provider = $1 and provider_customer_id = $2`, provider, customerID).Scan(&owner)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
			var gone bool
			err := tx.QueryRow(ctx, `
				select exists (select 1 from keel.payment_customers_gone where provider = $1 and provider_customer_id = $2)`,
				provider, customerID).Scan(&gone)
			return 0, gone, err
		case err != nil:
			return 0, false, err
		case userID != 0 && userID != owner:
			return 0, false, nil
		}
		userID = owner
	}
	if userID <= 0 {
		return 0, false, nil
	}
	if err := lockUser(ctx, tx, userID); err != nil {
		return 0, false, err
	}
	var gone bool
	if err := tx.QueryRow(ctx, `select exists (select 1 from keel.payment_owners_gone where user_id = $1)`, userID).Scan(&gone); err != nil {
		return 0, false, err
	}
	if gone {
		return 0, false, nil
	}
	return userID, false, nil
}

// ignored notes an event that belongs to nobody here.
func (s *Service) ignored(provider string, info EventInfo) {
	s.log.Info("payment event ignored: it names no account of this site", "provider", provider, "type", info.EventType, "event", info.EventID)
}

// sourceRef is how an entitlement names the subscription or payment it came
// from: the provider and the provider's id.
func sourceRef(provider, providerID string) string { return provider + ":" + providerID }

// splitRef undoes sourceRef.
func splitRef(ref string) (provider, providerID string) {
	provider, providerID, _ = strings.Cut(ref, ":")
	return provider, providerID
}

// stamp puts a time in the form the database keeps: UTC, to the
// microsecond. fallback is used when t is zero.
func stamp(t, fallback time.Time) time.Time {
	if t.IsZero() {
		return fallback
	}
	return t.UTC().Truncate(time.Microsecond)
}

// nullable returns nil for the zero time.
func nullable(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	u := t.UTC().Truncate(time.Microsecond)
	return &u
}

// validStatus reports whether st is one of the four states.
func validStatus(st SubscriptionStatus) bool {
	return st == Incomplete || st == Active || st == PastDue || st == Ended
}

// applySubscription stores the state of a subscription and makes the
// entitlements follow it.
func (s *Service) applySubscription(ctx context.Context, tx pgx.Tx, provider string, e SubscriptionChanged, now time.Time) error {
	if e.ProviderID == "" {
		return errors.New("payments: a subscription event has no subscription id")
	}
	if !validStatus(e.Status) {
		return errors.New("payments: a subscription event has an unknown status")
	}
	userID, goneCustomer, err := s.account(ctx, tx, provider, e.UserID, e.CustomerID)
	if err != nil {
		return err
	}
	if goneCustomer && e.Status != Ended {
		// A subscription of a deleted account, started from a checkout it
		// had left open. Nothing here would ever cancel it, so it is
		// cancelled now, before the event counts as applied: if the
		// provider cannot be told, the next delivery tries again.
		if canceller, ok := s.byName[provider].(SubscriptionCanceller); ok {
			if err := canceller.CancelSubscription(ctx, e.ProviderID); err != nil {
				s.log.Error("could not cancel a subscription that started for a deleted account", "provider", provider, "subscription", e.ProviderID, "error", err.Error())
				return fmt.Errorf("payments: a subscription of a deleted account could not be cancelled: %w", ErrProvider)
			}
			s.log.Warn("cancelled a subscription that started for a deleted account", "provider", provider, "subscription", e.ProviderID)
		} else {
			s.log.Error("a subscription started for a deleted account and its provider cannot cancel it; cancel it by hand", "provider", provider, "subscription", e.ProviderID)
		}
		return nil
	}
	if userID == 0 {
		s.ignored(provider, e.EventInfo)
		return nil
	}
	at := stamp(e.At, now)
	periodEnd := nullable(e.PeriodEnd)

	var owner int64
	var planID string
	if plan, price, known := s.priceByRef(provider, e.PriceRef); known {
		err = tx.QueryRow(ctx, `
			insert into keel.subscriptions
				(user_id, provider, provider_id, plan, price, status, current_period_end, cancel_at_period_end, synced_at, created_at, updated_at)
			values ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $10)
			on conflict (provider, provider_id) do update set
				plan = excluded.plan, price = excluded.price, status = excluded.status,
				current_period_end = excluded.current_period_end,
				cancel_at_period_end = excluded.cancel_at_period_end,
				synced_at = excluded.synced_at, updated_at = excluded.updated_at
			where keel.subscriptions.synced_at <= excluded.synced_at
			returning user_id, plan`,
			userID, provider, e.ProviderID, plan.ID, price.ID, string(e.Status), periodEnd, e.CancelAtPeriodEnd, at, now).Scan(&owner, &planID)
	} else {
		// The provider has the subscription on a price the catalog does not
		// list. Keep the plan it was on, and follow the provider's status.
		err = tx.QueryRow(ctx, `
			update keel.subscriptions
			set status = $3, current_period_end = $4, cancel_at_period_end = $5, synced_at = $6, updated_at = $7
			where provider = $1 and provider_id = $2 and synced_at <= $6
			returning user_id, plan`,
			provider, e.ProviderID, string(e.Status), periodEnd, e.CancelAtPeriodEnd, at, now).Scan(&owner, &planID)
		s.log.Error("a subscription is on a price that is not in the catalog; add the provider's price id to a Price's Refs",
			"provider", provider, "subscription", e.ProviderID)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		// An older reading than the one stored, or a subscription that
		// cannot be matched to the catalog at all.
		return nil
	}
	if err != nil {
		return err
	}

	// While the subscription is live its plan's names are granted up to the
	// end of what was paid for plus the grace. Every other entitlement that
	// came from this subscription ends now.
	names := []string{}
	if e.Status == Active || e.Status == PastDue {
		if plan, ok := s.Plan(planID); ok {
			names = plan.Grants
		}
		paidThrough := e.PaidThrough
		if paidThrough.IsZero() {
			paidThrough = e.PeriodEnd
		}
		expires := stamp(paidThrough, now).Add(s.grace)
		if e.CancelAtPeriodEnd && e.Status == Active && !e.PeriodEnd.IsZero() {
			// It will not renew, so there is no failed renewal to wait for.
			expires = stamp(e.PeriodEnd, now)
		}
		// While a payment is failing the end only ever moves earlier. A
		// provider can carry an unpaid subscription into its next period,
		// and that must not hand out another stretch of grace.
		onlyEarlier := e.Status == PastDue
		for _, name := range names {
			_, err := tx.Exec(ctx, `
				insert into keel.entitlements as held (user_id, name, source, source_ref, expires_at, created_at, updated_at)
				values ($1, $2, 'subscription', $3, $4, $5, $5)
				on conflict (user_id, name, source, source_ref) do update set
					expires_at = excluded.expires_at,
					reminded = '',
					updated_at = excluded.updated_at
				where held.expires_at is distinct from excluded.expires_at
					and (not $6 or held.expires_at is null or excluded.expires_at < held.expires_at)`,
				owner, name, sourceRef(provider, e.ProviderID), expires, now, onlyEarlier)
			if err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec(ctx, `
		update keel.entitlements set expires_at = $4, updated_at = $4
		where user_id = $1 and source = 'subscription' and source_ref = $2
			and not (name = any($3)) and (expires_at is null or expires_at > $4)`,
		owner, sourceRef(provider, e.ProviderID), names, now)
	return err
}

// match finds the catalog price an event is about.
func (s *Service) match(provider, priceID, priceRef string) (Plan, Price, bool) {
	if plan, price, ok := s.Price(priceID); ok {
		return plan, price, true
	}
	return s.priceByRef(provider, priceRef)
}

// matchPayment finds the catalog price a payment is for. A payment for a
// subscription that names no price takes the subscription's.
func (s *Service) matchPayment(ctx context.Context, tx pgx.Tx, provider, priceID, priceRef, subscriptionID string) (Plan, Price, bool, error) {
	if plan, price, ok := s.match(provider, priceID, priceRef); ok {
		return plan, price, true, nil
	}
	if subscriptionID == "" {
		return Plan{}, Price{}, false, nil
	}
	var stored string
	err := tx.QueryRow(ctx, `select price from keel.subscriptions where provider = $1 and provider_id = $2`, provider, subscriptionID).Scan(&stored)
	if errors.Is(err, pgx.ErrNoRows) {
		return Plan{}, Price{}, false, nil
	}
	if err != nil {
		return Plan{}, Price{}, false, err
	}
	plan, price, ok := s.Price(stored)
	return plan, price, ok, nil
}

// nullText returns nil for the empty string.
func nullText(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// applyPaid records a payment as paid, once, and grants what a one-time or
// prepaid price pays for. It returns the receipt to hand to OnPaid, or nil
// when the payment had been counted before.
func (s *Service) applyPaid(ctx context.Context, tx pgx.Tx, provider string, e PaymentSucceeded, now time.Time) (*Receipt, error) {
	if e.ProviderID == "" {
		return nil, errors.New("payments: a payment event has no payment id")
	}
	userID, goneCustomer, err := s.account(ctx, tx, provider, e.UserID, e.CustomerID)
	if err != nil {
		return nil, err
	}
	if goneCustomer {
		// Money arrived from a deleted account, through a checkout it had
		// left open. There is nobody to give anything to; someone has to
		// give the money back.
		s.log.Error("a payment arrived for a deleted account; refund it at the provider", "provider", provider, "payment", e.ProviderID)
		return nil, nil
	}
	if userID == 0 {
		s.ignored(provider, e.EventInfo)
		return nil, nil
	}
	plan, price, known, err := s.matchPayment(ctx, tx, provider, e.PriceID, e.PriceRef, e.SubscriptionID)
	if err != nil {
		return nil, err
	}
	paidAt := stamp(e.PaidAt, now)
	currency := strings.ToLower(e.Currency)

	// Only the first report that the payment is paid gets a row back.
	var id int64
	err = tx.QueryRow(ctx, `
		insert into keel.payments
			(user_id, provider, provider_id, plan, price, amount, currency, status, subscription_ref, paid_at, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, $7, 'paid', $8, $9, $10, $10)
		on conflict (provider, provider_id) do update set
			status = 'paid', paid_at = excluded.paid_at, amount = excluded.amount, currency = excluded.currency,
			plan = case when excluded.plan <> '' then excluded.plan else keel.payments.plan end,
			price = case when excluded.price <> '' then excluded.price else keel.payments.price end,
			subscription_ref = coalesce(excluded.subscription_ref, keel.payments.subscription_ref),
			updated_at = excluded.updated_at
		where keel.payments.status in ('pending', 'failed')
		returning id`,
		userID, provider, e.ProviderID, plan.ID, price.ID, e.Amount, currency, nullText(e.SubscriptionID), paidAt, now).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		// Counted before, or refunded before this report arrived. A refund
		// that came first could not know what the payment was for; fill
		// that in for the books and grant nothing.
		if known {
			_, err = tx.Exec(ctx, `
				update keel.payments
				set plan = $3, price = $4, paid_at = coalesce(paid_at, $5),
					subscription_ref = coalesce(subscription_ref, $6), updated_at = $7
				where provider = $1 and provider_id = $2 and status = 'refunded' and plan = ''`,
				provider, e.ProviderID, plan.ID, price.ID, paidAt, nullText(e.SubscriptionID), now)
			return nil, err
		}
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	switch {
	case !known:
		s.log.Error("a payment arrived for a price that is not in the catalog; it was recorded and nothing was granted",
			"provider", provider, "payment", e.ProviderID)
	case e.SubscriptionID != "":
		// One period of a subscription. The subscription's own state
		// grants the access.
	case price.Kind() == Recurring:
		s.log.Error("a payment for a recurring price arrived without its subscription; it was recorded and nothing was granted",
			"provider", provider, "payment", e.ProviderID)
	default:
		if err := s.grantPaid(ctx, tx, userID, plan, price, sourceRef(provider, e.ProviderID), now); err != nil {
			return nil, err
		}
	}

	payment, err := scanPayment(tx.QueryRow(ctx, `select `+paymentColumns+` from keel.payments where id = $1`, id))
	if err != nil {
		return nil, err
	}
	paid := &Receipt{UserID: userID, Payment: payment}
	if known {
		paid.Plan, paid.Price = plan, price
	}
	err = tx.QueryRow(ctx, `
		select email from keel.payment_customers
		where user_id = $1 and email <> ''
		order by (provider = $2) desc, updated_at desc
		limit 1`, userID, provider).Scan(&paid.Email)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return nil, err
	}
	return paid, nil
}

// grantPaid gives an account what a one-time or prepaid payment pays for. A
// prepaid period starts where the account's current paid period ends, or
// now if it has none, so paying early loses nothing.
func (s *Service) grantPaid(ctx context.Context, tx pgx.Tx, userID int64, plan Plan, price Price, ref string, now time.Time) error {
	for _, name := range plan.Grants {
		var expires *time.Time
		if price.Kind() == Prepaid {
			var latest *time.Time
			err := tx.QueryRow(ctx, `
				select max(expires_at) from keel.entitlements
				where user_id = $1 and name = $2 and source = 'payment' and expires_at > $3`, userID, name, now).Scan(&latest)
			if err != nil {
				return err
			}
			from := now
			if latest != nil && latest.After(now) {
				from = latest.UTC()
			}
			end := from.Add(price.Period)
			expires = &end
		}
		_, err := tx.Exec(ctx, `
			insert into keel.entitlements (user_id, name, source, source_ref, expires_at, created_at, updated_at)
			values ($1, $2, 'payment', $3, $4, $5, $5)
			on conflict (user_id, name, source, source_ref) do nothing`, userID, name, ref, expires, now)
		if err != nil {
			return err
		}
	}
	return nil
}

// applyFailed records a payment that did not go through. It never changes a
// payment that is already paid or refunded: a failure report can arrive
// after the success of a later attempt.
func (s *Service) applyFailed(ctx context.Context, tx pgx.Tx, provider string, e PaymentFailed, now time.Time) error {
	if e.ProviderID == "" {
		return errors.New("payments: a payment event has no payment id")
	}
	userID, _, err := s.account(ctx, tx, provider, e.UserID, e.CustomerID)
	if err != nil {
		return err
	}
	if userID == 0 {
		s.ignored(provider, e.EventInfo)
		return nil
	}
	plan, price, _, err := s.matchPayment(ctx, tx, provider, e.PriceID, e.PriceRef, e.SubscriptionID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `
		insert into keel.payments
			(user_id, provider, provider_id, plan, price, amount, currency, status, subscription_ref, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $6, $7, 'failed', $8, $9, $9)
		on conflict (provider, provider_id) do update set status = 'failed', updated_at = excluded.updated_at
		where keel.payments.status = 'pending'`,
		userID, provider, e.ProviderID, plan.ID, price.ID, e.Amount, strings.ToLower(e.Currency), nullText(e.SubscriptionID), now)
	return err
}

// applyRefunded records money given back. A full refund ends what the
// payment granted.
func (s *Service) applyRefunded(ctx context.Context, tx pgx.Tx, provider string, e PaymentRefunded, now time.Time) error {
	if e.ProviderID == "" {
		return errors.New("payments: a refund event has no payment id")
	}
	userID, _, err := s.account(ctx, tx, provider, e.UserID, e.CustomerID)
	if err != nil {
		return err
	}
	at := stamp(e.RefundedAt, now)

	var id int64
	var owner *int64
	var status string
	if userID == 0 {
		// The event does not say whose payment it is. The payment's own row
		// does; take that account's lock before touching anything of its.
		err = tx.QueryRow(ctx, `select user_id from keel.payments where provider = $1 and provider_id = $2`, provider, e.ProviderID).Scan(&owner)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if owner != nil {
			if err := lockUser(ctx, tx, *owner); err != nil {
				return err
			}
		}
	}
	err = tx.QueryRow(ctx, `
		select id, user_id, status from keel.payments
		where provider = $1 and provider_id = $2
		for update`, provider, e.ProviderID).Scan(&id, &owner, &status)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
		// The refund is here before the payment, or the payment has nothing
		// to do with this site. When the event itself says which account
		// paid, and all of it came back, leave a row saying so: the
		// payment's own report, when it arrives, then grants nothing. A
		// known customer is not enough: it can have been charged for
		// something this site never sold.
		if userID == 0 || e.UserID == 0 || !e.Full {
			s.ignored(provider, e.EventInfo)
			return nil
		}
		_, err = tx.Exec(ctx, `
			insert into keel.payments
				(user_id, provider, provider_id, amount, currency, status, refunded_amount, refunded_at, created_at, updated_at)
			values ($1, $2, $3, $4, $5, 'refunded', $6, $7, $8, $8)
			on conflict (provider, provider_id) do nothing`,
			userID, provider, e.ProviderID, e.Amount, strings.ToLower(e.Currency), e.Refunded, at, now)
		return err
	case err != nil:
		return err
	}

	_, err = tx.Exec(ctx, `
		update keel.payments set
			refunded_amount = greatest(refunded_amount, $2),
			status = case when $3 then 'refunded' else status end,
			refunded_at = case when $3 then coalesce(refunded_at, $4) else refunded_at end,
			updated_at = $5
		where id = $1 and (refunded_amount < $2 or ($3 and status <> 'refunded'))`,
		id, e.Refunded, e.Full, at, now)
	if err != nil || !e.Full || status == string(Refunded) || owner == nil {
		return err
	}
	// Marked as already reminded: someone who was refunded is not then sent
	// a "your access has ended, renew" email.
	_, err = tx.Exec(ctx, `
		update keel.entitlements set expires_at = $3, updated_at = $3, reminded = 'ended'
		where user_id = $1 and source = 'payment' and source_ref = $2 and (expires_at is null or expires_at > $3)`,
		*owner, sourceRef(provider, e.ProviderID), now)
	return err
}

// minEventAge is the youngest an event record may be when it is pruned.
// Providers send an event again for days when it is not answered.
const minEventAge = 7 * 24 * time.Hour

// PruneEvents removes the records of events applied longer ago than
// olderThan, and returns how many. The records exist to recognise a second
// delivery of an event, and providers stop sending after a few days, so old
// ones are of no use; run this now and then, for example daily with thirty
// days. olderThan must be at least a week. An event that somehow arrives
// after its record is gone is still harmless: a payment is counted once by
// its own id.
func (s *Service) PruneEvents(ctx context.Context, olderThan time.Duration) (int64, error) {
	if olderThan < minEventAge {
		return 0, errors.New("payments: event records younger than a week must be kept; providers send an event again for days")
	}
	tag, err := s.pool.Exec(ctx, `delete from keel.payment_events where received_at < $1`, s.now().Add(-olderThan))
	return tag.RowsAffected(), err
}
