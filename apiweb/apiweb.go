// Package apiweb is the web face of package api: the page where an account
// lists, creates and revokes its access tokens. A site mounts it next to
// authweb:
//
//	apiweb.Mount(r, apiweb.Config{Tokens: tokens, Auth: authService, Limiter: limiter, Page: page, Layout: frame, Log: log})
//
// The forms are ordinary POST forms. A new token is shown once, in the
// answer to the request that made it. It is never put in a cookie, an
// address or a log, so nothing can show it a second time. The one script,
// the button that copies the token, is an extra: without it the token sits
// in a field to copy by hand.
package apiweb

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/api"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// DefaultPath is where the token page is mounted unless Config says
// otherwise.
const DefaultPath = "/account/tokens"

// The paths of authweb's screens that this package sends visitors to.
// authweb serves them at fixed addresses.
const (
	loginPath   = "/login"
	accountPath = "/account"
	confirmPath = "/account/confirm"
)

// maxFormBytes caps the size of a submitted form.
const maxFormBytes = 64 << 10

// Router is the part of a router Mount needs. chi.Router and a small
// adapter around http.ServeMux satisfy it.
type Router interface {
	Method(method, pattern string, h http.Handler)
}

// Config is what Mount needs from the site.
type Config struct {
	// Tokens makes, lists and revokes the tokens. Required.
	Tokens *api.Service
	// Auth knows who is logged in. Required.
	Auth *auth.Service
	// Limiter limits how many tokens an account may create. Required.
	Limiter *ratelimit.Limiter
	// Log receives errors. Nil means slog.Default.
	Log *slog.Logger
	// SiteName is added to the page's title in the browser tab, the way
	// authweb does it. Empty leaves the title alone.
	SiteName string
	// Page returns the site's layout settings for a page with this title:
	// its assets, stylesheet and language. Required. For the copy button,
	// the assets must include Assets.
	Page func(r *http.Request, title string) ui.Page
	// Layout puts the page inside the site's own frame, usually its
	// ui.Shell, so the page has the site's navigation. It returns the whole
	// document for content. Nil means a plain page with a link back to the
	// account page.
	Layout func(r *http.Request, p ui.Page, content templ.Component) templ.Component
	// Path is where the page is mounted. Default DefaultPath.
	Path string
	// Recent is how recently the person must have logged in, or confirmed
	// it is them, to create a token. Default 10 minutes. Keep it equal to
	// auth.Options.RecentAuth: a visitor who is asked to confirm is sent to
	// authweb's confirm screen, and auth decides what that makes recent.
	Recent time.Duration
	// CreatesPerHour is how many tokens one account may create in an hour.
	// Default 10.
	CreatesPerHour int
	// Now replaces the clock in tests.
	Now func() time.Time
}

// handler serves the token page.
type handler struct {
	Config
}

// Mount adds the token page to r:
//
//	GET  {Path}              the account's tokens and the form to create one
//	POST {Path}              create a token; the answer shows it, once
//	POST {Path}/revoke       revoke one token
//	POST {Path}/revoke-all   revoke every token of the account
//
// Every route needs a logged-in browser session: the site must run auth's
// LoadUser middleware and web.CSRF before these routes.
// Creating a token also needs a recent login; a visitor without one is sent
// to authweb's confirm screen, which must be mounted, and comes back here.
// A request that proved itself with an access token is refused: a token
// must never be able to make another.
//
// Mount panics when a required field of c is missing.
func Mount(r Router, c Config) {
	switch {
	case c.Tokens == nil:
		panic("apiweb.Mount: Config.Tokens is required")
	case c.Auth == nil:
		panic("apiweb.Mount: Config.Auth is required")
	case c.Limiter == nil:
		panic("apiweb.Mount: Config.Limiter is required")
	case c.Page == nil:
		panic("apiweb.Mount: Config.Page is required")
	}
	if c.Path == "" {
		c.Path = DefaultPath
	}
	if !strings.HasPrefix(c.Path, "/") || strings.HasPrefix(c.Path, "//") || strings.HasSuffix(c.Path, "/") {
		panic("apiweb.Mount: Config.Path must start with one / and not end with one")
	}
	if c.Log == nil {
		c.Log = slog.Default()
	}
	if c.Recent <= 0 {
		c.Recent = 10 * time.Minute
	}
	if c.CreatesPerHour <= 0 {
		c.CreatesPerHour = 10
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	h := &handler{Config: c}
	// The screens tell the visitor what happened through one-time messages.
	// The site normally mounts web.Flash for all its pages; wrapping these
	// routes as well is harmless and lets them work without that.
	flash := web.Flash(c.Auth.CookiesSecure())
	route := func(method, pattern string, fn http.HandlerFunc) {
		r.Method(method, pattern, flash(c.Auth.RequireLogin(loginPath)(h.person(fn))))
	}
	route(http.MethodGet, c.Path, h.list)
	route(http.MethodPost, c.Path, h.create)
	route(http.MethodPost, c.Path+"/revoke", h.revoke)
	route(http.MethodPost, c.Path+"/revoke-all", h.revokeAll)
}

// person lets a request through only when it comes with a browser session
// of the account's own. A request that proved itself with an access token
// has an account and no session; it may not look at or change the account's
// tokens. Neither may an admin who is using the site as the account: a
// token would outlive the half hour they are allowed.
func (h *handler) person(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if auth.CurrentSession(r.Context()) == nil || auth.IsActing(r.Context()) {
			web.Error(w, r, http.StatusForbidden)
			return
		}
		next(w, r)
	})
}

