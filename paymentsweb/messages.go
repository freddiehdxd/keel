package paymentsweb

import (
	"context"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// Every string a visitor reads on the pricing cards, the billing page, the
// pages around a checkout and in the receipt email.
func init() {
	ui.Register(ui.DefaultLang, map[string]string{
		// Prices. %s is an amount of money, or a length of time.
		"pay.free":         "Free",
		"pay.per.month":    "a month",
		"pay.per.year":     "a year",
		"pay.per.period":   "for %s",
		"pay.per.once":     "once",
		"pay.period.days":  "%d days",
		"pay.period.day":   "1 day",
		"pay.period.hours": "%d hours",
		"pay.period.hour":  "1 hour",

		// The pricing cards.
		"pay.pricing.switch":      "Billing period",
		"pay.pricing.monthly":     "Monthly",
		"pay.pricing.yearly":      "Yearly",
		"pay.pricing.current":     "Your plan",
		"pay.pricing.includes":    "What you get",
		"pay.pricing.or":          "Or %s %s",
		"pay.pricing.unavailable": "Not on sale right now.",
		"pay.buy.subscribe":       "Subscribe",
		"pay.buy.once":            "Buy",
		"pay.buy.login":           "Log in to buy",
		"pay.buy.manage":          "Manage billing",

		// What a provider's button says when a price can be paid for in
		// more than one way. A site that adds a provider registers
		// "pay.provider.<its name>"; without that the button says
		// "Pay with <name>".
		"pay.provider.stripe": "Pay by card",
		"pay.provider.other":  "Pay with %s",

		// The billing page.
		"pay.billing.title":         "Billing",
		"pay.billing.lead":          "Your plan, how it is paid for, and your receipts.",
		"pay.billing.plan":          "Your plan",
		"pay.billing.none.title":    "You are not on a paid plan",
		"pay.billing.none.body":     "Choose a plan to get started.",
		"pay.billing.none.action":   "See the plans",
		"pay.billing.renews":        "Renews on %s for %s.",           // date, price
		"pay.billing.ends":          "Ends on %s. It will not renew.", // date
		"pay.billing.past_due":      "The last payment did not go through. Update your payment method to keep your plan. Without a payment, it ends on %s.",
		"pay.billing.lapsed":        "Your plan has stopped because the last payment did not go through. Update your payment method and it starts again.",
		"pay.billing.until":         "Paid up to %s.",
		"pay.billing.forever":       "Paid for once. It does not run out.",
		"pay.billing.granted":       "Given to you by us. There is nothing to pay.",
		"pay.billing.granted_until": "Given to you by us until %s. There is nothing to pay.",
		"pay.billing.manage":        "Manage billing",
		"pay.billing.renew":         "Renew for %s", // price
		"pay.billing.includes":      "What it includes",
		"pay.status.active":         "Active",
		"pay.status.past_due":       "Payment failed",
		"pay.status.ending":         "Ending",
		"pay.status.prepaid":        "Paid up",
		"pay.status.forever":        "Yours for good",
		"pay.status.granted":        "Granted",

		// The payment history.
		"pay.history.title":         "Payments",
		"pay.history.caption":       "Your payments, newest first",
		"pay.history.date":          "Date",
		"pay.history.what":          "For",
		"pay.history.amount":        "Amount",
		"pay.history.status":        "Status",
		"pay.history.other":         "Payment",
		"pay.history.none.title":    "No payments yet",
		"pay.history.none.body":     "Your receipts will be listed here.",
		"pay.payment.pending":       "Pending",
		"pay.payment.paid":          "Paid",
		"pay.payment.failed":        "Failed",
		"pay.payment.refunded":      "Refunded",
		"pay.payment.part_refunded": "Part refunded",
		"pay.payment.expired":       "Expired",

		// Leaving for the provider's page.
		"pay.leave.title":        "Taking you to the payment page",
		"pay.leave.body":         "You pay on our payment provider's page and come back here afterwards. If nothing happens, use the button.",
		"pay.leave.portal.title": "Taking you to your billing settings",
		"pay.leave.portal.body":  "Your card, invoices and subscription are kept on our payment provider's page. If nothing happens, use the button.",
		"pay.leave.action":       "Continue",

		// Coming back from a checkout.
		"pay.done.title":         "Payment received",
		"pay.done.body":          "Thank you. You now have %s.", // plan
		"pay.done.action":        "Go to billing",
		"pay.done.waiting.title": "Confirming your payment",
		"pay.done.waiting.body":  "We are waiting for the payment provider to confirm it. This usually takes a few seconds, and this page checks again by itself.",
		"pay.done.waiting.again": "Check now",
		"pay.done.late.title":    "Still waiting for confirmation",
		"pay.done.late.body":     "The payment provider has not confirmed the payment yet. That can take a few minutes. Nothing more is needed from you: your plan starts as soon as it does, and you will get a receipt by email.",

		// One-time messages.
		"pay.notice.subscribed":  "You already have a subscription. To change or cancel it, use Manage billing.",
		"pay.notice.owned":       "You already own this. There is nothing more to pay.",
		"pay.notice.nothing":     "There is nothing to manage yet. It appears here after your first payment.",
		"pay.notice.unavailable": "The payment page could not be opened. Nothing was charged. Try again in a moment.",

		// The receipt email. %s in the subject is the site's name.
		"pay.mail.receipt.subject":    "Your receipt from %s",
		"pay.mail.receipt.body":       "Thank you. We received your payment of %s for %s.", // amount, plan
		"pay.mail.receipt.body_plain": "Thank you. We received your payment of %s.",
		"pay.mail.receipt.date":       "Date: %s",
		"pay.mail.receipt.reference":  "Reference: %s",
		"pay.mail.receipt.button":     "See your billing page",
		"pay.mail.receipt.after":      "All your payments are listed on your billing page. If you did not make this payment, reply to this email.",
	})
}

// dateLayout is how dates are written on the screens and in emails.
const dateLayout = "2 January 2006"

// date writes a date for people to read, in UTC.
func date(t time.Time) string { return t.UTC().Format(dateLayout) }

// periodText writes a prepaid period, such as "30 days".
func periodText(ctx context.Context, d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		if days := int(d / (24 * time.Hour)); days == 1 {
			return ui.T(ctx, "pay.period.day")
		} else {
			return ui.T(ctx, "pay.period.days", days)
		}
	}
	hours := int((d + time.Hour - 1) / time.Hour)
	if hours == 1 {
		return ui.T(ctx, "pay.period.hour")
	}
	return ui.T(ctx, "pay.period.hours", hours)
}

// priceSuffix says how a price is paid: "a month", "for 30 days", "once".
func priceSuffix(ctx context.Context, p payments.Price) string {
	switch p.Kind() {
	case payments.Recurring:
		if p.Every == payments.Year {
			return ui.T(ctx, "pay.per.year")
		}
		return ui.T(ctx, "pay.per.month")
	case payments.Prepaid:
		return ui.T(ctx, "pay.per.period", periodText(ctx, p.Period))
	}
	return ui.T(ctx, "pay.per.once")
}

// priceText writes a price in full, such as "$9.00 a month".
func priceText(ctx context.Context, p payments.Price) string {
	return payments.FormatMoney(p.Amount, p.Currency) + " " + priceSuffix(ctx, p)
}

// providerLabel is what a provider's button says when there is more than
// one way to pay.
func providerLabel(ctx context.Context, provider string) string {
	key := "pay.provider." + provider
	if provider != "other" && ui.HasMessage(ui.DefaultLang, key) {
		return ui.T(ctx, key)
	}
	name := provider
	if name != "" {
		name = strings.ToUpper(name[:1]) + name[1:]
	}
	return ui.T(ctx, "pay.provider.other", name)
}
