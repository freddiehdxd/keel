// Package seo describes a page to search engines and to sites that show link
// previews: the head tags (title, description, canonical address, Open Graph,
// Twitter card, JSON-LD), and the sitemap.xml and robots.txt files.
//
// ui.Base renders Head for every page, because ui.Page embeds Meta. A site
// with its own layout calls Head inside its <head>.
package seo

import (
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// Image is a picture shown with a link to the page.
type Image struct {
	// URL is the absolute address of the image.
	URL string
	// Width and Height are its size in pixels; zero leaves them out.
	Width, Height int
	// Alt describes the image for people who cannot see it.
	Alt string
}

// Alternate is the address of the same page in another language. Head
// writes each one as a <link rel="alternate" hreflang="..."> tag, which is
// how search engines learn that the pages are translations of each other
// and which one to show to whom.
type Alternate struct {
	// Lang is the language of that version: a language tag such as "es" or
	// "pt-BR", or DefaultAlternate for the version to show when none of
	// the listed languages fits the visitor.
	Lang string
	// URL is the absolute address of that version.
	URL string
}

// DefaultAlternate is the Lang of the version shown to visitors whose
// language is not listed.
const DefaultAlternate = "x-default"

// hreflangPattern is what an Alternate's Lang must look like.
var hreflangPattern = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)

// localePattern is what an Open Graph locale alternate must look like:
// "es_MX".
var localePattern = regexp.MustCompile(`^[A-Za-z]{2,3}(_[A-Za-z0-9]{2,4})?$`)

// Meta describes one page for Head. Every field is optional except Title; an
// empty field leaves its tags out.
type Meta struct {
	// Title is the document title, as shown in the browser tab and in
	// search results.
	Title string
	// Description is one or two sentences about the page.
	Description string
	// Canonical is the one absolute address this page should be known by.
	// Site.Page fills it in.
	Canonical string
	// NoIndex asks search engines not to index the page. Account screens
	// set it.
	NoIndex bool
	// Type is the Open Graph type: "website" (the default) or "article".
	Type string
	// Image is the picture for link previews.
	Image Image
	// SiteName is the name of the whole site.
	SiteName string
	// Locale is the page's language and region in Open Graph form, such as
	// "en_GB".
	Locale string
	// LocaleAlternates are the Open Graph locales of the page's other
	// language versions, such as "es_MX". They are used only when Locale
	// is set.
	LocaleAlternates []string
	// Alternates are the addresses of this page in every language the site
	// offers, this page's own language included, and usually one for
	// DefaultAlternate. The i18n package fills them in. They are left out
	// of a page marked NoIndex, which search engines do not list anyway.
	Alternates []Alternate
	// TwitterSite is the site's handle, such as "@example".
	TwitterSite string
	// Published and Modified are when an article first appeared and last
	// changed. They are used only when Type is "article".
	Published, Modified time.Time
	// JSONLD holds structured data: each value is written as one JSON-LD
	// block. Use the builders in this package (Organization, WebSite,
	// Article, BreadcrumbList) or any value that encodes to JSON.
	JSONLD []any
}

// ogType returns the Open Graph type.
func (m Meta) ogType() string {
	if m.Type == "" {
		return "website"
	}
	return m.Type
}

// article reports whether the page is an article.
func (m Meta) article() bool { return m.Type == "article" }

// twitterCard returns the card style: the large one needs a picture.
func (m Meta) twitterCard() string {
	if webAddress(m.Image.URL) != "" {
		return "summary_large_image"
	}
	return "summary"
}

// webAddress returns u when it is an http or https address, and "" for
// anything else, so that a javascript: or data: address is never written
// into a page.
func webAddress(u string) string {
	if strings.HasPrefix(u, "https://") || strings.HasPrefix(u, "http://") {
		return u
	}
	return ""
}

// alternates returns the language versions worth writing: none for a page
// that is kept out of search engines, and otherwise the ones with a
// well-formed language and an http or https address.
func (m Meta) alternates() []Alternate {
	if m.NoIndex {
		return nil
	}
	var out []Alternate
	for _, a := range m.Alternates {
		if webAddress(a.URL) == "" {
			continue
		}
		if a.Lang == DefaultAlternate || hreflangPattern.MatchString(a.Lang) {
			out = append(out, a)
		}
	}
	return out
}

// localeAlternates returns the well-formed locales of the other language
// versions. Without a locale of its own the page names none.
func (m Meta) localeAlternates() []string {
	if m.Locale == "" {
		return nil
	}
	var out []string
	for _, l := range m.LocaleAlternates {
		if localePattern.MatchString(l) {
			out = append(out, l)
		}
	}
	return out
}

// stamp formats a time for the article tags.
func stamp(t time.Time) string { return t.UTC().Format(time.RFC3339) }

// Config holds the one setting of this package.
type Config struct {
	// NoIndex says the whole site must stay out of search engines.
	NoIndex bool
}

// LoadConfig reads SITE_NOINDEX. Only a production site is ever indexable:
// in development and test NoIndex is always true. A staging copy runs as
// production, so it sets SITE_NOINDEX=true.
func LoadConfig(l *config.Loader, env config.Env) Config {
	off := l.Bool("SITE_NOINDEX", config.Default("false"))
	return Config{NoIndex: off || env != config.Production}
}

// Site holds what is the same on every page of a site.
type Site struct {
	// Name is the site's name.
	Name string
	// URL is the site's public address (web.SiteConfig.URL).
	URL *url.URL
	// Locale is the default Open Graph locale, such as "en_GB".
	Locale string
	// TwitterSite is the site's handle, such as "@example".
	TwitterSite string
	// Image is the default picture for link previews.
	Image Image
	// NoIndex keeps the whole site out of search engines: every page is
	// marked noindex, robots.txt disallows everything and the sitemap is
	// empty. Set it from Config.NoIndex.
	NoIndex bool
}

// Abs returns the absolute address of a path on the site. A path that is
// already an http or https address is returned as it is. A query string in
// the path is kept; the path itself is escaped.
func (s Site) Abs(path string) string {
	if webAddress(path) != "" {
		return path
	}
	path, query, hasQuery := strings.Cut(path, "?")
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	out := s.URL.Scheme + "://" + s.URL.Host + (&url.URL{Path: path}).EscapedPath()
	if hasQuery {
		out += "?" + query
	}
	return out
}

// Page returns the Meta for the page at path, with the site's defaults and
// the canonical address filled in. Pass the path without its query string
// (r.URL.Path), so that tracking parameters never create a second address
// for the same page; add a query only when it selects different content.
func (s Site) Page(path, title, description string) Meta {
	return Meta{
		Title:       title,
		Description: description,
		Canonical:   s.Abs(path),
		NoIndex:     s.NoIndex,
		Image:       s.Image,
		SiteName:    s.Name,
		Locale:      s.Locale,
		TwitterSite: s.TwitterSite,
	}
}
