package paymentsweb

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
)

// EveryParam is the query parameter of the pricing page that chooses
// between monthly and yearly prices: "month" or "year".
const EveryParam = "every"

// PricingProps describes the pricing cards. PricingFor fills it in from a
// request; a site that wants something else builds it by hand.
type PricingProps struct {
	// Payments holds the catalog and the providers. Required.
	Payments *payments.Service
	// Path is where paymentsweb is mounted. Empty means DefaultPath.
	Path string
	// Every chooses which recurring prices are shown. Empty means monthly,
	// or yearly when the catalog has no monthly price.
	Every payments.Interval
	// SwitchHref returns the address of this page showing the prices of
	// another interval. It is what the monthly and yearly links lead to, so
	// the switch works without scripts. Nil means "?every=month" and
	// "?every=year" on the current page.
	SwitchHref func(every payments.Interval) string
	// LoggedIn says the visitor has an account. Without one, the buttons
	// are links to LoginHref.
	LoggedIn bool
	// LoginHref is where a visitor without an account is sent. Empty means
	// "/login".
	LoginHref string
	// Subscribed says the account has a running subscription. It then
	// changes plan in the provider's billing portal, so recurring prices
	// show a link to the billing page instead of a button.
	Subscribed bool
	// Current lists the ids of the plans the account holds, which are
	// marked.
	Current []string
	// Back is the path the customer returns to after giving up at the
	// provider. Empty means the site's pricing page as Config has it.
	Back string
}

// PricingFor returns the props for the pricing cards on the page r asks
// for: the interval from the "every" query parameter, and, for a visitor
// with an account (auth's LoadUser must have run), the plans they hold.
// path is where paymentsweb is mounted; empty means DefaultPath.
func PricingFor(r *http.Request, pay *payments.Service, path string) PricingProps {
	back := "/" + strings.TrimLeft(r.URL.EscapedPath(), "/")
	if r.URL.RawQuery != "" {
		back += "?" + r.URL.RawQuery
	}
	p := PricingProps{
		Payments:  pay,
		Path:      path,
		Back:      back,
		LoginHref: "/login?next=" + url.QueryEscape(back),
		SwitchHref: func(every payments.Interval) string {
			return ui.URLWith(r, EveryParam, string(every))
		},
	}
	switch payments.Interval(r.URL.Query().Get(EveryParam)) {
	case payments.Month:
		p.Every = payments.Month
	case payments.Year:
		p.Every = payments.Year
	}
	if u := auth.CurrentUser(r.Context()); u != nil {
		p.LoggedIn = true
		// If the records cannot be read the cards still show; they only
		// lose the marks.
		if standings, err := pay.Standings(r.Context(), u.ID); err == nil {
			for _, st := range standings {
				if !st.Lapsed {
					p.Current = append(p.Current, st.Plan.ID)
				}
			}
		}
		if sub, err := pay.Subscription(r.Context(), u.ID); err == nil && sub != nil {
			p.Subscribed = true
		}
	}
	return p
}

// offer is one price of a plan, with the ways to buy it.
type offer struct {
	// Amount is the money, such as "$9.00", and Suffix how it is paid,
	// such as "a month".
	Amount, Suffix string
	// Buttons start a checkout, one for each provider that sells the price.
	Buttons []buyButton
	// Manage shows a link to the billing page instead: the account already
	// has a subscription.
	Manage bool
	// Login shows a link to log in instead: the visitor has no account.
	Login bool
	// Unavailable says no provider can sell the price.
	Unavailable bool
}

// planCard is one plan on the pricing page.
type planCard struct {
	Name, Description string
	Features          []string
	// Current marks a plan the visitor holds.
	Current bool
	// Main is the price shown large. Nil for a plan with no prices, which
	// is shown as free.
	Main *offer
	// Others are the plan's one-time and prepaid prices, shown below.
	Others []offer
}

