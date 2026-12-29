package seo

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"log/slog"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// head renders the head tags for m.
func head(t *testing.T, m Meta) string {
	t.Helper()
	var b bytes.Buffer
	if err := Head(m).Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

// testSite returns a site at https://example.com.
func testSite(t *testing.T) Site {
	t.Helper()
	u, err := url.Parse("https://example.com")
	if err != nil {
		t.Fatal(err)
	}
	return Site{Name: "Example", URL: u, Locale: "en_GB", TwitterSite: "@example",
		Image: Image{URL: "https://example.com/static/share.png", Width: 1200, Height: 630, Alt: "Example"}}
}

func TestHeadWithEverything(t *testing.T) {
	m := Meta{
		Title:       "Pricing · Example",
		Description: "What it costs.",
		Canonical:   "https://example.com/pricing",
		Type:        "article",
		Image:       Image{URL: "https://example.com/p.png", Width: 1200, Height: 630, Alt: "A price list"},
		SiteName:    "Example",
		Locale:      "en_GB",
		TwitterSite: "@example",
		Published:   time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC),
		Modified:    time.Date(2026, 4, 5, 6, 7, 8, 0, time.UTC),
		JSONLD:      []any{WebSite("Example", "https://example.com")},
	}
	out := head(t, m)
	for _, want := range []string{
		`<title>Pricing · Example</title>`,
		`<meta name="description" content="What it costs.">`,
		`<link rel="canonical" href="https://example.com/pricing">`,
		`<meta property="og:type" content="article">`,
		`<meta property="og:title" content="Pricing · Example">`,
		`<meta property="og:description" content="What it costs.">`,
		`<meta property="og:url" content="https://example.com/pricing">`,
		`<meta property="og:site_name" content="Example">`,
		`<meta property="og:locale" content="en_GB">`,
		`<meta property="og:image" content="https://example.com/p.png">`,
		`<meta property="og:image:width" content="1200">`,
		`<meta property="og:image:height" content="630">`,
		`<meta property="og:image:alt" content="A price list">`,
		`<meta property="article:published_time" content="2026-03-04T05:06:07Z">`,
		`<meta property="article:modified_time" content="2026-04-05T06:07:08Z">`,
		`<meta name="twitter:card" content="summary_large_image">`,
		`<meta name="twitter:site" content="@example">`,
		`<script type="application/ld+json">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "noindex") {
		t.Error("an ordinary page asks not to be indexed")
	}
	if strings.Count(out, "<title>") != 1 {
		t.Error("the title is not rendered exactly once")
	}
}

func TestHeadLeavesOutWhatIsEmpty(t *testing.T) {
	out := head(t, Meta{Title: "Home"})
	for _, want := range []string{
		`<title>Home</title>`,
		`<meta property="og:type" content="website">`,
		`<meta property="og:title" content="Home">`,
		`<meta name="twitter:card" content="summary">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	for _, not := range []string{"description", "canonical", "og:url", "og:image", "og:site_name", "og:locale", "twitter:site", "article:", "ld+json", "robots", `content=""`, `href=""`} {
		if strings.Contains(out, not) {
			t.Errorf("an empty value still produced %q\n%s", not, out)
		}
	}
	// Article times belong to articles only.
	out = head(t, Meta{Title: "Home", Published: time.Now()})
	if strings.Contains(out, "article:") {
		t.Error("a page that is not an article carries article times")
	}
}

func TestHeadNoIndex(t *testing.T) {
	if out := head(t, Meta{Title: "Account", NoIndex: true}); !strings.Contains(out, `<meta name="robots" content="noindex">`) {
		t.Errorf("no robots tag:\n%s", out)
	}
}

// Text from a database or a URL ends up in these tags. None of it may close
// a tag or open a script.
func TestHeadEscapesHostileValues(t *testing.T) {
	evil := `"><script>alert(1)</script><x y="`
	m := Meta{
		Title: evil, Description: evil, Canonical: "https://example.com/?q=" + evil, Type: evil,
		Image:    Image{URL: "https://example.com/" + evil, Width: 1, Height: 1, Alt: evil},
		SiteName: evil, Locale: evil, TwitterSite: evil,
	}
	out := head(t, m)
	if strings.Contains(out, "<script") || strings.Contains(out, "<x ") {
		t.Fatalf("markup got through:\n%s", out)
	}
	// Every attribute still has exactly its own two quotes.
	for _, tag := range regexp.MustCompile(`<(meta|link)[^>]*>`).FindAllString(out, -1) {
		if strings.Count(tag, `"`)%2 != 0 {
			t.Errorf("unbalanced quotes in %s", tag)
		}
	}
	// A javascript: address is never written as a link.
	out = head(t, Meta{Title: "x", Canonical: "javascript:alert(1)"})
	if strings.Contains(out, "javascript:") {
		t.Errorf("a javascript: canonical was rendered:\n%s", out)
	}
}

// JSON-LD sits inside a script element. A value containing a closing script
// tag must not end the element early.
func TestJSONLDCannotBreakOutOfItsScript(t *testing.T) {
	evil := `</script><script>alert(1)</script><!-- & -->`
	out := head(t, Meta{Title: "x", JSONLD: []any{
		map[string]any{"@context": "https://schema.org", "@type": "Thing", "name": evil},
		Article(ArticleData{Headline: evil, URL: "https://example.com/a", Author: evil}),
	}})
	if got := strings.Count(out, "</script>"); got != 2 {
		t.Fatalf("%d closing script tags, want 2:\n%s", got, out)
	}
	if strings.Contains(out, "<script>alert") || strings.Contains(out, "<!--") {
		t.Fatalf("the value broke out:\n%s", out)
	}
	blocks := regexp.MustCompile(`(?s)<script type="application/ld\+json">(.*?)</script>`).FindAllStringSubmatch(out, -1)
	if len(blocks) != 2 {
		t.Fatalf("%d JSON-LD blocks", len(blocks))
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(blocks[0][1]), &first); err != nil || first["name"] != evil {
		t.Errorf("the value does not survive a round trip: %v %v", err, first["name"])
	}
}

func TestSitePage(t *testing.T) {
	s := testSite(t)
	m := s.Page("/pricing", "Pricing", "What it costs.")
	if m.Canonical != "https://example.com/pricing" || m.Title != "Pricing" || m.Description != "What it costs." {
		t.Errorf("meta: %+v", m)
	}
	if m.SiteName != "Example" || m.Locale != "en_GB" || m.TwitterSite != "@example" || m.Image != s.Image || m.NoIndex {
		t.Errorf("site defaults not applied: %+v", m)
	}
	for path, want := range map[string]string{
		"/":                      "https://example.com/",
		"":                       "https://example.com/",
		"about":                  "https://example.com/about",
		"/a b":                   "https://example.com/a%20b",
		"/x?page=2":              "https://example.com/x?page=2",
		"https://cdn.test/i.png": "https://cdn.test/i.png",
		"//evil.test/x":          "https://example.com//evil.test/x",
	} {
		if got := s.Abs(path); got != want {
			t.Errorf("Abs(%q) = %q, want %q", path, got, want)
		}
	}
	s.NoIndex = true
	if !s.Page("/", "Home", "").NoIndex {
		t.Error("a site that must not be indexed produced an indexable page")
	}
}

func TestJSONLDBuilders(t *testing.T) {
	for name, v := range map[string]map[string]any{
		"Organization":   Organization("Example", "https://example.com", "https://example.com/logo.png", "https://x.test/example"),
		"WebSite":        WebSite("Example", "https://example.com"),
		"Article":        Article(ArticleData{Headline: "H", URL: "https://example.com/a", Published: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}),
		"BreadcrumbList": BreadcrumbList(Crumb{"Home", "https://example.com/"}, Crumb{"Docs", "https://example.com/docs"}),
	} {
		if v["@context"] != "https://schema.org" || v["@type"] != name {
			t.Errorf("%s: %v", name, v)
		}
		if _, err := json.Marshal(v); err != nil {
			t.Errorf("%s does not encode: %v", name, err)
		}
	}
	a := Article(ArticleData{Headline: "H", URL: "u"})
	for _, key := range []string{"datePublished", "dateModified", "image", "author"} {
		if _, ok := a[key]; ok {
			t.Errorf("an empty %s was included", key)
		}
	}
	list := BreadcrumbList(Crumb{"Home", "https://example.com/"}, Crumb{"Docs", "https://example.com/docs"})
	items := list["itemListElement"].([]map[string]any)
	if len(items) != 2 || items[1]["position"] != 2 || items[1]["name"] != "Docs" {
		t.Errorf("breadcrumbs: %v", items)
	}
}

// sitemapDoc is what a sitemap decodes to.
type sitemapDoc struct {
	XMLName xml.Name `xml:"urlset"`
	URLs    []struct {
		Loc     string `xml:"loc"`
		LastMod string `xml:"lastmod"`
	} `xml:"url"`
}

// fetchSitemap serves a sitemap and decodes it.
func fetchSitemap(t *testing.T, s Site, log *slog.Logger, list func(context.Context) ([]Entry, error)) (sitemapDoc, *httptest.ResponseRecorder) {
	t.Helper()
	rec := httptest.NewRecorder()
	SitemapHandler(s, log, list).ServeHTTP(rec, httptest.NewRequest("GET", "/sitemap.xml", nil))
	var doc sitemapDoc
	if rec.Code == 200 {
		if err := xml.Unmarshal(rec.Body.Bytes(), &doc); err != nil {
			t.Fatalf("the sitemap is not valid XML: %v\n%.300s", err, rec.Body.String())
		}
	}
	return doc, rec
}

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(new(bytes.Buffer), nil)) }

