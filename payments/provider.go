package payments

import (
	"context"
	"net/http"
	"time"
)

// Provider is a payment service: it takes the money and tells the Service
// what happened. Package payments/stripe is one. A provider need not be able
// to renew, and need not have a billing portal: it says what it can do
// through Sells and HasPortal, and the screens offer only that.
type Provider interface {
	// Name identifies the provider in records, in form fields and in its
	// webhook address, /webhooks/<name>. Lower-case letters, digits, "-"
	// and "_".
	Name() string
	// Sells reports whether the provider can sell the price. A provider
	// that cannot charge again by itself answers false for recurring
	// prices.
	Sells(p Price) bool
	// HasPortal reports whether Portal works.
	HasPortal() bool
	// Checkout starts a payment and returns the address on the provider's
	// site where the customer pays.
	Checkout(ctx context.Context, in CheckoutInput) (redirectURL string, err error)
	// Portal returns the address of the page where the customer manages
	// their billing: payment method, invoices, cancelling. A provider
	// without one returns ErrNoPortal.
	Portal(ctx context.Context, in PortalInput) (redirectURL string, err error)
	// ParseWebhook checks that the request really comes from the provider,
	// and only then reads it and returns what it means as events. A request
	// that fails the check returns an error that wraps ErrInvalidWebhook.
	// It must cap how much of the body it reads.
	ParseWebhook(ctx context.Context, r *http.Request) ([]Event, error)
}

// CustomerCreator is implemented by a provider that keeps a record of each
// customer. The Service asks for one the first time an account pays and
// passes its id on every later call, so an account has one customer record
// at the provider however often it pays.
type CustomerCreator interface {
	// CreateCustomer creates the provider's record for the account and
	// returns its id there.
	CreateCustomer(ctx context.Context, user UserRef) (customerID string, err error)
}

// SubscriptionCanceller is implemented by a provider that renews
// subscriptions. The Service uses it to stop the charges when an account is
// deleted.
type SubscriptionCanceller interface {
	// CancelSubscription ends the subscription at once. Cancelling one that
	// has already ended is not an error.
	CancelSubscription(ctx context.Context, providerID string) error
}

// CustomerDeleter is implemented by a provider that can remove its record
// of a customer, ending everything the customer is still being charged for.
// When an account is deleted the Service prefers it to cancelling
// subscriptions one by one: it also stops what the Service never heard of.
type CustomerDeleter interface {
	// DeleteCustomer removes the customer and cancels its subscriptions.
	// Deleting one that is already gone is not an error.
	DeleteCustomer(ctx context.Context, customerID string) error
}

// CheckoutInput is what a provider needs to start a payment.
type CheckoutInput struct {
	// User is the account that pays.
	User UserRef
	// CustomerID is the provider's id for the account, or "" for a provider
	// that is not a CustomerCreator.
	CustomerID string
	// Plan and Price are what is being bought.
	Plan  Plan
	Price Price
	// SuccessURL is where the provider sends the customer after paying, and
	// CancelURL where it sends them if they give up. Both are full
	// addresses on the site.
	SuccessURL, CancelURL string
}

// PortalInput is what a provider needs to open its billing portal.
type PortalInput struct {
	// User is the account.
	User UserRef
	// CustomerID is the provider's id for the account, or "" for a provider
	// that is not a CustomerCreator.
	CustomerID string
	// ReturnURL is where the portal's "back" link leads.
	ReturnURL string
}

// Event is something a provider reports: one of SubscriptionChanged,
// PaymentSucceeded, PaymentFailed and PaymentRefunded.
//
// An event names its account in one of two ways. UserID is the account's id,
// when the provider carried it through the payment. CustomerID is the
// provider's id for the customer, which the Service matches to the account
// that checked out with it. A provider that has customer records should
// always give CustomerID: an event that carries one is believed only when
// that customer was created by this site, and for the account UserID names
// if it names one. A provider account can have customers that have nothing
// to do with this site, and can be shared with another site that has
// accounts with the same ids. An event that fails this, or names nobody, is
// recorded and otherwise ignored.
type Event interface {
	// Info returns the event's id and type.
	Info() EventInfo
}

// EventInfo is what every event carries. Embed it in nothing of your own:
// the four event types already do.
type EventInfo struct {
	// EventID is the provider's id for the event. A second delivery with
	// the same id is ignored. When a provider turns one webhook into
	// several events, each needs its own id, for example the webhook's id
	// with a suffix. Required.
	EventID string
	// EventType is the provider's own name for the event, kept for the
	// record.
	EventType string
}

