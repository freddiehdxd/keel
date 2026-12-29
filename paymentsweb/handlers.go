package paymentsweb

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// leave sends the browser to a page on a provider's site.
//
// It is not a plain redirect. The request that leads here is a form post,
// and the site's Content Security Policy lets forms post only to the site
// itself; Chrome applies that rule to every redirect a form post is
// answered with, and would refuse to follow one to the provider. So the
// answer is a small page that sends the browser on by itself, with the
// Refresh header, and has a button for the rare browser that does not. An
// htmx request gets htmx's own instruction to go there. what is "pay.leave."
// for a checkout and "pay.leave.portal." for the billing portal: the start
// of the message keys of the page's words.
func (h *handler) leave(w http.ResponseWriter, r *http.Request, target, what string) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		h.Log.Error("a payment provider returned an address that is not a web address")
		notify(w, r, web.KindError, "pay.notice.unavailable")
		redirect(w, r, h.Path)
		return
	}
	// The address is passed on exactly as the provider gave it. It may end
	// in a fragment that the provider's page reads; writing it out again
	// from its parts could change how that is encoded.
	if web.IsHTMX(r) {
		web.HXRedirect(w, target)
		w.WriteHeader(http.StatusOK)
		return
	}
	w.Header().Set("Refresh", "0; url="+target)
	// The provider's address is a secret of sorts: it opens this customer's
	// checkout. Do not pass this page's address on with it.
	w.Header().Set("Referrer-Policy", "no-referrer")
	title := ui.T(r.Context(), what+"title")
	h.write(w, r, http.StatusOK, title, leaveScreen(title, ui.T(r.Context(), what+"body"), target))
}

// checkout starts a payment for the price and provider named in the form.
func (h *handler) checkout(w http.ResponseWriter, r *http.Request, u *auth.User) {
	if !form(w, r) {
		return
	}
	if !h.allowed(w, r, "pay-checkout", u.ID, h.CheckoutsPerHour) {
		return
	}
	price, provider := r.PostFormValue("price"), r.PostFormValue("provider")
	back := localPath(r.PostFormValue("back"), h.PricingPath)
	// The page the customer comes back to finds the payment by its price
	// and by when the checkout started.
	done := h.Path + "/done?price=" + url.QueryEscape(price) + "&t=" + strconv.FormatInt(time.Now().Unix(), 10)
	target, err := h.Payments.Checkout(r.Context(), payments.UserRef{ID: u.ID, Email: u.Email}, price, provider, h.Site.Abs(done), h.Site.Abs(back))
	switch {
	case err == nil:
		h.leave(w, r, target, "pay.leave.")
	case errors.Is(err, payments.ErrUnknownPrice), errors.Is(err, payments.ErrUnknownProvider), errors.Is(err, payments.ErrCannotSell):
		// Not something the forms on the screens can send.
		web.Error(w, r, http.StatusBadRequest)
	case errors.Is(err, payments.ErrAlreadySubscribed):
		notify(w, r, web.KindNotice, "pay.notice.subscribed")
		redirect(w, r, h.Path)
	case errors.Is(err, payments.ErrAlreadyOwned):
		notify(w, r, web.KindNotice, "pay.notice.owned")
		redirect(w, r, h.Path)
	case errors.Is(err, payments.ErrGone):
		web.Error(w, r, http.StatusForbidden)
	default:
		if !errors.Is(err, payments.ErrProvider) {
			h.Log.Error("checkout failed", "error", err.Error())
		}
		notify(w, r, web.KindError, "pay.notice.unavailable")
		redirect(w, r, h.Path)
	}
}