func TestSitemap(t *testing.T) {
	doc, rec := fetchSitemap(t, testSite(t), quiet(), func(context.Context) ([]Entry, error) {
		return []Entry{
			{Path: "/"},
			{Path: "/a?x=1&y=<2>", LastMod: time.Date(2026, 5, 6, 23, 0, 0, 0, time.FixedZone("x", -5*3600))},
		}, nil
	})
	if rec.Code != 200 || rec.Header().Get("Content-Type") != "application/xml; charset=utf-8" {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	if rec.Header().Get("Cache-Control") != "public, max-age=3600" {
		t.Errorf("Cache-Control %q", rec.Header().Get("Cache-Control"))
	}
	if !strings.HasPrefix(rec.Body.String(), `<?xml version="1.0" encoding="UTF-8"?>`) ||
		!strings.Contains(rec.Body.String(), `xmlns="http://www.sitemaps.org/schemas/sitemap/0.9"`) {
		t.Errorf("header or namespace missing:\n%.200s", rec.Body.String())
	}
	if len(doc.URLs) != 2 || doc.URLs[0].Loc != "https://example.com/" || doc.URLs[0].LastMod != "" {
		t.Fatalf("urls: %+v", doc.URLs)
	}
	if doc.URLs[1].Loc != "https://example.com/a?x=1&y=<2>" || doc.URLs[1].LastMod != "2026-05-07" {
		t.Errorf("second url: %+v", doc.URLs[1])
	}
}

func TestSitemapOfASiteThatMustNotBeIndexedIsEmpty(t *testing.T) {
	s := testSite(t)
	s.NoIndex = true
	called := false
	doc, rec := fetchSitemap(t, s, quiet(), func(context.Context) ([]Entry, error) {
		called = true
		return []Entry{{Path: "/"}}, nil
	})
	if rec.Code != 200 || len(doc.URLs) != 0 || called {
		t.Errorf("%d, %d urls, list called %v", rec.Code, len(doc.URLs), called)
	}
}

func TestSitemapFailureAndLimit(t *testing.T) {
	var logged bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logged, nil))
	_, rec := fetchSitemap(t, testSite(t), log, func(context.Context) ([]Entry, error) {
		return nil, errors.New("database is away")
	})
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "database") || !strings.Contains(logged.String(), "database is away") {
		t.Errorf("failure: %d %q, log %q", rec.Code, rec.Body.String(), logged.String())
	}
	if rec.Header().Get("Cache-Control") == "public, max-age=3600" {
		t.Error("a failed sitemap is cacheable")
	}
	logged.Reset()
	doc, _ := fetchSitemap(t, testSite(t), log, func(context.Context) ([]Entry, error) {
		return make([]Entry, MaxSitemapEntries+5), nil
	})
	if len(doc.URLs) != MaxSitemapEntries || !strings.Contains(logged.String(), "50000") {
		t.Errorf("%d urls served, log %q", len(doc.URLs), logged.String())
	}
}

