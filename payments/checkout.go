package payments

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// Checkout starts a payment for a price with the named provider and returns
// the address on the provider's site where the customer pays. Nothing is
// granted here: access follows when the provider reports the payment.
//
// successURL and cancelURL are full addresses on the site, where the
// provider sends the customer afterwards. Build them from the site's own
// address, never from a request's Host header.
//
// The error is ErrUnknownPrice, ErrUnknownProvider or ErrCannotSell when the
// request makes no sense; ErrAlreadySubscribed when the account has a
// running subscription and asks for another; ErrAlreadyOwned when it
// already holds a one-time price's grants for good; ErrGone for a deleted
// account; and ErrProvider when the provider failed.
func (s *Service) Checkout(ctx context.Context, user UserRef, priceID, provider, successURL, cancelURL string) (string, error) {
	plan, price, ok := s.Price(priceID)
	if !ok {
		return "", ErrUnknownPrice
	}
	p, ok := s.byName[provider]
	if !ok {
		return "", ErrUnknownProvider
	}
	if !sells(p, price) {
		return "", ErrCannotSell
	}
	if user.ID <= 0 {
		return "", errors.New("payments: a checkout needs an account")
	}
	switch price.Kind() {
	case Recurring:
		sub, err := s.Subscription(ctx, user.ID)
		if err != nil {
			return "", err
		}
		if sub != nil {
			return "", ErrAlreadySubscribed
		}
	case OneTime:
		owned, err := s.holdsForGood(ctx, s.pool, user.ID, plan.Grants)
		if err != nil {
			return "", err
		}
		if owned {
			return "", ErrAlreadyOwned
		}
	}
	customerID, err := s.customer(ctx, p, user, true)
	if err != nil {
		return "", err
	}
	in := CheckoutInput{
		User: user, CustomerID: customerID, Plan: plan, Price: price,
		SuccessURL: successURL, CancelURL: cancelURL,
	}
	url, err := p.Checkout(ctx, in)
	if errors.Is(err, ErrCustomerGone) && customerID != "" {
		// The provider no longer has the customer. Forget it, make a new
		// one and try once more.
		if err := s.forgetCustomer(ctx, provider, user.ID, customerID); err != nil {
			return "", err
		}
		if in.CustomerID, err = s.customer(ctx, p, user, true); err != nil {
			return "", err
		}
		url, err = p.Checkout(ctx, in)
	}
	if err != nil {
		s.log.Error("the payment provider could not start a checkout", "provider", provider, "price", priceID, "error", err.Error())
		return "", ErrProvider
	}
	return url, nil
}

// Portal returns the address of the provider's page where the account
// manages its billing: payment method, invoices, changing or cancelling a
// subscription. returnURL is where that page's "back" link leads.
//
// The error is ErrUnknownProvider; ErrNoPortal for a provider without such
// a page; ErrNoCustomer when the account has never paid through the
// provider; and ErrProvider when the provider failed.
func (s *Service) Portal(ctx context.Context, user UserRef, provider, returnURL string) (string, error) {
	p, ok := s.byName[provider]
	if !ok {
		return "", ErrUnknownProvider
	}
	if !p.HasPortal() {
		return "", ErrNoPortal
	}
	customerID, err := s.customer(ctx, p, user, false)
	if err != nil {
		return "", err
	}
	url, err := p.Portal(ctx, PortalInput{User: user, CustomerID: customerID, ReturnURL: returnURL})
	if errors.Is(err, ErrNoPortal) {
		return "", ErrNoPortal
	}
	if errors.Is(err, ErrCustomerGone) {
		// The provider no longer has the customer, so there is nothing to
		// manage. The next checkout makes a new one.
		if err := s.forgetCustomer(ctx, provider, user.ID, customerID); err != nil {
			return "", err
		}
		return "", ErrNoCustomer
	}
	if err != nil {
		s.log.Error("the payment provider could not open its billing portal", "provider", provider, "error", err.Error())
		return "", ErrProvider
	}
	return url, nil
}

