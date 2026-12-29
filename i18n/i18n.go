// Package i18n lets a site be read in more than one language.
//
// The words themselves live in the message catalogs that ui.T reads. This
// package adds what a site needs around them:
//
//   - New describes the languages a site offers.
//   - Localize is the middleware that reads the language from the start of
//     the address (/es/pricing), takes it off so that routing sees /pricing,
//     and sets the language for ui.T. The default language has no prefix.
//   - Path writes a link in the language of the page it is on.
//   - Page and Alternates tell search engines which pages are translations
//     of each other.
//   - Switcher lets the visitor change language, and Hint offers the
//     language their browser asks for. Nobody is moved to another language
//     unasked.
//   - Date, DateTime, Number, Money and Duration write values the way the
//     language writes them. Their words come from the catalogs, so adding a
//     language is adding a catalog.
//
// Spanish catalogs for Keel's own screens ship with each package. A site
// that offers another language registers the same keys for it; CheckCatalog
// lists what is missing.
package i18n

import (
	"regexp"
	"strings"

	"github.com/freddiehdxd/keel/ui"
)

// Options describes the languages a site offers.
type Options struct {
	// Default is the language of addresses without a prefix. Empty means
	// ui.DefaultLang, English.
	Default string
	// Languages are the languages the site offers, as language tags: "en",
	// "es", "pt-BR". The order is the order of the switcher. The default
	// language is added at the front when it is missing.
	Languages []string
	// Names are what each language calls itself, for the switcher:
	// {"en": "English", "es": "Español"}. A language without a name is
	// shown by its tag.
	Names map[string]string
	// Locales are the Open Graph locales of the languages, for link
	// previews: {"en": "en_GB", "es": "es_MX"}. A tag that names a country
	// ("pt-BR") needs no entry.
	Locales map[string]string
	// Skip lists paths that have no language versions, in addition to
	// DefaultSkip: "/api/", "/uploads". An entry covers the path itself
	// and everything under it. Localize leaves these paths alone and Path
	// never puts a language in front of them.
	Skip []string
	// Secure marks the cookie that remembers the visitor's choice as
	// HTTPS-only. Set it to web.SiteConfig.Secure().
	Secure bool
}

// DefaultSkip lists the paths of Keel's own that have no language versions:
// static files, the health checks, the metrics, the development tools and
// the files search engines fetch by a fixed name.
var DefaultSkip = []string{
	"/static/", "/healthz", "/readyz", "/metrics", "/dev/",
	"/robots.txt", "/sitemap.xml", "/favicon.ico", "/.well-known/",
}

// tagPattern is what a language tag must look like: a language, then an
// optional script, then an optional country or region. It is strict because
// a tag becomes part of every address.
var tagPattern = regexp.MustCompile(`^[a-z]{2,3}(-[A-Z][a-z]{3})?(-([A-Z]{2}|[0-9]{3}))?$`)

// ogLocalePattern is what an Open Graph locale must look like: "es_MX".
var ogLocalePattern = regexp.MustCompile(`^[a-z]{2,3}_([A-Z]{2}|[0-9]{3})$`)

// Bundle is the set of languages a site offers. Make one with New at
// startup and share it; it does not change afterwards.
type Bundle struct {
	def      string
	langs    []string
	prefix   map[string]string // language tag -> address prefix, "pt-BR" -> "pt-br"
	byPrefix map[string]string // address prefix -> language tag
	names    map[string]string
	locales  map[string]string
	skip     []string
	secure   bool
}

// New returns the Bundle for a site. It panics when the options cannot be
// right, such as a language tag that is not one, so that a mistake stops the
// site at startup and not on a visitor's request.
func New(o Options) *Bundle {
	b := &Bundle{
		def:      o.Default,
		prefix:   map[string]string{},
		byPrefix: map[string]string{},
		names:    map[string]string{},
		locales:  map[string]string{},
		secure:   o.Secure,
	}
	if b.def == "" {
		b.def = ui.DefaultLang
	}
	langs := o.Languages
	listed := false
	for _, l := range langs {
		listed = listed || l == b.def
	}
	if !listed {
		langs = append([]string{b.def}, langs...)
	}
	for _, l := range langs {
		if !tagPattern.MatchString(l) {
			panic("i18n.New: " + quote(l) + " is not a language tag such as \"es\" or \"pt-BR\"")
		}
		p := strings.ToLower(l)
		if _, dup := b.byPrefix[p]; dup {
			panic("i18n.New: the language " + quote(l) + " is listed twice")
		}
		b.langs = append(b.langs, l)
		b.prefix[l] = p
		b.byPrefix[p] = l
	}
	for l, name := range o.Names {
		if !b.Has(l) {
			panic("i18n.New: there is a name for " + quote(l) + ", which is not one of the languages")
		}
		if name != "" {
			b.names[l] = name
		}
	}
	for _, l := range b.langs {
		// "pt-BR" and "zh-Hant-TW" say their country themselves.
		if i := strings.LastIndexByte(l, '-'); i > 0 && len(l)-i == 3 {
			b.locales[l] = l[:strings.IndexByte(l, '-')] + "_" + l[i+1:]
		}
	}
	for l, locale := range o.Locales {
		if !b.Has(l) {
			panic("i18n.New: there is a locale for " + quote(l) + ", which is not one of the languages")
		}
		if !ogLocalePattern.MatchString(locale) {
			panic("i18n.New: the locale " + quote(locale) + " must look like \"es_MX\"")
		}
		b.locales[l] = locale
	}
	for _, s := range append(append([]string{}, DefaultSkip...), o.Skip...) {
		entry := strings.TrimRight(s, "/")
		if !plain(s) || entry == "" || strings.Contains(s, "//") {
			panic("i18n.New: the skipped path " + quote(s) + " must start with one slash and name a path")
		}
		first, _, _ := strings.Cut(entry[1:], "/")
		if _, clash := b.byPrefix[first]; clash {
			panic("i18n.New: the skipped path " + quote(s) + " starts like the language " + quote(first))
		}
		b.skip = append(b.skip, entry)
	}
	return b
}

