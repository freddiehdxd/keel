// Package paymentsweb is the web face of package payments: the pricing
// cards a site puts on its own pricing page, the billing page, the pages
// around a checkout, the endpoint payment providers send their webhooks to,
// and the receipt email. A site mounts it in a few lines:
//
//	r.Use(authService.LoadUser)
//	paymentsweb.Mount(r, paymentsweb.Config{Payments: pay, ...})
//
// The forms are ordinary POST forms and nothing here needs JavaScript. The
// screens know no provider by name: they offer one button for each provider
// that can sell a price, and "Manage billing" only where the provider has
// such a page.
//
// Card details never reach the site. A checkout leaves for the provider's
// own page, and what was paid comes back through a signed webhook.
package paymentsweb

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// DefaultPath is where the billing page is mounted unless Config says
// otherwise.
const DefaultPath = "/billing"

// WebhookPrefix is where providers send their webhooks: the address of a
// provider's endpoint is WebhookPrefix followed by its name, for example
// /webhooks/stripe.
const WebhookPrefix = "/webhooks/"

// Router is the part of a router Mount needs. chi.Router and a small
// adapter around http.ServeMux satisfy it. The webhook pattern uses
// {provider}, which both understand, and the handler reads it with
// Request.PathValue.
type Router interface {
	Method(method, pattern string, h http.Handler)
}

// Config is what Mount needs from the site.
type Config struct {
	// Payments holds the catalog, the providers and the records. Required.
	Payments *payments.Service
	// Limiter limits how often one account may start a checkout or open
	// the billing portal. Nil turns the limits off; use that only in tests.
	Limiter *ratelimit.Limiter
	// Log receives errors.
	Log *slog.Logger
	// Page returns the site's layout settings for a page with this title:
	// its assets, stylesheet and language. Required.
	Page func(r *http.Request, title string) ui.Page
	// Layout puts a screen inside the site's own frame, usually its
	// ui.Shell, so the billing page has the site's navigation. It returns
	// the whole document for content. Nil means a plain page with the
	// site's name on top.
	Layout func(r *http.Request, p ui.Page, content templ.Component) templ.Component
	// Path is where the billing page is mounted. Default DefaultPath.
	Path string
	// Sender sends the receipt email for each payment. Pass the site's
	// mail queue, so that sending never holds up a webhook. Nil sends no
	// receipts.
	Sender mail.Sender
	// SiteName is shown on the plain page and in the receipt.
	SiteName string
	// Site is the site's own address. The addresses a provider sends the
	// customer back to, and the link in the receipt, are built from it and
	// never from a request. Required.
	Site web.SiteConfig

	// LoginPath is where a visitor without an account is sent. Default
	// "/login", which is where authweb serves it.
	LoginPath string
	// PricingPath is the site's pricing page: where "See the plans" leads
	// and where a customer who gives up at the provider comes back to.
	// Default "/pricing".
	PricingPath string
	// Email returns the address a receipt for the account goes to. Nil
	// means the address the account had when it last started a checkout or
	// opened the billing portal. Set it when the site can look up the
	// account's address as it is now.
	Email func(ctx context.Context, userID int64) (string, error)
	// CheckoutsPerHour is how many checkouts one account may start in an
	// hour. Each one creates a session at the provider. Default 20.
	CheckoutsPerHour int
	// PortalsPerHour is how many times one account may open the billing
	// portal in an hour. Default 30.
	PortalsPerHour int
}

// handler serves the billing screens.
type handler struct {
	Config
}

