package stripe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	sdk "github.com/stripe/stripe-go/v87"

	"github.com/freddiehdxd/keel/payments"
)

// maxWebhookBody caps how much of a webhook request is read.
const maxWebhookBody = 1 << 20

// webhookTolerance is how old a signed timestamp may be. It is Stripe's own
// default; older requests are refused, which is what stops a captured
// request from being sent again later.
const webhookTolerance = 5 * time.Minute

// envelope is the part of an event this package reads from the request
// itself: what happened and to which object. Everything else is read from
// Stripe.
type envelope struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Type    string `json:"type"`
	Created int64  `json:"created"`
	Data    struct {
		Object struct {
			ID     string `json:"id"`
			Object string `json:"object"`
		} `json:"object"`
	} `json:"data"`
}

// invalid returns an error that wraps payments.ErrInvalidWebhook with a
// fixed reason. The SDK's own messages are not passed on: one of them
// describes the signing secret.
func invalid(reason string) error {
	return fmt.Errorf("%w: %s", payments.ErrInvalidWebhook, reason)
}

// ParseWebhook implements payments.Provider. It reads at most 1 MiB,
// checks the Stripe-Signature header against the endpoint's signing secret
// with a tolerance of five minutes, and only then looks at the body. For an
// event it handles, it reads the object the event names from Stripe and
// returns what that object says now.
//
// An event of a type it does not handle, or about an object that is not
// this site's, returns no events and no error, so Stripe is answered 200
// and does not send it again. An error that does not wrap
// payments.ErrInvalidWebhook means Stripe could not be read; answering 500
// makes Stripe deliver again later.
func (p *Provider) ParseWebhook(ctx context.Context, r *http.Request) ([]payments.Event, error) {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxWebhookBody+1))
	if err != nil {
		return nil, invalid("the body could not be read")
	}
	if len(body) > maxWebhookBody {
		return nil, invalid("the body is too large")
	}
	switch err := sdk.ValidatePayload(body, r.Header.Get("Stripe-Signature"), p.secret, sdk.WithTolerance(webhookTolerance)); {
	case err == nil:
	case errors.Is(err, sdk.ErrWebhookNotSigned), errors.Is(err, sdk.ErrWebhookInvalidHeader):
		return nil, invalid("the Stripe-Signature header is missing or malformed")
	case errors.Is(err, sdk.ErrWebhookTooOld):
		return nil, invalid("the signed time is too old")
	default:
		return nil, invalid("the signature does not match")
	}
	var ev envelope
	if err := json.Unmarshal(body, &ev); err != nil || ev.Object != "event" || ev.ID == "" || ev.Type == "" {
		return nil, invalid("the body is not a Stripe event")
	}
	id := ev.Data.Object.ID
	if id == "" {
		return nil, nil
	}

	var events []payments.Event
	switch {
	case ev.Type == "checkout.session.completed", ev.Type == "checkout.session.async_payment_succeeded", ev.Type == "checkout.session.async_payment_failed":
		events, err = p.fromSession(ctx, ev, id)
	case strings.HasPrefix(ev.Type, "customer.subscription.") && ev.Data.Object.Object == "subscription":
		var sub *payments.SubscriptionChanged
		sub, err = p.subscription(ctx, ev, ev.ID, id)
		if sub != nil {
			events = []payments.Event{*sub}
		}
	case ev.Type == "invoice.paid", ev.Type == "invoice.payment_failed":
		events, err = p.fromInvoice(ctx, ev, id)
	case ev.Type == "charge.refunded":
		events, err = p.fromCharge(ctx, ev, id)
	case ev.Type == "charge.dispute.funds_withdrawn":
		events, err = p.fromDispute(ctx, ev, id)
	}
	if isMissing(err) {
		// Stripe does not have the object under this key: an event from
		// the other mode (test or live), or from another account.
		p.log.Info("stripe: webhook ignored: the object it names is not in this Stripe account and mode", "type", ev.Type, "event", ev.ID)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stripe: could not read the object of a %s event from Stripe: %w", ev.Type, err)
	}
	return events, nil
}

