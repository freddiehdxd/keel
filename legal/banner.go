package legal

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// attrs are the attributes of the <keel-consent> element: everything the
// script needs to know, rendered by the server, so the script holds no
// settings and no wording of its own.
func (c *Consents) attrs() templ.Attributes {
	a := templ.Attributes{
		"class":   "block",
		"version": c.version,
		"cookie":  CookieName,
		"max-age": strconv.Itoa(int(c.maxAge / time.Second)),
	}
	if c.opts.Secure {
		a["secure"] = true
	}
	if c.opts.Reload {
		a["reload"] = true
	}
	if c.opts.Endpoint != "" {
		a["endpoint"] = c.opts.Endpoint
	}
	return a
}

// scriptSrc is the address of the banner's script.
func (c *Consents) scriptSrc() string {
	if c.opts.Assets == nil {
		panic("legal: Options.Assets is needed to render the banner")
	}
	return c.opts.Assets.Path(ScriptName)
}

// nonceAttrs are the attributes of a script tag: the nonce the page's
// Content Security Policy asks for, when there is one.
func nonceAttrs(ctx context.Context) templ.Attributes {
	if nonce := web.Nonce(ctx); nonce != "" {
		return templ.Attributes{"nonce": nonce}
	}
	return nil
}

// scriptOnce makes the banner's script tag appear once on a page.
var scriptOnce = templ.NewOnceHandle()

// updatedParts splits the "last updated" message around the date, so that
// the date can be written as a <time> element.
func updatedParts(ctx context.Context, t time.Time) (before, date, after string) {
	before, after, found := strings.Cut(ui.T(ctx, "legal.updated"), "{date}")
	if !found {
		return before + " ", i18n.Date(ctx, t), ""
	}
	return before, i18n.Date(ctx, t), after
}

const (
	// answerClass is the look of "Necessary only" and of "Accept all".
	// They share it on purpose: refusing must be as easy as accepting.
	answerClassKind = ui.ButtonSecondary
	// boxClass is the look of a category's checkbox. It matches ui.Checkbox.
	boxClass = "mt-0.5 size-4 shrink-0 cursor-pointer rounded-sm border border-control-line bg-surface-raised accent-accent " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus disabled:cursor-not-allowed disabled:opacity-60"
	// closeClass is the look of the banner's close button.
	closeClass = "-m-2 inline-flex shrink-0 cursor-pointer items-center justify-center rounded-control p-2 text-ink-muted transition-colors hover:bg-surface-sunken hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
	// textLinkClass is the look of a link inside the banner's text, and of
	// the settings link.
	textLinkClass = "cursor-pointer font-medium text-link underline underline-offset-4 focus-visible:rounded-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
)
