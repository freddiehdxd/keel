package ui

import (
	"bytes"
	"context"
	"net/http"
	"strconv"

	"github.com/freddiehdxd/keel/web"
)

// BadgeKind is the meaning of a badge.
type BadgeKind string

// Badge kinds.
const (
	// BadgeNeutral is a plain label.
	BadgeNeutral BadgeKind = "neutral"
	// BadgeSuccess marks something that is done or healthy.
	BadgeSuccess BadgeKind = "success"
	// BadgeWarning marks something that needs attention soon.
	BadgeWarning BadgeKind = "warning"
	// BadgeDanger marks something that failed or is blocked.
	BadgeDanger BadgeKind = "danger"
	// BadgeNotice marks something new or in progress.
	BadgeNotice BadgeKind = "notice"
)

// badgeClass returns the classes for a badge.
func badgeClass(kind BadgeKind) string {
	base := "inline-flex items-center gap-1 rounded-full border px-2 py-0.5 text-xs font-medium whitespace-nowrap "
	switch kind {
	case BadgeSuccess:
		return base + "border-success-line bg-success-surface text-success"
	case BadgeWarning:
		return base + "border-warning-line bg-warning-surface text-warning"
	case BadgeDanger:
		return base + "border-danger-line bg-danger-surface text-danger"
	case BadgeNotice:
		return base + "border-notice-line bg-notice-surface text-link"
	}
	return base + "border-line bg-surface-sunken text-ink-muted"
}

// alertKindOf returns the alert kind for a message kind.
func alertKindOf(kind web.MessageKind) AlertKind {
	switch kind {
	case web.KindSuccess:
		return AlertSuccess
	case web.KindWarning:
		return AlertWarning
	case web.KindError:
		return AlertError
	}
	return AlertNotice
}

// EmptyProps describes an empty state: what a list shows when it has nothing
// in it. The component's children are the one action that fills it.
type EmptyProps struct {
	// Title says what is missing, such as "No videos yet".
	Title string
	// Body says what to do about it, in one sentence.
	Body string
	// Icon is drawn above the title. The zero value is IconInbox.
	Icon IconName
}

// icon returns the icon to draw.
func (p EmptyProps) icon() IconName {
	if p.Icon == "" {
		return IconInbox
	}
	return p.Icon
}

// ErrorProps describes an error page.
type ErrorProps struct {
	// Status is the HTTP status, shown small above the title.
	Status int
	// Title names the problem.
	Title string
	// Body says what happened and what to do, in a sentence or two.
	Body string
	// HomeHref is where the way-back button leads. Empty means "/".
	HomeHref string
	// HomeLabel is the button's text. Empty means Keel's default.
	HomeLabel string
}

// status returns the status as text.
func (p ErrorProps) status() string { return strconv.Itoa(p.Status) }

// homeHref returns where the button leads.
func (p ErrorProps) homeHref() string {
	if p.HomeHref == "" {
		return "/"
	}
	return p.HomeHref
}

// homeLabel returns the button's text.
func (p ErrorProps) homeLabel(ctx context.Context) string {
	if p.HomeLabel == "" {
		return T(ctx, "ui.error.home")
	}
	return p.HomeLabel
}

// ErrorFor returns Keel's words for an HTTP status, in the language of ctx:
// a title and a sentence. Statuses Keel has no words for get a general
// message.
func ErrorFor(ctx context.Context, status int) ErrorProps {
	key := "ui.error." + strconv.Itoa(status)
	if !HasMessage("en", key+".title") {
		key = "ui.error.other"
	}
	return ErrorProps{Status: status, Title: T(ctx, key+".title"), Body: T(ctx, key+".body")}
}

// ErrorPages returns the error pages for web.Errors, built from ErrorPage.
// page returns the site's layout settings for a page with the given title,
// the same function a site passes to authweb. Every refusal Keel makes, and
// every web.Error a handler calls, then shows as a full page in the site's
// look, and as a toast on an htmx request.
//
// The page is deliberately bare: no navigation, nothing that needs the
// database or the session, so it can still be shown when those are what
// failed. A site that wants more builds its own web.ErrorPages from ErrorFor
// and ErrorPage.
func ErrorPages(page func(r *http.Request, title string) Page) web.ErrorPages {
	return web.ErrorPages{
		Page: func(w http.ResponseWriter, r *http.Request, status int) {
			props := ErrorFor(r.Context(), status)
			p := page(r, props.Title)
			if p.Assets == nil {
				// Base needs assets even for the minimal error page.
				http.Error(w, props.Body, status)
				return
			}
			p.NoIndex = true
			p.Canonical = ""
			p.Messages = nil
			// Render first, write second: a layout that fails must not
			// leave half a page. web.Error turns the panic into plain text.
			var buf bytes.Buffer
			if err := errorDocument(p, props).Render(r.Context(), &buf); err != nil {
				panic(err)
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(status)
			_, _ = w.Write(buf.Bytes())
		},
		Text: func(r *http.Request, status int) string {
			return ErrorFor(r.Context(), status).Body
		},
	}
}