// userOf reads the account's id from metadata this package wrote. It is 0
// when the object was not made through this site's checkout.
func userOf(meta map[string]string) int64 {
	n, err := strconv.ParseInt(meta[metaUser], 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

// customerOf returns the id of an object's customer.
func customerOf(c *sdk.Customer) string {
	if c == nil {
		return ""
	}
	return c.ID
}

// when turns one of Stripe's timestamps into a time; 0 is the zero time.
func when(unix int64) time.Time {
	if unix == 0 {
		return time.Time{}
	}
	return time.Unix(unix, 0).UTC()
}

// subscription reads a subscription from Stripe and describes its state.
// eventID is the id the resulting event is recorded under.
func (p *Provider) subscription(ctx context.Context, ev envelope, eventID, id string) (*payments.SubscriptionChanged, error) {
	// The reading is as fresh as the moment before the request was sent.
	at := p.now()
	// The latest invoice comes along: it says what a failing payment was
	// for.
	params := &sdk.SubscriptionRetrieveParams{}
	params.AddExpand("latest_invoice")
	sub, err := p.client.V1Subscriptions.Retrieve(ctx, id, params)
	if err != nil {
		return nil, err
	}
	out := &payments.SubscriptionChanged{
		EventInfo:  payments.EventInfo{EventID: eventID, EventType: ev.Type},
		ProviderID: sub.ID,
		UserID:     userOf(sub.Metadata),
		CustomerID: customerOf(sub.Customer),
		At:         at,
	}
	var periodStart time.Time
	if sub.Items != nil && len(sub.Items.Data) > 0 {
		// Keel sells one price per subscription; the first item is it.
		item := sub.Items.Data[0]
		if item.Price != nil {
			out.PriceRef = item.Price.ID
		}
		periodStart, out.PeriodEnd = when(item.CurrentPeriodStart), when(item.CurrentPeriodEnd)
	}
	out.PaidThrough = out.PeriodEnd
	switch sub.Status {
	case sdk.SubscriptionStatusActive, sdk.SubscriptionStatusTrialing:
		out.Status = payments.Active
	case sdk.SubscriptionStatusPastDue:
		// When a renewal fails, Stripe has already moved the subscription
		// into the period whose payment is failing: what has been paid for
		// ended where that period starts. When the failing payment is for
		// a change in the middle of a period, the period itself was paid.
		out.Status = payments.PastDue
		if sub.LatestInvoice == nil || sub.LatestInvoice.BillingReason != sdk.InvoiceBillingReasonSubscriptionUpdate {
			out.PaidThrough = periodStart
		}
	case sdk.SubscriptionStatusIncomplete:
		out.Status = payments.Incomplete
	default:
		// canceled, unpaid, incomplete_expired, paused.
		out.Status = payments.Ended
	}
	// A subscription can be set to end with its period, or at a date. A
	// date within the current period means the same thing: no renewal.
	out.CancelAtPeriodEnd = sub.CancelAtPeriodEnd
	if sub.CancelAt > 0 && !out.PeriodEnd.IsZero() && !when(sub.CancelAt).After(out.PeriodEnd) {
		out.CancelAtPeriodEnd = true
		out.PeriodEnd = when(sub.CancelAt)
		if out.Status == payments.Active {
			out.PaidThrough = out.PeriodEnd
		}
	}
	return out, nil
}

// fromSession handles the end of a checkout. A subscription checkout
// reports the subscription; its payment arrives with the invoice. A payment
// checkout reports the payment, or its failure for a payment method that
// settles later.
func (p *Provider) fromSession(ctx context.Context, ev envelope, id string) ([]payments.Event, error) {
	cs, err := p.client.V1CheckoutSessions.Retrieve(ctx, id, nil)
	if err != nil {
		return nil, err
	}
	user := userOf(cs.Metadata)
	if user == 0 {
		// A session this site did not start, such as a payment link.
		return nil, nil
	}
	info := payments.EventInfo{EventID: ev.ID, EventType: ev.Type}
	switch cs.Mode {
	case sdk.CheckoutSessionModeSubscription:
		if cs.Subscription == nil || cs.Subscription.ID == "" {
			return nil, nil
		}
		sub, err := p.subscription(ctx, ev, ev.ID, cs.Subscription.ID)
		if err != nil {
			return nil, err
		}
		return []payments.Event{*sub}, nil
	case sdk.CheckoutSessionModePayment:
		// The payment's id is its PaymentIntent's, which a refund names
		// too. A session that needed no payment has none; use its own id.
		payment := cs.ID
		if cs.PaymentIntent != nil && cs.PaymentIntent.ID != "" {
			payment = cs.PaymentIntent.ID
		}
		if ev.Type == "checkout.session.async_payment_failed" {
			return []payments.Event{payments.PaymentFailed{
				EventInfo: info, ProviderID: payment, UserID: user, CustomerID: customerOf(cs.Customer),
				PriceID: cs.Metadata[metaPrice], Amount: cs.AmountTotal, Currency: string(cs.Currency),
			}}, nil
		}
		if cs.PaymentStatus != sdk.CheckoutSessionPaymentStatusPaid && cs.PaymentStatus != sdk.CheckoutSessionPaymentStatusNoPaymentRequired {
			// Finished, but the money is still on its way. Stripe sends
			// async_payment_succeeded or _failed when it knows.
			return nil, nil
		}
		return []payments.Event{payments.PaymentSucceeded{
			EventInfo: info, ProviderID: payment, UserID: user, CustomerID: customerOf(cs.Customer),
			PriceID: cs.Metadata[metaPrice], Amount: cs.AmountTotal, Currency: string(cs.Currency),
			PaidAt: when(ev.Created),
		}}, nil
	}
	return nil, nil
}

// fromInvoice handles an invoice of a subscription that was paid or whose
// payment failed: the subscription's state first, then the payment.
func (p *Provider) fromInvoice(ctx context.Context, ev envelope, id string) ([]payments.Event, error) {
	params := &sdk.InvoiceRetrieveParams{}
	params.AddExpand("payments")
	inv, err := p.client.V1Invoices.Retrieve(ctx, id, params)
	if err != nil {
		return nil, err
	}
	if inv.Parent == nil || inv.Parent.SubscriptionDetails == nil || inv.Parent.SubscriptionDetails.Subscription == nil {
		// An invoice that belongs to no subscription is not Keel's.
		return nil, nil
	}
	subID := inv.Parent.SubscriptionDetails.Subscription.ID
	sub, err := p.subscription(ctx, ev, ev.ID+"#subscription", subID)
	if err != nil {
		return nil, err
	}
	info := payments.EventInfo{EventID: ev.ID, EventType: ev.Type}
	payment := invoicePayment(inv)
	if ev.Type == "invoice.payment_failed" {
		if inv.Status == sdk.InvoiceStatusPaid {
			// A later attempt has gone through since.
			return []payments.Event{*sub}, nil
		}
		return []payments.Event{*sub, payments.PaymentFailed{
			EventInfo: info, ProviderID: payment, UserID: sub.UserID, CustomerID: customerOf(inv.Customer),
			PriceRef: sub.PriceRef, Amount: inv.AmountDue, Currency: string(inv.Currency), SubscriptionID: subID,
		}}, nil
	}
	if inv.Status != sdk.InvoiceStatusPaid {
		return []payments.Event{*sub}, nil
	}
	paid := payments.PaymentSucceeded{
		EventInfo: info, ProviderID: payment, UserID: sub.UserID, CustomerID: customerOf(inv.Customer),
		PriceRef: sub.PriceRef, Amount: inv.AmountPaid, Currency: string(inv.Currency), SubscriptionID: subID,
	}
	if inv.StatusTransitions != nil {
		paid.PaidAt = when(inv.StatusTransitions.PaidAt)
	}
	return []payments.Event{*sub, paid}, nil
}

// invoicePayment returns the id an invoice's payment is recorded under: the
// PaymentIntent that pays it, which is also what a refund names. An invoice
// for nothing has no payment and is recorded under its own id.
func invoicePayment(inv *sdk.Invoice) string {
	if inv.Payments != nil {
		// The payment that went through, or else the one the invoice
		// collects with by default, which Stripe reuses for every retry.
		var fallback string
		for _, pay := range inv.Payments.Data {
			if pay == nil || pay.Payment == nil {
				continue
			}
			ref := ""
			switch {
			case pay.Payment.PaymentIntent != nil && pay.Payment.PaymentIntent.ID != "":
				ref = pay.Payment.PaymentIntent.ID
			case pay.Payment.Charge != nil && pay.Payment.Charge.ID != "":
				ref = pay.Payment.Charge.ID
			}
			if ref == "" {
				continue
			}
			if pay.Status == "paid" {
				return ref
			}
			if fallback == "" || pay.IsDefault {
				fallback = ref
			}
		}
		if fallback != "" {
			return fallback
		}
	}
	return inv.ID
}

// fromCharge handles a refund. The charge says how much has gone back in
// all, so a second partial refund reports the running total.
func (p *Provider) fromCharge(ctx context.Context, ev envelope, id string) ([]payments.Event, error) {
	ch, err := p.client.V1Charges.Retrieve(ctx, id, nil)
	if err != nil {
		return nil, err
	}
	if ch.AmountRefunded <= 0 {
		return nil, nil
	}
	payment := ch.ID
	if ch.PaymentIntent != nil && ch.PaymentIntent.ID != "" {
		payment = ch.PaymentIntent.ID
	}
	return []payments.Event{payments.PaymentRefunded{
		EventInfo:  payments.EventInfo{EventID: ev.ID, EventType: ev.Type},
		ProviderID: payment, UserID: userOf(ch.Metadata), CustomerID: customerOf(ch.Customer),
		Amount: ch.Amount, Refunded: ch.AmountRefunded, Currency: string(ch.Currency), Full: ch.Refunded,
		RefundedAt: when(ev.Created),
	}}, nil
}

// fromDispute handles a chargeback: the cardholder's bank has taken the
// money back. Stripe sends no refund for it, so it is reported as one. What
// the payment granted ends; a subscription it was a period of is Stripe's
// to cancel.
func (p *Provider) fromDispute(ctx context.Context, ev envelope, id string) ([]payments.Event, error) {
	params := &sdk.DisputeRetrieveParams{}
	params.AddExpand("charge")
	d, err := p.client.V1Disputes.Retrieve(ctx, id, params)
	if err != nil {
		return nil, err
	}
	ch := d.Charge
	if ch == nil || ch.ID == "" {
		return nil, nil
	}
	payment := ch.ID
	switch {
	case ch.PaymentIntent != nil && ch.PaymentIntent.ID != "":
		payment = ch.PaymentIntent.ID
	case d.PaymentIntent != nil && d.PaymentIntent.ID != "":
		payment = d.PaymentIntent.ID
	}
	// What has gone back in all: earlier refunds and what the bank took.
	back := min(ch.AmountRefunded+d.Amount, ch.Amount)
	return []payments.Event{payments.PaymentRefunded{
		EventInfo:  payments.EventInfo{EventID: ev.ID, EventType: ev.Type},
		ProviderID: payment, UserID: userOf(ch.Metadata), CustomerID: customerOf(ch.Customer),
		Amount: ch.Amount, Refunded: back, Currency: string(ch.Currency), Full: back >= ch.Amount,
		RefundedAt: when(ev.Created),
	}}, nil
}
