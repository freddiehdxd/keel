// Package payments keeps the record of who has paid for what, and answers
// the one question the rest of a site asks: may this account use X.
//
//	ok, err := pay.Entitled(ctx, user.ID, "pro")
//
// A site writes its catalog of plans and prices in code, registers one or
// more payment providers, and mounts the screens of package paymentsweb.
// A provider (package payments/stripe is one) turns its own webhooks into
// the neutral events of this package; the Service applies them. Each event
// is applied once, in one transaction, and applying the same facts again
// under another event id changes nothing.
//
// Entitlements are the single answer. A running subscription holds one that
// lasts to the end of the paid period plus a few days' grace. A prepaid
// price holds one for its period, and buying again adds to it. A one-time
// price holds one for good. A refund ends what its payment granted.
//
// The package contains no HTML and knows no provider by name.
package payments

import (
	"context"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the tables this package owns. List
// it among the sources a site passes to db.Migrate.
var Migrations = db.Source{Name: "keel/payments", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// DefaultGrace is how long access lasts after the end of a subscription's
// paid period: what a failed renewal gets before access ends.
const DefaultGrace = 3 * 24 * time.Hour

// Errors the Service returns. None of them repeats a provider's or the
// database's own message.
var (
	// ErrUnknownPrice means the catalog has no price with that id.
	ErrUnknownPrice = errors.New("payments: there is no such price")
	// ErrUnknownProvider means no provider with that name is registered.
	ErrUnknownProvider = errors.New("payments: there is no such payment provider")
	// ErrCannotSell means the provider cannot sell that price: a provider
	// that cannot renew asked for a recurring price, or a price limited to
	// other providers.
	ErrCannotSell = errors.New("payments: that provider cannot sell that price")
	// ErrAlreadySubscribed means the account has a running subscription. It
	// changes or cancels that one in the provider's billing portal instead
	// of starting a second.
	ErrAlreadySubscribed = errors.New("payments: the account already has a subscription")
	// ErrAlreadyOwned means the account already holds, for good, everything
	// the one-time price grants.
	ErrAlreadyOwned = errors.New("payments: the account already owns this")
	// ErrNoPortal means the provider has no page where a customer manages
	// their billing.
	ErrNoPortal = errors.New("payments: that provider has no billing portal")
	// ErrNoCustomer means the account has never paid through the provider,
	// so there is nothing for it to manage there.
	ErrNoCustomer = errors.New("payments: the account has nothing to manage with that provider")
	// ErrInvalidWebhook means a webhook could not be verified or read. A
	// provider wraps it; the handler answers 400.
	ErrInvalidWebhook = errors.New("payments: the webhook could not be verified")
	// ErrCustomerGone is what a provider returns from Checkout or Portal
	// when it no longer has the customer record it was given, for example
	// because someone deleted it in the provider's dashboard. The Service
	// forgets the record and, for a checkout, makes a new one.
	ErrCustomerGone = errors.New("payments: the provider no longer has that customer")
	// ErrGone means the account has been deleted.
	ErrGone = errors.New("payments: the account has been deleted")
	// ErrProvider means the provider could not be reached or refused the
	// request. The details are in the log, never in the error.
	ErrProvider = errors.New("payments: the payment provider could not complete the request")
)

// Interval is how often a recurring price is charged.
type Interval string

// The intervals a recurring price can have.
const (
	// Month charges every month.
	Month Interval = "month"
	// Year charges every year.
	Year Interval = "year"
)

// PriceKind says how a price is paid for.
type PriceKind string

// The three kinds of price.
const (
	// Recurring is a subscription: charged every interval until cancelled.
	Recurring PriceKind = "recurring"
	// Prepaid pays once for a fixed period. Paying again adds a period.
	Prepaid PriceKind = "prepaid"
	// OneTime pays once and lasts for good.
	OneTime PriceKind = "one_time"
)

// Price is one way to pay for a plan. It is exactly one of: recurring (Every
// is set), prepaid (Period is set), or one-time for good (neither).
type Price struct {
	// ID identifies the price in the site's code, forms and records, for
	// example "pro-monthly". Lower-case letters, digits, "-" and "_".
	// Never reuse the id of a price that was sold for something else.
	ID string
	// Amount is the price in whole minor units: cents for dollars, yen for
	// yen.
	Amount int64
	// Currency is the ISO code, such as "usd".
	Currency string
	// Every makes the price a subscription charged at this interval.
	Every Interval
	// Period makes the price prepaid: one payment grants this much time.
	Period time.Duration
	// Refs holds each provider's own id for this price, by provider name.
	// A recurring price needs one for the provider that sells it.
	Refs map[string]string
	// Providers limits which providers may sell the price, by name. Empty
	// means every provider that can.
	Providers []string
}

// Kind returns how the price is paid for.
func (p Price) Kind() PriceKind {
	switch {
	case p.Every != "":
		return Recurring
	case p.Period > 0:
		return Prepaid
	}
	return OneTime
}

// Plan is something a site sells: what it is called, what it grants and the
// prices it can be bought at.
type Plan struct {
	// ID identifies the plan, for example "pro".
	ID string
	// Name is shown to visitors.
	Name string
	// Description is one sentence about the plan.
	Description string
	// Features are the lines of the plan's feature list.
	Features []string
	// Grants are the entitlement names a paying account holds, the names a
	// site passes to Entitled. Usually one, the plan's own id.
	Grants []string
	// Prices are the ways to pay for the plan. A plan with none is free and
	// only shown.
	Prices []Price
}

// UserRef is the account a payment is for.
type UserRef struct {
	// ID is the account's id.
	ID int64
	// Email is the account's address. Receipts go to it.
	Email string
}

// Options are the settings of a Service.
type Options struct {
	// Plans is the catalog.
	Plans []Plan
	// Providers are the payment providers, in the order their buttons are
	// shown.
	Providers []Provider
	// Grace is how long access lasts after the end of a subscription's paid
	// period. Default DefaultGrace, three days.
	Grace time.Duration
	// Now replaces the clock in tests.
	Now func() time.Time
	// OnPaid runs once for each payment, after it has been recorded as
	// paid. See Service.OnPaid.
	OnPaid func(ctx context.Context, r Receipt)
}

// Receipt describes a payment that has just been recorded as paid.
type Receipt struct {
	// UserID is the account that paid.
	UserID int64
	// Email is the account's address as last seen at a checkout, or "" when
	// it is not known.
	Email string
	// Payment is the payment.
	Payment Payment
	// Plan and Price are what was paid for. Both are zero when the payment
	// could not be matched to the catalog.
	Plan  Plan
	Price Price
}

// catalogPrice is a price with the plan it belongs to.
type catalogPrice struct {
	plan  int
	price Price
}

// Service applies payment events and answers what accounts are entitled to.
// Create one with New and share it.
type Service struct {
	pool  *pgxpool.Pool
	log   *slog.Logger
	grace time.Duration
	clock func() time.Time

	plans     []Plan
	prices    map[string]catalogPrice
	providers []Provider
	byName    map[string]Provider

	mu     sync.RWMutex
	onPaid []func(ctx context.Context, r Receipt)
}

var idPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

var currencyPattern = regexp.MustCompile(`^[a-z]{3}$`)

// New returns a Service. pool must have had Migrations applied. It panics
// when the catalog or the providers are not usable, because that is a
// mistake in the site's code: two things with one id, a price that is both
// recurring and prepaid, a plan that grants nothing.
func New(pool *pgxpool.Pool, log *slog.Logger, o Options) *Service {
	if log == nil {
		log = slog.Default()
	}
	s := &Service{
		pool: pool, log: log, grace: o.Grace, clock: o.Now,
		plans:  slices.Clone(o.Plans),
		prices: map[string]catalogPrice{},
		byName: map[string]Provider{},
	}
	if s.grace <= 0 {
		s.grace = DefaultGrace
	}
	if s.clock == nil {
		s.clock = time.Now
	}
	if o.OnPaid != nil {
		s.onPaid = append(s.onPaid, o.OnPaid)
	}
	plans := map[string]bool{}
	for i, plan := range s.plans {
		if !idPattern.MatchString(plan.ID) {
			panic(fmt.Sprintf("payments: plan %d has the id %q; use lower-case letters, digits, - and _", i, plan.ID))
		}
		if plans[plan.ID] {
			panic("payments: two plans have the id " + plan.ID)
		}
		plans[plan.ID] = true
		if len(plan.Grants) == 0 {
			panic("payments: plan " + plan.ID + " grants nothing; set Grants")
		}
		for _, name := range plan.Grants {
			if name == "" {
				panic("payments: plan " + plan.ID + " grants an empty name")
			}
		}
		for _, price := range plan.Prices {
			if !idPattern.MatchString(price.ID) {
				panic(fmt.Sprintf("payments: a price of plan %s has the id %q; use lower-case letters, digits, - and _", plan.ID, price.ID))
			}
			if _, dup := s.prices[price.ID]; dup {
				panic("payments: two prices have the id " + price.ID)
			}
			if price.Every != "" && price.Period != 0 {
				panic("payments: price " + price.ID + " sets both Every and Period; a price is recurring or prepaid, not both")
			}
			if price.Every != "" && price.Every != Month && price.Every != Year {
				panic("payments: price " + price.ID + " has an interval that is not Month or Year")
			}
			if price.Period < 0 {
				panic("payments: price " + price.ID + " has a negative Period")
			}
			if price.Amount < 0 {
				panic("payments: price " + price.ID + " has a negative Amount")
			}
			if !currencyPattern.MatchString(price.Currency) {
				panic("payments: price " + price.ID + " needs a three-letter currency code in lower case, such as usd")
			}
			s.prices[price.ID] = catalogPrice{plan: i, price: price}
		}
	}
	for _, p := range o.Providers {
		name := p.Name()
		if !idPattern.MatchString(name) {
			panic(fmt.Sprintf("payments: a provider is named %q; use lower-case letters, digits, - and _", name))
		}
		if _, dup := s.byName[name]; dup {
			panic("payments: two providers are named " + name)
		}
		s.byName[name] = p
		s.providers = append(s.providers, p)
	}
	return s
}

// now returns the current time, in UTC and at the precision Postgres keeps.
func (s *Service) now() time.Time { return s.clock().UTC().Truncate(time.Microsecond) }

// OnPaid registers a function that runs once for each payment, after it has
// been recorded as paid: the place to send a receipt. It runs after the
// transaction has committed, in the request that delivered the provider's
// event, so it must return quickly. If the server stops between the two the
// function is not called for that payment.
func (s *Service) OnPaid(fn func(ctx context.Context, r Receipt)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.onPaid = append(s.onPaid, fn)
}

// Plans returns the catalog, in the order the site wrote it.
func (s *Service) Plans() []Plan { return slices.Clone(s.plans) }

// Plan returns the plan with the id.
func (s *Service) Plan(id string) (Plan, bool) {
	for _, p := range s.plans {
		if p.ID == id {
			return p, true
		}
	}
	return Plan{}, false
}

// Price returns the price with the id and the plan it belongs to.
func (s *Service) Price(id string) (Plan, Price, bool) {
	cp, ok := s.prices[id]
	if !ok {
		return Plan{}, Price{}, false
	}
	return s.plans[cp.plan], cp.price, true
}

// priceByRef returns the price a provider knows under ref.
func (s *Service) priceByRef(provider, ref string) (Plan, Price, bool) {
	if ref == "" {
		return Plan{}, Price{}, false
	}
	for _, plan := range s.plans {
		for _, price := range plan.Prices {
			if price.Refs[provider] == ref {
				return plan, price, true
			}
		}
	}
	return Plan{}, Price{}, false
}

// Providers returns the names of the registered providers, in order.
func (s *Service) Providers() []string {
	names := make([]string, len(s.providers))
	for i, p := range s.providers {
		names[i] = p.Name()
	}
	return names
}

// HasPortal reports whether the provider has a page where a customer
// manages their billing.
func (s *Service) HasPortal(provider string) bool {
	p, ok := s.byName[provider]
	return ok && p.HasPortal()
}

// sells reports whether p may sell price.
func sells(p Provider, price Price) bool {
	if len(price.Providers) > 0 && !slices.Contains(price.Providers, p.Name()) {
		return false
	}
	return p.Sells(price)
}

// Sellers returns the names of the providers that can sell the price, in
// order. The pricing and billing screens show one button for each.
func (s *Service) Sellers(priceID string) []string {
	cp, ok := s.prices[priceID]
	if !ok {
		return nil
	}
	var names []string
	for _, p := range s.providers {
		if sells(p, cp.price) {
			names = append(names, p.Name())
		}
	}
	return names
}