// portal opens the provider's billing portal: the one named in the form, or
// else the one the account's subscription is with, or else the first that
// has a portal.
func (h *handler) portal(w http.ResponseWriter, r *http.Request, u *auth.User) {
	if !form(w, r) {
		return
	}
	if !h.allowed(w, r, "pay-portal", u.ID, h.PortalsPerHour) {
		return
	}
	provider := r.PostFormValue("provider")
	if provider == "" {
		if sub, err := h.Payments.Subscription(r.Context(), u.ID); err == nil && sub != nil {
			provider = sub.Provider
		}
	}
	if provider == "" {
		for _, name := range h.Payments.Providers() {
			if h.Payments.HasPortal(name) {
				provider = name
				break
			}
		}
	}
	target, err := h.Payments.Portal(r.Context(), payments.UserRef{ID: u.ID, Email: u.Email}, provider, h.Site.Abs(h.Path))
	switch {
	case err == nil:
		h.leave(w, r, target, "pay.leave.portal.")
	case errors.Is(err, payments.ErrUnknownProvider), errors.Is(err, payments.ErrNoPortal):
		web.Error(w, r, http.StatusBadRequest)
	case errors.Is(err, payments.ErrNoCustomer):
		notify(w, r, web.KindNotice, "pay.notice.nothing")
		redirect(w, r, h.Path)
	case errors.Is(err, payments.ErrGone):
		web.Error(w, r, http.StatusForbidden)
	default:
		if !errors.Is(err, payments.ErrProvider) {
			h.Log.Error("opening the billing portal failed", "error", err.Error())
		}
		notify(w, r, web.KindError, "pay.notice.unavailable")
		redirect(w, r, h.Path)
	}
}

// perPage is how many payments the billing page lists at a time.
const perPage = 20

// billing shows the account's plans and payments.
func (h *handler) billing(w http.ResponseWriter, r *http.Request, u *auth.User) {
	ctx := r.Context()
	standings, err := h.Payments.Standings(ctx, u.ID)
	if err != nil {
		h.unavailable(w, r, err)
		return
	}
	page := ui.ParsePage(r)
	list, total, err := h.Payments.Payments(ctx, u.ID, perPage, (page-1)*perPage)
	if err != nil {
		h.unavailable(w, r, err)
		return
	}
	pager := ui.NewPager(page, perPage, total)
	if pager.Page != page {
		// Past the last page: show the last one instead of nothing.
		if list, _, err = h.Payments.Payments(ctx, u.ID, perPage, (pager.Page-1)*perPage); err != nil {
			h.unavailable(w, r, err)
			return
		}
	}
	v := billingView{
		Messages:    web.TakeFlash(w, r),
		Path:        h.Path,
		PricingPath: h.PricingPath,
		Pager:       pager,
		PageHref:    func(n int) string { return ui.URLWith(r, "page", strconv.Itoa(n)) },
	}
	managed := false
	for _, st := range standings {
		sv := h.standingView(ctx, st)
		managed = managed || sv.Portal != ""
		v.Standings = append(v.Standings, sv)
	}
	if !managed {
		// No plan on the page leads to a billing portal. If the account
		// once had a subscription, its invoices are still in one.
		portals, err := h.Payments.Portals(ctx, u.ID)
		if err != nil {
			h.unavailable(w, r, err)
			return
		}
		if len(portals) > 0 {
			v.Portal = portals[0]
		}
	}
	for _, p := range list {
		v.Payments = append(v.Payments, h.paymentView(ctx, p))
	}
	h.write(w, r, http.StatusOK, ui.T(ctx, "pay.billing.title"), billingScreen(v))
}

// unavailable answers 503 when the records cannot be read.
func (h *handler) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, context.Canceled) {
		h.Log.Error("billing page failed", "path", r.URL.Path, "error", err.Error())
	}
	w.Header().Set("Retry-After", "5")
	web.Error(w, r, http.StatusServiceUnavailable)
}

// The page a customer comes back to checks for the payment this many times,
// this far apart, before it says that confirmation is taking a while.
const (
	doneTries = 20
	doneEvery = 2 // seconds
)

