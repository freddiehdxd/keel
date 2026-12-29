package paymentsweb

import (
	"context"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// billingView is what the billing page shows.
type billingView struct {
	Messages    []web.Message
	Path        string
	PricingPath string
	Standings   []standingView
	Payments    []paymentView
	Pager       ui.Pager
	PageHref    func(page int) string
	// Portal is the provider whose billing portal the page's own "Manage
	// billing" button opens, for an account that has no plan with such a
	// button but has had a subscription. Empty shows none.
	Portal string
}

// buyButton is one form that starts a checkout.
type buyButton struct {
	// Price and Provider are the form's fields.
	Price, Provider string
	// Label is the button's text.
	Label string
	// Primary makes it the main action of its card.
	Primary bool
}

// standingView is one plan the account holds.
type standingView struct {
	Name     string
	Features []string
	// Badge is the plan's state in a word.
	Badge     string
	BadgeKind ui.BadgeKind
	// Line says, in a sentence, when it renews or ends.
	Line string
	// Warning is shown when something needs doing, such as a failed
	// payment.
	Warning string
	// Portal is the provider whose billing portal manages this plan, or ""
	// when there is none. Urgent makes that button the card's main action.
	Portal string
	Urgent bool
	// Renew are the buttons that pay for another prepaid period.
	Renew []buyButton
}

// paymentView is one row of the payment history.
type paymentView struct {
	Date, What, Amount string
	Status             string
	StatusKind         ui.BadgeKind
}

// doneView is what the page after a checkout shows.
type doneView struct {
	Title, Body string
	// Action and Href are the button.
	Action, Href string
	// Waiting shows the spinner; Paid shows the tick.
	Waiting, Paid bool
}

// standingView describes a plan the account holds, in words.
func (h *handler) standingView(ctx context.Context, st payments.Standing) standingView {
	v := standingView{Name: st.Plan.Name, Features: st.Plan.Features}
	switch st.Source {
	case payments.FromSubscription:
		sub := st.Subscription
		if h.Payments.HasPortal(st.Provider) {
			v.Portal = st.Provider
		}
		switch {
		case st.Lapsed:
			v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.past_due"), ui.BadgeDanger
			v.Warning = ui.T(ctx, "pay.billing.lapsed")
			v.Urgent = true
		case sub.Status == payments.PastDue:
			v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.past_due"), ui.BadgeDanger
			v.Warning = ui.T(ctx, "pay.billing.past_due", date(ctx, st.Expires))
			v.Urgent = true
		case sub.CancelAtPeriodEnd:
			v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.ending"), ui.BadgeWarning
			v.Line = ui.T(ctx, "pay.billing.ends", date(ctx, sub.PeriodEnd))
		default:
			v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.active"), ui.BadgeSuccess
			v.Line = ui.T(ctx, "pay.billing.renews", date(ctx, sub.PeriodEnd), priceText(ctx, st.Price))
		}
	case payments.FromPayment:
		if st.Expires.IsZero() {
			v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.forever"), ui.BadgeSuccess
			v.Line = ui.T(ctx, "pay.billing.forever")
			break
		}
		v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.prepaid"), ui.BadgeSuccess
		v.Line = ui.T(ctx, "pay.billing.until", date(ctx, st.Expires))
		// Another period can be bought at the price last paid, if it is
		// still on sale, from every provider that sells it.
		if st.Price.Kind() == payments.Prepaid {
			sellers := h.Payments.Sellers(st.Price.ID)
			for i, provider := range sellers {
				label := ui.T(ctx, "pay.billing.renew", priceText(ctx, st.Price))
				if len(sellers) > 1 {
					label = providerLabel(ctx, provider)
				}
				v.Renew = append(v.Renew, buyButton{Price: st.Price.ID, Provider: provider, Label: label, Primary: i == 0})
			}
		}
	default:
		v.Badge, v.BadgeKind = ui.T(ctx, "pay.status.granted"), ui.BadgeNotice
		if st.Expires.IsZero() {
			v.Line = ui.T(ctx, "pay.billing.granted")
		} else {
			v.Line = ui.T(ctx, "pay.billing.granted_until", date(ctx, st.Expires))
		}
	}
	return v
}

// paymentView describes one payment for the history table.
func (h *handler) paymentView(ctx context.Context, p payments.Payment) paymentView {
	v := paymentView{Date: date(ctx, p.CreatedAt), Amount: payments.FormatMoney(p.Amount, p.Currency), What: ui.T(ctx, "pay.history.other")}
	if plan, ok := h.Payments.Plan(p.Plan); ok {
		v.What = plan.Name
		if _, price, ok := h.Payments.Price(p.Price); ok {
			v.What += ", " + priceSuffix(ctx, price)
		}
	}
	if !p.PaidAt.IsZero() {
		v.Date = date(ctx, p.PaidAt)
	}
	switch p.Status {
	case payments.Paid:
		v.Status, v.StatusKind = ui.T(ctx, "pay.payment.paid"), ui.BadgeSuccess
		if p.Refunded > 0 {
			v.Status, v.StatusKind = ui.T(ctx, "pay.payment.part_refunded"), ui.BadgeNeutral
		}
	case payments.Failed:
		v.Status, v.StatusKind = ui.T(ctx, "pay.payment.failed"), ui.BadgeDanger
	case payments.Refunded:
		v.Status, v.StatusKind = ui.T(ctx, "pay.payment.refunded"), ui.BadgeNeutral
	case payments.Expired:
		v.Status, v.StatusKind = ui.T(ctx, "pay.payment.expired"), ui.BadgeNeutral
	default:
		v.Status, v.StatusKind = ui.T(ctx, "pay.payment.pending"), ui.BadgeNotice
	}
	return v
}

// switchClass styles the monthly and yearly links; the chosen one is raised.
const switchClass = "rounded-control px-4 py-1.5 text-sm font-medium text-ink-muted transition-colors hover:text-ink " +
	"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus " +
	"aria-[current=true]:bg-surface-raised aria-[current=true]:text-ink aria-[current=true]:shadow-control"

// chosen marks the link of the interval being shown.
func chosen(yes bool) templ.Attributes {
	if yes {
		return templ.Attributes{"aria-current": "true"}
	}
	return nil
}

// buttonKind is the look of a button: primary for the main action of its
// card, secondary for the rest.
func buttonKind(primary bool) ui.ButtonKind {
	if primary {
		return ui.ButtonPrimary
	}
	return ui.ButtonSecondary
}

// doneKind is the look of the button on the page after a checkout: the way
// on is the main action once the payment is confirmed.
func doneKind(v doneView) ui.ButtonKind {
	return buttonKind(v.Paid)
}