// quote puts a value in an error message without letting it be mistaken for
// part of the sentence.
func quote(s string) string {
	if len(s) > 40 {
		s = s[:40] + "..."
	}
	return `"` + s + `"`
}

// Default returns the language of addresses without a prefix.
func (b *Bundle) Default() string { return b.def }

// Languages returns the languages the site offers, the default included, in
// the order they were listed.
func (b *Bundle) Languages() []string { return append([]string(nil), b.langs...) }

// Has reports whether lang is one of the site's languages.
func (b *Bundle) Has(lang string) bool {
	_, ok := b.prefix[lang]
	return ok
}

// Name returns what a language calls itself, such as "Español", or its tag
// when the site gave no name.
func (b *Bundle) Name(lang string) string {
	if name, ok := b.names[lang]; ok {
		return name
	}
	return lang
}

// Locale returns the Open Graph locale of a language, such as "es_MX", or
// "" when the site gave none and the tag names no country.
func (b *Bundle) Locale(lang string) string { return b.locales[lang] }

// plain reports whether p is a path on this site: it starts with exactly
// one slash. Anything else is a full address, an address without a scheme
// ("//other.example"), a relative path or a fragment, and is never given a
// language. A backslash after the slash counts as a second slash, because
// browsers read it as one.
func plain(p string) bool {
	return len(p) > 0 && p[0] == '/' && (len(p) == 1 || (p[1] != '/' && p[1] != '\\'))
}

// skipped reports whether path has no language versions.
func (b *Bundle) skipped(path string) bool {
	for _, s := range b.skip {
		if path == s || (len(path) > len(s) && path[len(s)] == '/' && path[:len(s)] == s) {
			return true
		}
	}
	return false
}

// cut splits the language off the front of a path: "/es/pricing" gives
// "es" and "/pricing", and "/es" gives "es" and "/". Only the site's own
// languages, written exactly as its addresses write them, count.
func (b *Bundle) cut(path string) (lang, rest string, ok bool) {
	if len(path) < 2 || path[0] != '/' {
		return "", path, false
	}
	first, _, _ := strings.Cut(path[1:], "/")
	lang, ok = b.byPrefix[first]
	if !ok {
		return "", path, false
	}
	rest = path[1+len(first):]
	if rest == "" {
		rest = "/"
	}
	return lang, rest, true
}

// splitTail separates a path from the query and fragment after it.
func splitTail(path string) (p, tail string) {
	if i := strings.IndexAny(path, "?#"); i >= 0 {
		return path[:i], path[i:]
	}
	return path, ""
}

// PathFor returns the address of a page in a language: PathFor("es",
// "/pricing") is "/es/pricing", and the default language has no prefix. A
// query string or fragment is kept. A path that already names one of the
// site's languages is moved to the one asked for, so the result of Original
// can be passed in.
//
// A path with no language versions (Options.Skip), and anything that is not
// a path on this site, such as a full address, comes back unchanged. So
// does every path when lang is not one of the site's languages, apart from
// losing the language it named.
func (b *Bundle) PathFor(lang, path string) string {
	if path == "" {
		path = "/"
	}
	if !plain(path) {
		return path
	}
	p, tail := splitTail(path)
	if _, rest, ok := b.cut(p); ok && plain(rest) {
		p = rest
	}
	prefix, ok := b.prefix[lang]
	if !ok || lang == b.def || b.skipped(p) {
		return p + tail
	}
	if p == "/" {
		return "/" + prefix + "/" + tail
	}
	return "/" + prefix + p + tail
}