// recent reports whether the session logged in, or confirmed it is them,
// within Config.Recent.
func (h *handler) recent(r *http.Request) bool {
	sess := auth.CurrentSession(r.Context())
	return sess != nil && h.Now().Sub(sess.AuthAt) <= h.Recent
}

// confirmHref is the address of the confirm screen that returns here.
func (h *handler) confirmHref() string {
	return confirmPath + "?next=" + url.QueryEscape(h.Path)
}

// The choices of how long a token lasts, by the value the form sends.
const (
	expiryDefault = "90"
	expiryNever   = "never"
)

// expiryDays maps the form's choices to days. Zero means the token does not
// expire.
var expiryDays = map[string]int{"30": 30, "90": 90, "365": 365, expiryNever: 0}

// scopeField is the form field name of a scope's checkbox.
func scopeField(name string) string { return "scope." + name }

// tokenRow is one row of the list.
type tokenRow struct {
	ID       string
	Name     string
	Prefix   string
	Scopes   []string
	Created  string
	LastUsed string
	Expires  string
	Expired  bool
}

// scopeChoice is one checkbox of the create form.
type scopeChoice struct {
	Field   string
	Label   string
	Checked bool
}

// view is what the page shows.
type view struct {
	Messages []web.Message
	// Path is where the forms post to.
	Path string
	// Back is the address of the account page, or "" inside a site frame.
	Back   string
	Tokens []tokenRow
	// NeedsConfirm replaces the create form with a link to the confirm
	// screen, at ConfirmHref.
	NeedsConfirm bool
	ConfirmHref  string
	// The create form.
	Error     string
	Name      string
	NameError string
	Scopes    []scopeChoice
	Expires   string
	// New is a token that was just made. It is shown this once.
	New     string
	NewName string
	// Script is the address of the copy button's script, or "".
	Script string
}

// form reads a posted form, refusing oversized bodies.
func form(w http.ResponseWriter, r *http.Request) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxFormBytes)
	if err := r.ParseForm(); err != nil {
		web.Error(w, r, http.StatusBadRequest)
		return false
	}
	return true
}

// redirect sends the browser to a path on this site after a POST.
func redirect(w http.ResponseWriter, r *http.Request, path string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, path, http.StatusSeeOther)
}

// unavailable answers 503 after logging what went wrong.
func (h *handler) unavailable(w http.ResponseWriter, r *http.Request, err error) {
	if !errors.Is(err, context.Canceled) {
		h.Log.Error("token page failed", "path", r.URL.Path, "error", err.Error())
	}
	ratelimit.Unavailable(w, r)
}

// day and minute are how dates and times are written in the list.
const (
	day    = "2 Jan 2006"
	minute = "2 Jan 2006 15:04 UTC"
)