func TestRobots(t *testing.T) {
	get := func(s Site, disallow ...string) string {
		rec := httptest.NewRecorder()
		RobotsHandler(s, disallow...).ServeHTTP(rec, httptest.NewRequest("GET", "/robots.txt", nil))
		if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
			t.Fatalf("%d %q", rec.Code, rec.Header().Get("Content-Type"))
		}
		return rec.Body.String()
	}
	if got, want := get(testSite(t)), "User-agent: *\nDisallow:\n\nSitemap: https://example.com/sitemap.xml\n"; got != want {
		t.Errorf("allow all:\n%q\nwant\n%q", got, want)
	}
	if got, want := get(testSite(t), "/account", "/admin\nAllow: /"), "User-agent: *\nDisallow: /account\nDisallow: /admin Allow: /\n\nSitemap: https://example.com/sitemap.xml\n"; got != want {
		t.Errorf("with paths:\n%q\nwant\n%q", got, want)
	}
	s := testSite(t)
	s.NoIndex = true
	if got, want := get(s, "/account"), "User-agent: *\nDisallow: /\n"; got != want {
		t.Errorf("a site that must not be indexed:\n%q\nwant\n%q", got, want)
	}
}

func TestLoadConfig(t *testing.T) {
	load := func(env config.Env, value string) (Config, error) {
		l := config.NewLoaderFrom(func(key string) (string, bool) {
			if key == "SITE_NOINDEX" && value != "" {
				return value, true
			}
			return "", false
		})
		return LoadConfig(l, env), l.Err()
	}
	for _, c := range []struct {
		env   config.Env
		value string
		want  bool
	}{
		{config.Production, "", false},
		{config.Production, "true", true},
		{config.Production, "false", false},
		{config.Development, "", true},
		{config.Development, "false", true},
		{config.Test, "", true},
	} {
		got, err := load(c.env, c.value)
		if err != nil || got.NoIndex != c.want {
			t.Errorf("%s with %q: NoIndex %v, err %v; want %v", c.env, c.value, got.NoIndex, err, c.want)
		}
	}
	if _, err := load(config.Production, "maybe"); err == nil {
		t.Error("a value that is not true or false was accepted")
	}
}