// Info implements Event.
func (e EventInfo) Info() EventInfo { return e }

// SubscriptionStatus is the state of a subscription, in words every
// provider's states can be put into.
type SubscriptionStatus string

// The states of a subscription.
const (
	// Incomplete: the first payment has not been made. Grants nothing.
	Incomplete SubscriptionStatus = "incomplete"
	// Active: paid and running. A free trial counts as active.
	Active SubscriptionStatus = "active"
	// PastDue: a renewal payment failed and the provider is trying again.
	// Access lasts for the grace period.
	PastDue SubscriptionStatus = "past_due"
	// Ended: cancelled, or given up on after failed payments.
	Ended SubscriptionStatus = "ended"
)

// SubscriptionChanged reports the state of a subscription as the provider
// has it now. It describes the whole state, not a change to it, so applying
// it twice is harmless; and it carries the moment the state was read, so an
// older reading never replaces a newer one.
type SubscriptionChanged struct {
	EventInfo
	// ProviderID is the provider's id for the subscription. Required.
	ProviderID string
	// UserID and CustomerID name the account. See Event.
	UserID     int64
	CustomerID string
	// PriceRef is the provider's own id of the price the subscription is on
	// now. The catalog price is the one whose Refs holds it.
	PriceRef string
	// Status is the state.
	Status SubscriptionStatus
	// PeriodEnd is when the current period ends: the next renewal, or the
	// end if CancelAtPeriodEnd.
	PeriodEnd time.Time
	// PaidThrough is the moment up to which the subscription has been paid
	// for. It equals PeriodEnd except while a renewal payment is failing,
	// when it is the moment that renewal was due. Zero means PeriodEnd.
	// While the status is PastDue the Service only ever moves the end of
	// access earlier, never later, whatever PaidThrough says: a provider
	// that carries an unpaid subscription into yet another period does not
	// thereby earn it more grace.
	PaidThrough time.Time
	// CancelAtPeriodEnd is true when the subscription will not renew.
	CancelAtPeriodEnd bool
	// At is when this state was read from the provider. Zero means now.
	At time.Time
}

// PaymentSucceeded reports that money arrived: a one-time or prepaid
// purchase, or one period of a subscription.
type PaymentSucceeded struct {
	EventInfo
	// ProviderID is the provider's id for the payment. Later events about
	// the same payment, such as a refund, must use the same id. Required.
	ProviderID string
	// UserID and CustomerID name the account. See Event.
	UserID     int64
	CustomerID string
	// PriceID is the catalog id of the price, when the provider carried it
	// through the payment. PriceRef is the provider's own id of the price.
	// One of them is enough.
	PriceID  string
	PriceRef string
	// Amount is what was paid, in whole minor units, and Currency its ISO
	// code.
	Amount   int64
	Currency string
	// SubscriptionID is the provider's id of the subscription this payment
	// is a period of, or "" for a one-time or prepaid purchase. A payment
	// for a subscription grants nothing itself: the subscription does.
	SubscriptionID string
	// PaidAt is when it was paid. Zero means now.
	PaidAt time.Time
}

// PaymentFailed reports that a payment was attempted and did not go
// through. It is kept for the record; access changes only through
// SubscriptionChanged.
type PaymentFailed struct {
	EventInfo
	// ProviderID is the provider's id for the payment. Required.
	ProviderID string
	// UserID and CustomerID name the account. See Event.
	UserID     int64
	CustomerID string
	// PriceID and PriceRef name the price, as in PaymentSucceeded.
	PriceID  string
	PriceRef string
	// Amount and Currency are what was asked for.
	Amount   int64
	Currency string
	// SubscriptionID is the provider's id of the subscription the payment
	// was for, if any.
	SubscriptionID string
}

// PaymentRefunded reports that money was given back.
type PaymentRefunded struct {
	EventInfo
	// ProviderID is the provider's id for the payment that was refunded,
	// the same id its PaymentSucceeded carried. Required.
	ProviderID string
	// UserID and CustomerID name the account. See Event.
	UserID     int64
	CustomerID string
	// Amount is what was paid originally and Refunded how much of it has
	// been given back in all, in whole minor units.
	Amount   int64
	Refunded int64
	// Currency is the ISO code.
	Currency string
	// Full is true when the whole payment has been given back. Only then
	// does what the payment granted end.
	Full bool
	// RefundedAt is when it happened. Zero means now.
	RefundedAt time.Time
}