// Mount adds the payment routes to r:
//
//	POST {Path}/checkout       start a payment and leave for the provider
//	GET  {Path}                the billing page
//	POST {Path}/portal         leave for the provider's billing portal
//	GET  {Path}/done           where the provider sends the customer back to
//	POST /webhooks/{provider}  where the provider reports what happened
//
// All but the webhook need a login, so the site must run auth's LoadUser
// middleware before these routes; checkout and portal are also limited per
// account. The webhook carries no session: it is trusted because its
// provider verifies the signature on it. The site's web.CSRF covers all of
// them as it covers every route; it lets a provider's webhook through
// because that request does not come from a browser.
//
// With a Sender, Mount also registers the receipt email with the Service,
// so call Mount once.
func Mount(r Router, c Config) {
	if c.Path == "" {
		c.Path = DefaultPath
	}
	if c.LoginPath == "" {
		c.LoginPath = "/login"
	}
	if c.PricingPath == "" {
		c.PricingPath = "/pricing"
	}
	if c.CheckoutsPerHour <= 0 {
		c.CheckoutsPerHour = 20
	}
	if c.PortalsPerHour <= 0 {
		c.PortalsPerHour = 30
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	h := &handler{Config: c}
	// The screens tell the visitor what happened through one-time messages.
	// The site normally mounts web.Flash for all its pages; wrapping these
	// routes as well is harmless and lets them work without that.
	flash := web.Flash(c.Site.Secure())
	member := func(fn func(w http.ResponseWriter, r *http.Request, u *auth.User)) http.Handler {
		return flash(h.member(fn))
	}
	r.Method(http.MethodPost, c.Path+"/checkout", member(h.checkout))
	r.Method(http.MethodGet, c.Path, member(h.billing))
	r.Method(http.MethodPost, c.Path+"/portal", member(h.portal))
	r.Method(http.MethodGet, c.Path+"/done", member(h.done))
	r.Method(http.MethodPost, WebhookPrefix+"{provider}", http.HandlerFunc(h.webhook))

	if c.Sender != nil {
		c.Payments.OnPaid(h.receipt)
	}
}

// member wraps a handler that needs a login. A visitor without one is sent
// to log in and, for a page, brought back afterwards. An htmx request gets a
// 401 with an HX-Redirect header instead, as auth.RequireLogin does.
func (h *handler) member(fn func(w http.ResponseWriter, r *http.Request, u *auth.User)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Everything here is about one account.
		w.Header().Set("Cache-Control", "no-store")
		if u := auth.CurrentUser(r.Context()); u != nil {
			fn(w, r, u)
			return
		}
		if web.IsHTMX(r) {
			web.HXRedirect(w, h.LoginPath)
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		next := h.Path
		if r.Method == http.MethodGet || r.Method == http.MethodHead {
			next = r.URL.RequestURI()
		}
		http.Redirect(w, r, h.LoginPath+"?next="+url.QueryEscape(next), http.StatusSeeOther)
	})
}

// allowed applies a per-account limit. It answers the request itself and
// returns false when the account is over the limit, or when the limit
// cannot be checked: without the limit the route must not work at all.
func (h *handler) allowed(w http.ResponseWriter, r *http.Request, name string, userID int64, perHour int) bool {
	if h.Limiter == nil {
		return true
	}
	res, err := h.Limiter.Allow(r.Context(), name, strconv.FormatInt(userID, 10), perHour, time.Hour)
	if err != nil {
		h.Log.Error("payment rate limit unavailable", "error", err.Error())
		ratelimit.Unavailable(w, r)
		return false
	}
	if !res.Allowed {
		ratelimit.TooMany(w, r, res.RetryAfter)
		return false
	}
	return true
}

// maxFormBytes caps the size of a submitted form.
const maxFormBytes = 16 << 10

// form reads a posted form, refusing oversized bodies.
func form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return false
	}
	return true
}

// localPath returns path if it is a path on this site, and fallback
// otherwise. The value comes from a form field, so anything that could send
// the visitor to another site is refused: absolute and protocol-relative
// URLs, backslashes (which some browsers read as slashes) and control
// characters.
func localPath(path, fallback string) string {
	if path == "" || len(path) > 2048 || path[0] != '/' {
		return fallback
	}
	if strings.HasPrefix(path, "//") || strings.Contains(path, "\\") {
		return fallback
	}
	for _, c := range path {
		if c < 0x20 || c == 0x7f {
			return fallback
		}
	}
	u, err := url.Parse(path)
	if err != nil || u.Scheme != "" || u.Host != "" || u.User != nil {
		return fallback
	}
	return path
}

// write renders a screen inside the site's frame, or the plain one.
func (h *handler) write(w http.ResponseWriter, r *http.Request, status int, title string, body templ.Component) {
	if h.SiteName != "" {
		title += " · " + h.SiteName
	}
	p := h.Page(r, title)
	// These pages are personal: they are not for search engines.
	p.NoIndex = true
	var doc templ.Component
	if h.Layout != nil {
		doc = h.Layout(r, p, body)
	} else {
		doc = within(plainShell(p, h.SiteName), body)
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := doc.Render(r.Context(), w); err != nil {
		h.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// within returns frame with body as its children.
func within(frame, body templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return frame.Render(templ.WithChildren(ctx, body), w)
	})
}

// redirect sends the browser to a path on this site after a POST.
func redirect(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// notify queues a one-time message for the next page the visitor sees.
func notify(w http.ResponseWriter, r *http.Request, kind web.MessageKind, key string) {
	web.Notify(w, r, kind, ui.T(r.Context(), key))
}