// show renders the page with the changes fn makes to it.
func (h *handler) show(w http.ResponseWriter, r *http.Request, status int, fn func(*view)) {
	ctx := r.Context()
	u := auth.CurrentUser(ctx)
	list, err := h.Tokens.List(ctx, u.ID)
	if err != nil {
		h.unavailable(w, r, err)
		return
	}
	now := h.Now()
	v := view{
		Messages:     web.TakeFlash(w, r),
		Path:         h.Path,
		NeedsConfirm: !h.recent(r),
		ConfirmHref:  h.confirmHref(),
		Expires:      expiryDefault,
	}
	for _, t := range list {
		row := tokenRow{
			ID:      strconv.FormatInt(t.ID, 10),
			Name:    t.Name,
			Prefix:  t.Prefix,
			Scopes:  t.Scopes,
			Created: t.CreatedAt.UTC().Format(day),
			Expired: t.Expired(now),
		}
		if !t.LastUsedAt.IsZero() {
			row.LastUsed = t.LastUsedAt.UTC().Format(minute)
		}
		if !t.ExpiresAt.IsZero() {
			row.Expires = t.ExpiresAt.UTC().Format(day)
		}
		v.Tokens = append(v.Tokens, row)
	}
	for _, sc := range h.Tokens.Scopes() {
		label := sc.Name
		if sc.Description != "" {
			label = ui.T(ctx, "api.tokens.create.scope", sc.Description, sc.Name)
		}
		v.Scopes = append(v.Scopes, scopeChoice{Field: scopeField(sc.Name), Label: label})
	}
	if fn != nil {
		fn(&v)
	}

	title := ui.T(ctx, "api.tokens.title")
	if h.SiteName != "" {
		title += " · " + h.SiteName
	}
	p := h.Page(r, title)
	p.NoIndex = true
	if v.New != "" && p.Assets != nil {
		v.Script = p.Assets.Path(ScriptName)
	}
	var doc templ.Component
	if h.Layout != nil {
		doc = h.Layout(r, p, screen(v))
	} else {
		v.Back = accountPath
		doc = within(plainShell(p), screen(v))
	}
	hd := w.Header()
	hd.Set("Content-Type", "text/html; charset=utf-8")
	// The page is personal, and one answer holds a token.
	hd.Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := doc.Render(ctx, w); err != nil {
		h.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// within returns frame with body as its children.
func within(frame, body templ.Component) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return frame.Render(templ.WithChildren(ctx, body), w)
	})
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	h.show(w, r, http.StatusOK, nil)
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	ctx := r.Context()
	u := auth.CurrentUser(ctx)
	// A token is a way into the account that outlives the session, so
	// making one asks for the same proof as changing the password.
	if !h.recent(r) {
		redirect(w, r, h.confirmHref())
		return
	}
	name := strings.TrimSpace(r.PostFormValue("name"))
	choice := r.PostFormValue("expires")
	// Only the scopes the site offers are fields of the form; anything else
	// that was posted is not looked at.
	var scopes []string
	for _, sc := range h.Tokens.Scopes() {
		if r.PostFormValue(scopeField(sc.Name)) == "1" {
			scopes = append(scopes, sc.Name)
		}
	}
	// again shows the form with what was filled in and what to fix.
	again := func(status int, fix func(*view)) {
		h.show(w, r, status, func(v *view) {
			v.Name = name
			if _, offered := expiryDays[choice]; offered {
				v.Expires = choice
			}
			for i := range v.Scopes {
				for _, sc := range scopes {
					if v.Scopes[i].Field == scopeField(sc) {
						v.Scopes[i].Checked = true
					}
				}
			}
			fix(v)
		})
	}
	days, offered := expiryDays[choice]
	if !offered {
		again(http.StatusUnprocessableEntity, func(v *view) { v.Error = ui.T(ctx, "api.tokens.error.expires") })
		return
	}

	key := strconv.FormatInt(u.ID, 10)
	res, err := h.Limiter.Allow(ctx, "api-token-create", key, h.CreatesPerHour, time.Hour)
	if err != nil {
		h.unavailable(w, r, err)
		return
	}
	if !res.Allowed {
		w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(res.RetryAfter.Seconds())))))
		again(http.StatusTooManyRequests, func(v *view) { v.Error = ui.T(ctx, "api.tokens.error.rate") })
		return
	}
	var expires time.Time
	if days > 0 {
		expires = h.Now().Add(time.Duration(days) * 24 * time.Hour)
	}
	secret, tok, err := h.Tokens.Create(ctx, u.ID, name, scopes, expires)
	if err != nil {
		// A try that made nothing does not count towards the limit.
		if refundErr := h.Limiter.Refund(ctx, "api-token-create", key); refundErr != nil {
			h.Log.Warn("could not give back a rate limit count", "error", refundErr.Error())
		}
	}
	switch {
	case errors.Is(err, api.ErrName):
		again(http.StatusUnprocessableEntity, func(v *view) { v.NameError = ui.T(ctx, "api.tokens.error.name") })
	case errors.Is(err, api.ErrTooMany):
		again(http.StatusUnprocessableEntity, func(v *view) { v.Error = ui.T(ctx, "api.tokens.error.too_many") })
	case errors.Is(err, api.ErrUnknownScope), errors.Is(err, api.ErrExpiry):
		// Neither can come from this form; say so without guessing.
		again(http.StatusUnprocessableEntity, func(v *view) { v.Error = ui.T(ctx, "api.tokens.error.other") })
	case err != nil:
		h.unavailable(w, r, err)
	default:
		// The one time the token is shown: in this answer, and nowhere
		// else. There is no redirect, because a redirect would have to
		// carry the token to the next page in a cookie or an address.
		h.show(w, r, http.StatusOK, func(v *view) { v.New, v.NewName = secret.Reveal(), tok.Name })
	}
}

func (h *handler) revoke(w http.ResponseWriter, r *http.Request) {
	if !form(w, r) {
		return
	}
	ctx := r.Context()
	id, err := strconv.ParseInt(r.PostFormValue("id"), 10, 64)
	if err == nil {
		err = h.Tokens.Revoke(ctx, auth.CurrentUser(ctx).ID, id)
	} else {
		err = api.ErrNotFound
	}
	switch {
	case errors.Is(err, api.ErrNotFound):
		// Not this account's, already revoked, or never there: one answer.
		web.Notify(w, r, web.KindNotice, ui.T(ctx, "api.tokens.notice.gone"))
	case err != nil:
		h.unavailable(w, r, err)
		return
	default:
		web.Notify(w, r, web.KindSuccess, ui.T(ctx, "api.tokens.notice.revoked"))
	}
	redirect(w, r, h.Path)
}

func (h *handler) revokeAll(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if _, err := h.Tokens.RevokeAll(ctx, auth.CurrentUser(ctx).ID); err != nil {
		h.unavailable(w, r, err)
		return
	}
	web.Notify(w, r, web.KindSuccess, ui.T(ctx, "api.tokens.notice.revoked_all"))
	redirect(w, r, h.Path)
}
