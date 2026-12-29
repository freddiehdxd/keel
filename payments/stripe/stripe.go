// Package stripe sells a site's prices through Stripe. It is a
// payments.Provider: card payments on Stripe's own checkout page,
// subscriptions that Stripe renews, and Stripe's billing portal for
// changing a card or cancelling.
//
// Card details never touch the site. The customer pays on Stripe's page and
// Stripe tells the site what happened through a signed webhook at
// /webhooks/stripe.
//
// Stripe is the truth. A webhook only says that something changed and names
// the object; the provider then reads that object from Stripe and reports
// what it finds. Events can arrive late, twice or out of order without
// harm, and the shape of the event's own snapshot, which depends on the API
// version of the webhook endpoint, does not matter.
//
// In Stripe, point a webhook endpoint at /webhooks/stripe and send it these
// events: checkout.session.completed,
// checkout.session.async_payment_succeeded,
// checkout.session.async_payment_failed, customer.subscription.created,
// customer.subscription.updated, customer.subscription.deleted,
// invoice.paid, invoice.payment_failed, charge.refunded and
// charge.dispute.funds_withdrawn.
//
// Two sites must not share one Stripe account and mode unless they are
// meant to: every endpoint of an account receives every event. The Service
// believes an event only when it names a customer the site created itself,
// so one site's payments never reach another's accounts, but each site will
// still see, and ignore, the other's events.
package stripe

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/stripe/stripe-go/v87"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/payments"
)

// Name is the provider's name: the key of a Price's Refs, the value of the
// "provider" form field and the last part of the webhook address.
const Name = "stripe"

// The metadata keys that tie Stripe's objects to the site's.
const (
	metaUser  = "keel_user"
	metaPrice = "keel_price"
)

// Config holds the Stripe settings.
type Config struct {
	// SecretKey is the API key, "sk_test_..." or "sk_live_...". A
	// restricted key ("rk_...") works too.
	SecretKey config.Secret
	// WebhookSecret is the signing secret of the webhook endpoint,
	// "whsec_...". Each endpoint has its own.
	WebhookSecret config.Secret
	// URL replaces the address of Stripe's API. Tests point it at
	// stripefake; leave it empty otherwise.
	URL string
	// HTTPClient makes the API calls. Nil means a client with a 30 second
	// limit.
	HTTPClient *http.Client

	// retries, when set, replaces the SDK's two retries. Tests set it to
	// zero so a simulated outage does not make them wait.
	retries *int64
}

// LoadConfig reads STRIPE_SECRET_KEY and STRIPE_WEBHOOK_SECRET. It returns
// nil when the key is not set, which leaves Stripe off: a site without
// Stripe sets nothing. With the key set, the webhook secret is required,
// and a key that must not be used in this mode is reported as a problem.
func LoadConfig(l *config.Loader) *Config {
	key := l.Secret("STRIPE_SECRET_KEY", config.Optional())
	if key == "" {
		return nil
	}
	cfg := &Config{SecretKey: key, WebhookSecret: l.Secret("STRIPE_WEBHOOK_SECRET")}
	if _, err := checkKey(key.Reveal(), l.Env(), devmode.Compiled); err != nil {
		l.Problem("STRIPE_SECRET_KEY " + err.Error())
	}
	return cfg
}

// checkKey decides whether a secret key may be used in this mode. A live
// key moves real money, so it is refused everywhere but in a production
// build running as production. A test key in production works, and is
// almost certainly a mistake, so it asks for a warning. The error text
// never includes the key.
func checkKey(key string, env config.Env, devBuild bool) (warn bool, err error) {
	live := strings.HasPrefix(key, "sk_live_") || strings.HasPrefix(key, "rk_live_")
	test := strings.HasPrefix(key, "sk_test_") || strings.HasPrefix(key, "rk_test_")
	switch {
	case strings.HasPrefix(key, "pk_"):
		return false, errors.New("is a publishable key; use the secret key, which starts with sk_")
	case !live && !test:
		return false, errors.New("does not look like a Stripe secret key; it starts with sk_test_ or sk_live_")
	case live && (devBuild || env != config.Production):
		return false, errors.New("is a live key, which is refused outside production; use the test key, which starts with sk_test_")
	}
	return test && env == config.Production, nil
}

