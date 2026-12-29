package i18n

import (
	"context"
	"net/url"
	"strings"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/ui"
)

// SwitcherProps describes a language switcher.
type SwitcherProps struct {
	// ID is the id of the menu's list. Default "language". Set it when a
	// page has two switchers.
	ID string
	// Inline shows the languages as a row of links, for a footer, instead
	// of a menu.
	Inline bool
	// AlignEnd lines the menu up with the button's right edge. Use it for
	// a switcher at the right of the page.
	AlignEnd bool
}

// langLink is one language in the switcher.
type langLink struct {
	// Lang is the language tag.
	Lang string
	// Name is what the language calls itself.
	Name string
	// Href is the address of the page being read, in this language.
	Href string
	// Current marks the language being read.
	Current bool
}

// attrs are the attributes every switcher link shares. lang and hreflang
// say what language the link's text and its target are in. Boosting is off
// because a change of language changes the whole document, starting with
// the lang attribute of <html>, and a boosted link only swaps the body.
func (l langLink) attrs() templ.Attributes {
	a := templ.Attributes{"lang": l.Lang, "hreflang": l.Lang, "hx-boost": "false"}
	if l.Current {
		a["aria-current"] = "true"
	}
	return a
}

// switchTo returns the address of the page being read in another language,
// marked as the visitor's choice. The page's own query string is kept.
func (st *state) switchTo(lang string) string {
	var kept []string
	for _, pair := range strings.Split(st.query, "&") {
		key, _, _ := strings.Cut(pair, "=")
		if k, err := url.QueryUnescape(key); pair != "" && (err != nil || k != ChoiceParam) {
			kept = append(kept, pair)
		}
	}
	kept = append(kept, ChoiceParam+"="+url.QueryEscape(lang))
	// The path is kept as it was sent, so that an encoded slash in it
	// stays one.
	return st.bundle.PathFor(lang, st.escaped) + "?" + strings.Join(kept, "&")
}

// switcherView is what the switcher shows.
type switcherView struct {
	id      string
	label   string
	current langLink
	links   []langLink
}

// newSwitcherView works out the switcher for the request. It has no links
// when the request did not pass through Localize or the site has one
// language.
func newSwitcherView(ctx context.Context, p SwitcherProps) switcherView {
	v := switcherView{id: p.ID}
	if v.id == "" {
		v.id = "language"
	}
	st := stateOf(ctx)
	if st == nil || len(st.bundle.langs) < 2 {
		return v
	}
	lang := ui.Lang(ctx)
	for _, l := range st.bundle.langs {
		link := langLink{Lang: l, Name: st.bundle.Name(l), Href: st.switchTo(l), Current: l == lang}
		if link.Current {
			v.current = link
		}
		v.links = append(v.links, link)
	}
	v.label = ui.T(ctx, "i18n.switcher.label") + ": " + v.current.Name
	return v
}

// hintView is what the language hint shows.
type hintView struct {
	// lang is the language offered, or "" when there is nothing to offer.
	lang string
	// text and action are written in the language offered.
	text, action string
	// go and stay are the addresses that choose the offered language and
	// the language of the page.
	move, stay string
}

// newHintView works out the hint for the request.
func newHintView(ctx context.Context) hintView {
	st := stateOf(ctx)
	if st == nil {
		return hintView{}
	}
	lang := st.bundle.suggest(ctx, st.accept, st.chosen)
	if lang == "" {
		return hintView{}
	}
	offered := ui.WithLang(ctx, lang)
	return hintView{
		lang:   lang,
		text:   ui.T(offered, "i18n.hint.text"),
		action: ui.T(offered, "i18n.hint.action"),
		move:   st.switchTo(lang),
		stay:   st.switchTo(ui.Lang(ctx)),
	}
}

const (
	// menuItemClass is the look of a language in the menu. It matches the
	// items of ui.Menu.
	menuItemClass = "flex w-full cursor-pointer items-center gap-2 rounded-sm px-3 py-2 text-left text-sm text-ink transition-colors hover:bg-surface-sunken " +
		"focus-visible:bg-surface-sunken focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-focus aria-[current=true]:font-semibold"
	// inlineLinkClass is the look of a language in the row of links. It
	// matches the links of ui.Footer.
	inlineLinkClass = "rounded-sm text-sm text-ink-muted transition-colors hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-focus aria-[current=true]:font-medium aria-[current=true]:text-ink"
	// hintLinkClass is the look of the link in the language hint.
	hintLinkClass = "font-medium text-link underline underline-offset-4 focus-visible:rounded-sm focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
	// hintCloseClass is the look of the hint's dismiss link.
	hintCloseClass = "inline-flex shrink-0 items-center justify-center rounded-control p-1 text-ink-muted transition-colors hover:bg-surface-sunken hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus"
)