// done is where the provider sends the customer after a checkout. The
// customer is often back before the provider's webhook has arrived, so the
// page waits for it: until the payment is on record it reloads itself every
// two seconds, with the Refresh header, which needs no script. It never
// grants anything itself. What it shows comes from the records the webhook
// writes, so opening this address by hand proves nothing and gives nothing.
func (h *handler) done(w http.ResponseWriter, r *http.Request, u *auth.User) {
	ctx := r.Context()
	q := r.URL.Query()
	priceID := q.Get("price")
	plan, _, ok := h.Payments.Price(priceID)
	if !ok {
		redirect(w, r, h.Path)
		return
	}
	// "t" is when the checkout started. Look a little before it, for a
	// provider whose clock runs behind, and never further back than a day.
	// The visitor can edit it; all that gets them is this page saying
	// "received" about an earlier payment of their own for the same price.
	now := time.Now()
	since := now.Add(-time.Hour)
	if t, err := strconv.ParseInt(q.Get("t"), 10, 64); err == nil {
		if started := time.Unix(t, 0); started.After(now.Add(-24*time.Hour)) && !started.After(now.Add(time.Minute)) {
			since = started.Add(-2 * time.Minute)
		}
	}
	paid, err := h.Payments.PaidSince(ctx, u.ID, priceID, since)
	if err != nil {
		h.unavailable(w, r, err)
		return
	}
	if paid != nil {
		h.write(w, r, http.StatusOK, ui.T(ctx, "pay.done.title"), doneScreen(doneView{
			Title: ui.T(ctx, "pay.done.title"), Body: ui.T(ctx, "pay.done.body", plan.Name),
			Action: ui.T(ctx, "pay.done.action"), Href: h.Path, Paid: true,
		}))
		return
	}
	tries, _ := strconv.Atoi(q.Get("n"))
	if tries < 0 {
		tries = 0
	}
	if tries >= doneTries {
		h.write(w, r, http.StatusOK, ui.T(ctx, "pay.done.late.title"), doneScreen(doneView{
			Title: ui.T(ctx, "pay.done.late.title"), Body: ui.T(ctx, "pay.done.late.body"),
			Action: ui.T(ctx, "pay.done.action"), Href: h.Path,
		}))
		return
	}
	again := ui.URLWith(r, "n", strconv.Itoa(tries+1))
	w.Header().Set("Refresh", strconv.Itoa(doneEvery)+"; url="+again)
	h.write(w, r, http.StatusOK, ui.T(ctx, "pay.done.waiting.title"), doneScreen(doneView{
		Title: ui.T(ctx, "pay.done.waiting.title"), Body: ui.T(ctx, "pay.done.waiting.body"),
		Action: ui.T(ctx, "pay.done.waiting.again"), Href: again, Waiting: true,
	}))
}

// maxWebhookBody is the most a webhook request may send. Each provider caps
// what it reads itself; this is the backstop for one that forgets.
const maxWebhookBody = 2 << 20

// webhook hands a provider's request to the Service. The answers are plain
// words for a machine: 200 when the events were applied (or were not for
// this site), 400 when the request failed the provider's check, 404 for a
// provider that is not registered, and 500 when applying failed, which
// makes the provider send it again later.
func (h *handler) webhook(w http.ResponseWriter, r *http.Request) {
	provider := r.PathValue("provider")
	r.Body = http.MaxBytesReader(w, r.Body, maxWebhookBody)
	err := h.Payments.HandleWebhook(r.Context(), provider, r)
	w.Header().Set("Cache-Control", "no-store")
	switch {
	case err == nil:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("ok\n"))
	case errors.Is(err, payments.ErrUnknownProvider):
		http.Error(w, "There is no such payment provider here.", http.StatusNotFound)
	case errors.Is(err, payments.ErrInvalidWebhook):
		// The reason is one of the provider's fixed sentences, never
		// anything the sender wrote.
		h.Log.Warn("a payment webhook was refused", "provider", provider, "reason", err.Error(), "ip", web.ClientIPFrom(r.Context()))
		http.Error(w, "The request could not be verified.", http.StatusBadRequest)
	default:
		h.Log.Error("a payment webhook could not be applied; the provider will send it again", "provider", provider, "error", err.Error())
		http.Error(w, "The event could not be applied. Send it again later.", http.StatusInternalServerError)
	}
}