// Provider is the Stripe payment provider. Create one with New and pass it
// to payments.New.
type Provider struct {
	client *sdk.Client
	secret string
	log    *slog.Logger
	// now is the clock, replaced in tests.
	now func() time.Time
}

var (
	_ payments.Provider              = (*Provider)(nil)
	_ payments.CustomerCreator       = (*Provider)(nil)
	_ payments.SubscriptionCanceller = (*Provider)(nil)
	_ payments.CustomerDeleter       = (*Provider)(nil)
)

// New returns the provider. It has its own Stripe client; nothing is kept in
// package-level state. env is the mode the site runs in: a live key is
// refused unless this is a production build running as production, and a
// test key in production is logged as a warning.
func New(cfg *Config, env config.Env, log *slog.Logger) (*Provider, error) {
	if cfg == nil {
		return nil, errors.New("stripe: no configuration; LoadConfig returns nil when STRIPE_SECRET_KEY is not set")
	}
	if log == nil {
		log = slog.Default()
	}
	warn, err := checkKey(cfg.SecretKey.Reveal(), env, devmode.Compiled)
	if err != nil {
		return nil, errors.New("stripe: the secret key " + err.Error())
	}
	if warn {
		log.Warn("stripe: this is production but the Stripe key is a test key; no real money will move")
	}
	if cfg.WebhookSecret == "" {
		return nil, errors.New("stripe: the webhook signing secret is not set (STRIPE_WEBHOOK_SECRET)")
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 30 * time.Second}
	}
	backend := &sdk.BackendConfig{
		HTTPClient:        httpClient,
		LeveledLogger:     sdkLog{log},
		MaxNetworkRetries: cfg.retries,
	}
	if cfg.URL != "" {
		backend.URL = sdk.String(cfg.URL)
	}
	return &Provider{
		client: sdk.NewClient(cfg.SecretKey.Reveal(), sdk.WithBackends(sdk.NewBackendsWithConfig(backend))),
		secret: cfg.WebhookSecret.Reveal(),
		log:    log,
		now:    time.Now,
	}, nil
}

// sdkLog sends the SDK's warnings and errors to the site's log and drops
// its chatter.
type sdkLog struct{ log *slog.Logger }

// Debugf drops the SDK's debug output.
func (l sdkLog) Debugf(string, ...any) {}

// Infof drops the SDK's progress output.
func (l sdkLog) Infof(string, ...any) {}

// Warnf passes a warning from the SDK on.
func (l sdkLog) Warnf(format string, v ...any) {
	l.log.Warn("stripe: " + fmt.Sprintf(format, v...))
}

// Errorf passes on a failed call. It is logged as a warning here: the code
// that made the call decides whether it is an error, and logs that.
func (l sdkLog) Errorf(format string, v ...any) {
	l.log.Warn("stripe: " + fmt.Sprintf(format, v...))
}

// Name implements payments.Provider.
func (p *Provider) Name() string { return Name }

// Sells implements payments.Provider. Stripe sells every kind of price. A
// recurring price must exist in Stripe and be named in the price's Refs
// under "stripe"; a one-time or prepaid price may be named there too, and
// is otherwise charged at the catalog's amount.
func (p *Provider) Sells(price payments.Price) bool {
	return price.Kind() != payments.Recurring || price.Refs[Name] != ""
}

// HasPortal implements payments.Provider.
func (p *Provider) HasPortal() bool { return true }

// CreateCustomer implements payments.CustomerCreator.
func (p *Provider) CreateCustomer(ctx context.Context, user payments.UserRef) (string, error) {
	params := &sdk.CustomerCreateParams{Metadata: map[string]string{metaUser: strconv.FormatInt(user.ID, 10)}}
	if user.Email != "" {
		params.Email = sdk.String(user.Email)
	}
	c, err := p.client.V1Customers.Create(ctx, params)
	if err != nil {
		return "", err
	}
	return c.ID, nil
}