// pricingView is the pricing cards, ready to render.
type pricingView struct {
	// Switch shows the monthly and yearly links.
	Switch              bool
	Every               payments.Interval
	MonthHref, YearHref string
	Cards               []planCard
	// Grid is the classes that lay the cards out.
	Grid string
	// Action is where the buttons post to, BillingHref the billing page
	// and LoginHref the log-in page.
	Action, BillingHref, LoginHref string
	Back                           string
}

// view works out what the cards show.
func (p PricingProps) view(ctx context.Context) pricingView {
	path := p.Path
	if path == "" {
		path = DefaultPath
	}
	v := pricingView{Action: path + "/checkout", BillingHref: path, LoginHref: p.LoginHref, Back: p.Back, Every: p.Every}
	if v.LoginHref == "" {
		v.LoginHref = "/login"
	}
	plans := p.Payments.Plans()
	var monthly, yearly bool
	for _, plan := range plans {
		for _, price := range plan.Prices {
			monthly = monthly || price.Every == payments.Month
			yearly = yearly || price.Every == payments.Year
		}
	}
	v.Switch = monthly && yearly
	if v.Every == "" || (v.Every == payments.Month && !monthly) || (v.Every == payments.Year && !yearly) {
		v.Every = payments.Month
		if !monthly {
			v.Every = payments.Year
		}
	}
	if v.Switch {
		href := p.SwitchHref
		if href == nil {
			href = func(every payments.Interval) string { return "?" + EveryParam + "=" + string(every) }
		}
		v.MonthHref, v.YearHref = href(payments.Month), href(payments.Year)
	}

	for _, plan := range plans {
		card := planCard{Name: plan.Name, Description: plan.Description, Features: plan.Features, Current: slices.Contains(p.Current, plan.ID)}
		// The price shown large: the recurring one for the chosen interval,
		// or the plan's other recurring one, or its first price.
		main := -1
		for i, price := range plan.Prices {
			if price.Kind() != payments.Recurring {
				continue
			}
			if price.Every == v.Every {
				main = i
				break
			}
			if main < 0 {
				main = i
			}
		}
		if main < 0 && len(plan.Prices) > 0 {
			main = 0
		}
		for i, price := range plan.Prices {
			switch {
			case i == main:
				o := p.offer(ctx, price, true)
				card.Main = &o
			case price.Kind() != payments.Recurring:
				card.Others = append(card.Others, p.offer(ctx, price, false))
			}
		}
		v.Cards = append(v.Cards, card)
	}
	switch n := len(v.Cards); {
	case n <= 1:
		v.Grid = "mx-auto grid w-full max-w-md gap-6"
	case n == 2:
		v.Grid = "mx-auto grid w-full max-w-3xl gap-6 md:grid-cols-2"
	case n == 3:
		v.Grid = "grid w-full gap-6 md:grid-cols-3"
	default:
		v.Grid = "grid w-full gap-6 sm:grid-cols-2 xl:grid-cols-4"
	}
	return v
}

// offer describes one price and how the visitor can buy it.
func (p PricingProps) offer(ctx context.Context, price payments.Price, main bool) offer {
	o := offer{Amount: payments.FormatMoney(price.Amount, price.Currency), Suffix: priceSuffix(ctx, price)}
	sellers := p.Payments.Sellers(price.ID)
	switch {
	case len(sellers) == 0:
		o.Unavailable = true
	case !p.LoggedIn:
		o.Login = true
	case price.Kind() == payments.Recurring && p.Subscribed:
		o.Manage = true
	default:
		for i, provider := range sellers {
			label := ui.T(ctx, "pay.buy.once")
			if price.Kind() == payments.Recurring {
				label = ui.T(ctx, "pay.buy.subscribe")
			}
			if len(sellers) > 1 {
				label = providerLabel(ctx, provider)
			}
			o.Buttons = append(o.Buttons, buyButton{Price: price.ID, Provider: provider, Label: label, Primary: main && i == 0})
		}
	}
	return o
}
