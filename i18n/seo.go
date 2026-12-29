package i18n

import (
	"context"
	"net/url"

	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
)

// Alternates lists the address of a page in every language the site offers,
// and once more as seo.DefaultAlternate, pointing at the default language:
// the version for visitors whose language is not offered. base is the
// site's public address (web.SiteConfig.URL or seo.Site.URL) and path is the
// page's path, with or without a language.
//
// Put the result in seo.Meta.Alternates, or use Page, which does. A site
// with one language, and a path with no language versions, have none.
func (b *Bundle) Alternates(base *url.URL, path string) []seo.Alternate {
	if len(b.langs) < 2 || base == nil {
		return nil
	}
	plainPath := b.PathFor(b.def, path)
	if p, _ := splitTail(plainPath); !plain(p) || b.skipped(p) {
		return nil
	}
	site := seo.Site{URL: base}
	out := make([]seo.Alternate, 0, len(b.langs)+1)
	for _, lang := range b.langs {
		out = append(out, seo.Alternate{Lang: lang, URL: site.Abs(b.PathFor(lang, path))})
	}
	return append(out, seo.Alternate{Lang: seo.DefaultAlternate, URL: site.Abs(plainPath)})
}

// Page is seo.Site.Page for a site with languages. It returns the head tags
// for the page at path in the language of ctx: the canonical address is
// that language's address, the alternates list every language, and the
// Open Graph locale is the language's (Options.Locales), with the other
// languages' locales as its alternates.
//
// Pass the path routing saw (r.URL.Path) or the one the visitor asked for
// (Original); both give the same result.
func (b *Bundle) Page(ctx context.Context, site seo.Site, path, title, description string) seo.Meta {
	lang := ui.Lang(ctx)
	if !b.Has(lang) {
		lang = b.def
	}
	m := site.Page(b.PathFor(lang, path), title, description)
	m.Alternates = b.Alternates(site.URL, path)
	if locale := b.locales[lang]; locale != "" {
		m.Locale = locale
	} else if lang != b.def {
		// The site's own locale describes its default language.
		m.Locale = ""
	}
	if m.Locale != "" {
		for _, other := range b.langs {
			if locale := b.locales[other]; other != lang && locale != "" {
				m.LocaleAlternates = append(m.LocaleAlternates, locale)
			}
		}
	}
	return m
}

// Sitemap lists every language's address of each page, for
// seo.SitemapHandler: give it the site's pages once, without languages. A
// page with no language versions is listed once.
func (b *Bundle) Sitemap(entries []seo.Entry) []seo.Entry {
	out := make([]seo.Entry, 0, len(entries)*len(b.langs))
	for _, e := range entries {
		seen := ""
		for i, lang := range b.langs {
			to := e
			to.Path = b.PathFor(lang, e.Path)
			if i > 0 && to.Path == seen {
				continue
			}
			if i == 0 {
				seen = to.Path
			}
			out = append(out, to)
		}
	}
	return out
}