// Checkout implements payments.Provider with a Checkout Session: mode
// "subscription" for a recurring price and "payment" for the others. The
// account's id and the price's id travel in the session's metadata, and
// from there onto the subscription or the payment, which is how a webhook
// is matched back to them.
func (p *Provider) Checkout(ctx context.Context, in payments.CheckoutInput) (string, error) {
	if in.CustomerID == "" {
		return "", errors.New("stripe: a checkout needs the customer's id")
	}
	meta := map[string]string{metaUser: strconv.FormatInt(in.User.ID, 10), metaPrice: in.Price.ID}
	item := &sdk.CheckoutSessionCreateLineItemParams{Quantity: sdk.Int64(1)}
	if ref := in.Price.Refs[Name]; ref != "" {
		item.Price = sdk.String(ref)
	} else {
		item.PriceData = &sdk.CheckoutSessionCreateLineItemPriceDataParams{
			Currency:    sdk.String(in.Price.Currency),
			UnitAmount:  sdk.Int64(in.Price.Amount),
			ProductData: &sdk.CheckoutSessionCreateLineItemPriceDataProductDataParams{Name: sdk.String(in.Plan.Name)},
		}
	}
	params := &sdk.CheckoutSessionCreateParams{
		Customer:          sdk.String(in.CustomerID),
		ClientReferenceID: sdk.String(meta[metaUser]),
		SuccessURL:        sdk.String(in.SuccessURL),
		CancelURL:         sdk.String(in.CancelURL),
		LineItems:         []*sdk.CheckoutSessionCreateLineItemParams{item},
		Metadata:          meta,
	}
	if in.Price.Kind() == payments.Recurring {
		if item.Price == nil {
			return "", errors.New("stripe: a recurring price needs its Stripe price id in Refs")
		}
		params.Mode = sdk.String(string(sdk.CheckoutSessionModeSubscription))
		params.SubscriptionData = &sdk.CheckoutSessionCreateSubscriptionDataParams{Metadata: meta}
	} else {
		params.Mode = sdk.String(string(sdk.CheckoutSessionModePayment))
		params.PaymentIntentData = &sdk.CheckoutSessionCreatePaymentIntentDataParams{Metadata: meta}
	}
	cs, err := p.client.V1CheckoutSessions.Create(ctx, params)
	if noSuchCustomer(err) {
		return "", payments.ErrCustomerGone
	}
	if err != nil {
		return "", err
	}
	if cs.URL == "" {
		return "", errors.New("stripe: the checkout session has no address")
	}
	return cs.URL, nil
}

// Portal implements payments.Provider with a billing portal session.
func (p *Provider) Portal(ctx context.Context, in payments.PortalInput) (string, error) {
	if in.CustomerID == "" {
		return "", errors.New("stripe: the portal needs the customer's id")
	}
	bps, err := p.client.V1BillingPortalSessions.Create(ctx, &sdk.BillingPortalSessionCreateParams{
		Customer:  sdk.String(in.CustomerID),
		ReturnURL: sdk.String(in.ReturnURL),
	})
	if noSuchCustomer(err) {
		return "", payments.ErrCustomerGone
	}
	if err != nil {
		return "", err
	}
	return bps.URL, nil
}

// CancelSubscription implements payments.SubscriptionCanceller. It ends the
// subscription at once. One that Stripe no longer has, or has already
// cancelled, counts as done.
func (p *Provider) CancelSubscription(ctx context.Context, providerID string) error {
	_, err := p.client.V1Subscriptions.Cancel(ctx, providerID, nil)
	if isMissing(err) {
		return nil
	}
	return err
}

// DeleteCustomer implements payments.CustomerDeleter. Stripe cancels every
// subscription of a customer it deletes, at once. A customer that is
// already gone counts as done.
func (p *Provider) DeleteCustomer(ctx context.Context, customerID string) error {
	_, err := p.client.V1Customers.Delete(ctx, customerID, nil)
	if isMissing(err) {
		return nil
	}
	return err
}

// noSuchCustomer reports whether Stripe refused a call because the customer
// it names does not exist any more.
func noSuchCustomer(err error) bool {
	var se *sdk.Error
	return errors.As(err, &se) && se.Code == sdk.ErrorCodeResourceMissing && se.Param == "customer"
}

// isMissing reports whether Stripe said the object does not exist.
func isMissing(err error) bool {
	var se *sdk.Error
	return errors.As(err, &se) && (se.Code == sdk.ErrorCodeResourceMissing || se.HTTPStatusCode == http.StatusNotFound)
}
