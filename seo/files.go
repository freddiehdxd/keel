package seo

import (
	"bytes"
	"context"
	"encoding/xml"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/web"
)

// Entry is one page in the sitemap.
type Entry struct {
	// Path is the page's path on the site, such as "/pricing".
	Path string
	// LastMod is when the page last changed; the zero time leaves it out.
	LastMod time.Time
}

// MaxSitemapEntries is the most pages one sitemap file may list.
const MaxSitemapEntries = 50000

// fileCache is how long robots.txt and sitemap.xml may be cached.
const fileCache = "public, max-age=3600"

// urlset is the root element of a sitemap.
type urlset struct {
	XMLName xml.Name     `xml:"urlset"`
	NS      string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

// sitemapURL is one page in a sitemap.
type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

// SitemapHandler serves sitemap.xml. list returns the site's pages; it is
// called on each request, and the answer may be cached for an hour.
//
// One file holds at most MaxSitemapEntries pages. If list returns more, the
// first MaxSitemapEntries are served and an error is logged. A failure in
// list is logged and answered with a 500. A site that must not be indexed
// (Site.NoIndex) serves an empty sitemap without calling list.
func SitemapHandler(site Site, log *slog.Logger, list func(context.Context) ([]Entry, error)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var entries []Entry
		if !site.NoIndex {
			var err error
			if entries, err = list(r.Context()); err != nil {
				log.ErrorContext(r.Context(), "sitemap: listing pages failed", slog.Any("err", err))
				web.Error(w, r, http.StatusInternalServerError)
				return
			}
		}
		if len(entries) > MaxSitemapEntries {
			log.ErrorContext(r.Context(), "sitemap: more pages than one file may list; the rest are left out",
				slog.Int("pages", len(entries)), slog.Int("limit", MaxSitemapEntries))
			entries = entries[:MaxSitemapEntries]
		}
		doc := urlset{NS: "http://www.sitemaps.org/schemas/sitemap/0.9", URLs: make([]sitemapURL, 0, len(entries))}
		for _, e := range entries {
			u := sitemapURL{Loc: site.Abs(e.Path)}
			if !e.LastMod.IsZero() {
				u.LastMod = e.LastMod.UTC().Format("2006-01-02")
			}
			doc.URLs = append(doc.URLs, u)
		}
		var b bytes.Buffer
		b.WriteString(xml.Header)
		if err := xml.NewEncoder(&b).Encode(doc); err != nil {
			log.ErrorContext(r.Context(), "sitemap: encoding failed", slog.Any("err", err))
			web.Error(w, r, http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/xml; charset=utf-8")
		w.Header().Set("Cache-Control", fileCache)
		_, _ = w.Write(b.Bytes())
	})
}

// RobotsHandler serves robots.txt: every crawler may read everything except
// the paths in disallow, and the sitemap is at /sitemap.xml. A site that
// must not be indexed (Site.NoIndex) disallows everything.
//
// Do not list a page here to keep it out of search results: a crawler that
// may not fetch a page never sees its noindex tag. Use Meta.NoIndex for
// that, and this list for paths that are a waste of a crawler's time.
func RobotsHandler(site Site, disallow ...string) http.Handler {
	var b strings.Builder
	b.WriteString("User-agent: *\n")
	switch {
	case site.NoIndex:
		b.WriteString("Disallow: /\n")
	case len(disallow) == 0:
		b.WriteString("Disallow:\n")
	default:
		for _, path := range disallow {
			// One rule per line: a line break inside a path would add a rule.
			b.WriteString("Disallow: " + strings.Join(strings.Fields(path), " ") + "\n")
		}
	}
	if !site.NoIndex {
		b.WriteString("\nSitemap: " + site.Abs("/sitemap.xml") + "\n")
	}
	body := b.String()
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Header().Set("Cache-Control", fileCache)
		_, _ = w.Write([]byte(body))
	})
}