// customer returns the provider's id for the account. With create it makes
// the record the first time, under the account's lock, so that two
// checkouts started at the same moment end up with one customer. Without
// create, an account the provider has never seen gets ErrNoCustomer. It
// also notes the account's current address, which is where receipts go.
func (s *Service) customer(ctx context.Context, p Provider, user UserRef, create bool) (string, error) {
	creator, keepsCustomers := p.(CustomerCreator)
	var customerID string
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		customerID = ""
		if err := lockUser(ctx, tx, user.ID); err != nil {
			return err
		}
		var gone bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from keel.payment_owners_gone where user_id = $1)`, user.ID).Scan(&gone); err != nil {
			return err
		}
		if gone {
			return ErrGone
		}
		now := s.now()
		var stored *string
		err := tx.QueryRow(ctx, `
			update keel.payment_customers set email = $3, updated_at = $4
			where user_id = $1 and provider = $2
			returning provider_customer_id`, user.ID, p.Name(), user.Email, now).Scan(&stored)
		known := err == nil
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if stored != nil {
			customerID = *stored
			return nil
		}
		if !create {
			if keepsCustomers {
				return ErrNoCustomer
			}
			return nil
		}
		var id *string
		if keepsCustomers {
			// The lock is held while the provider answers. It happens once
			// per account and provider.
			made, err := creator.CreateCustomer(ctx, user)
			if err != nil || made == "" {
				reason := "it returned no id"
				if err != nil {
					reason = err.Error()
				}
				s.log.Error("the payment provider could not create a customer", "provider", p.Name(), "error", reason)
				return ErrProvider
			}
			id, customerID = &made, made
		}
		if known {
			_, err = tx.Exec(ctx, `
				update keel.payment_customers set provider_customer_id = $3
				where user_id = $1 and provider = $2`, user.ID, p.Name(), id)
		} else {
			_, err = tx.Exec(ctx, `
				insert into keel.payment_customers (user_id, provider, provider_customer_id, email, created_at, updated_at)
				values ($1, $2, $3, $4, $5, $5)`, user.ID, p.Name(), id, user.Email, now)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	return customerID, nil
}

// forgetCustomer drops the provider's id for an account's customer, after
// the provider said it no longer has it.
func (s *Service) forgetCustomer(ctx context.Context, provider string, userID int64, customerID string) error {
	s.log.Warn("the payment provider no longer has a customer record; it will be made again", "provider", provider)
	_, err := s.pool.Exec(ctx, `
		update keel.payment_customers set provider_customer_id = null, updated_at = $4
		where user_id = $1 and provider = $2 and provider_customer_id = $3`, userID, provider, customerID, s.now())
	return err
}

// Grant entitles an account to name by hand, without a payment: for staff,
// for a gift, to make good on a mistake. expires is when it ends; the zero
// time means never. Granting a name again replaces the earlier grant. It
// does not touch what the account has paid for.
func (s *Service) Grant(ctx context.Context, userID int64, name string, expires time.Time) error {
	if userID <= 0 {
		return errors.New("payments: a grant needs an account")
	}
	if name == "" {
		return errors.New("payments: a grant needs a name")
	}
	return pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := lockUser(ctx, tx, userID); err != nil {
			return err
		}
		var gone bool
		if err := tx.QueryRow(ctx, `select exists (select 1 from keel.payment_owners_gone where user_id = $1)`, userID).Scan(&gone); err != nil {
			return err
		}
		if gone {
			return ErrGone
		}
		_, err := tx.Exec(ctx, `
			insert into keel.entitlements (user_id, name, source, source_ref, expires_at, created_at, updated_at)
			values ($1, $2, 'grant', $3, $4, $5, $5)
			on conflict (user_id, name, source, source_ref) do update set
				expires_at = excluded.expires_at, reminded = '', updated_at = excluded.updated_at`,
			userID, name, grantRef, nullable(expires), s.now())
		return err
	})
}

// grantRef is the source reference of a grant made with Grant.
const grantRef = "manual"

// Revoke takes back what Grant gave: the account's grant of name ends at
// once. What the account paid for is not touched; that ends through its
// provider, by a refund or by cancelling the subscription.
func (s *Service) Revoke(ctx context.Context, userID int64, name string) error {
	_, err := s.pool.Exec(ctx, `delete from keel.entitlements where user_id = $1 and name = $2 and source = 'grant'`, userID, name)
	return err
}

// DeleteOwner removes what this package holds about an account that is being
// deleted. Pass it to auth.Service.OnDelete; it runs inside the transaction
// that deletes the account.
//
// First the charges are stopped at each provider the account has paid
// through. A provider that can delete its customer record is asked to: that
// ends every subscription of the customer, including any this package never
// heard of. Otherwise each subscription on record is cancelled. If a
// provider cannot be told, DeleteOwner returns an error and the account is
// not deleted. In the rare case that the account's deletion fails after
// this, the account stays and its subscriptions are already cancelled.
//
// Then the account's customer, subscription and entitlement rows are
// removed. Its payment rows stay, for the books, without the link to the
// account. The provider's ids of its customers are kept, and nothing else:
// events that arrive for the account afterwards are ignored, and a
// subscription that starts from a checkout it had left open is cancelled
// when the provider reports it. A one-time payment from such a checkout
// cannot be undone from here; it is logged as an error for someone to
// refund.
func (s *Service) DeleteOwner(ctx context.Context, tx pgx.Tx, userID int64) error {
	if err := lockUser(ctx, tx, userID); err != nil {
		return err
	}
	type record struct{ provider, id string }
	collect := func(query string) ([]record, error) {
		rows, err := tx.Query(ctx, query, userID)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(row pgx.CollectableRow) (record, error) {
			var r record
			return r, row.Scan(&r.provider, &r.id)
		})
	}
	customers, err := collect(`
		select provider, provider_customer_id from keel.payment_customers
		where user_id = $1 and provider_customer_id is not null
		order by provider`)
	if err != nil {
		return err
	}
	// Every subscription on record, whatever its state: one that was given
	// up on can still come back to life when an old invoice is paid.
	subs, err := collect(`select provider, provider_id from keel.subscriptions where user_id = $1 order by id`)
	if err != nil {
		return err
	}
	failed := fmt.Errorf("payments: the account's charges could not be stopped at its payment provider: %w", ErrProvider)
	removed := map[string]bool{}
	for _, c := range customers {
		deleter, ok := s.byName[c.provider].(CustomerDeleter)
		if !ok {
			continue
		}
		if err := deleter.DeleteCustomer(ctx, c.id); err != nil {
			s.log.Error("could not delete the customer record of an account that is being deleted", "provider", c.provider, "error", err.Error())
			return failed
		}
		removed[c.provider] = true
	}
	for _, sub := range subs {
		if removed[sub.provider] {
			continue
		}
		canceller, ok := s.byName[sub.provider].(SubscriptionCanceller)
		if !ok {
			// The provider is no longer registered, or cannot cancel. There
			// is nobody to tell; say so loudly and carry on.
			s.log.Error("a deleted account has a subscription that could not be cancelled: its provider is not registered or cannot cancel",
				"provider", sub.provider, "subscription", sub.id)
			continue
		}
		if err := canceller.CancelSubscription(ctx, sub.id); err != nil {
			s.log.Error("could not cancel the subscription of an account that is being deleted", "provider", sub.provider, "subscription", sub.id, "error", err.Error())
			return failed
		}
	}
	for _, q := range []string{
		`insert into keel.payment_owners_gone (user_id) values ($1) on conflict (user_id) do nothing`,
		`insert into keel.payment_customers_gone (provider, provider_customer_id)
			select provider, provider_customer_id from keel.payment_customers
			where user_id = $1 and provider_customer_id is not null
			on conflict (provider, provider_customer_id) do nothing`,
		`delete from keel.entitlements where user_id = $1`,
		`delete from keel.subscriptions where user_id = $1`,
		`delete from keel.payment_customers where user_id = $1`,
		`update keel.payments set user_id = null where user_id = $1`,
	} {
		if _, err := tx.Exec(ctx, q, userID); err != nil {
			return err
		}
	}
	return nil
}
