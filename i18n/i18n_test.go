package i18n

import (
	"net/url"
	"reflect"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
)

func TestNewRefusesWhatCannotBeALanguage(t *testing.T) {
	for name, o := range map[string]Options{
		"a path":               {Languages: []string{"en", "../admin"}},
		"capitals":             {Languages: []string{"en", "ES"}},
		"an underscore":        {Languages: []string{"en", "es_MX"}},
		"a slash":              {Languages: []string{"en", "es/"}},
		"one letter":           {Languages: []string{"en", "e"}},
		"a word":               {Languages: []string{"en", "spanish"}},
		"empty":                {Languages: []string{"en", ""}},
		"a space":              {Languages: []string{"en", "es "}},
		"listed twice":         {Languages: []string{"en", "es", "es"}},
		"the default is odd":   {Default: "English", Languages: []string{"es"}},
		"a skip without slash": {Languages: []string{"en"}, Skip: []string{"static"}},
		"a skip of everything": {Languages: []string{"en"}, Skip: []string{"/"}},
		"a skip named as one":  {Languages: []string{"en", "es"}, Skip: []string{"/es/internal"}},
		"a name for no one":    {Languages: []string{"en"}, Names: map[string]string{"fr": "Français"}},
		"a locale for no one":  {Languages: []string{"en"}, Locales: map[string]string{"fr": "fr_FR"}},
		"an odd locale":        {Languages: []string{"en"}, Locales: map[string]string{"en": "en-GB"}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: New accepted %+v", name, o)
				}
			}()
			New(o)
		}()
	}
}

func TestNewDescribesTheSite(t *testing.T) {
	b := New(Options{Languages: []string{"es", "pt-BR", "zh-Hant-TW", "es-419"}, Names: map[string]string{"es": "Español"}})
	if b.Default() != "en" {
		t.Errorf("default %q", b.Default())
	}
	if got := b.Languages(); !reflect.DeepEqual(got, []string{"en", "es", "pt-BR", "zh-Hant-TW", "es-419"}) {
		t.Errorf("languages %v", got)
	}
	if b.Name("es") != "Español" || b.Name("pt-BR") != "pt-BR" || b.Name("fr") != "fr" {
		t.Errorf("names: %q %q %q", b.Name("es"), b.Name("pt-BR"), b.Name("fr"))
	}
	if !b.Has("pt-BR") || b.Has("pt") || b.Has("fr") {
		t.Error("Has is wrong")
	}
	// The caller's slices are not kept.
	langs := b.Languages()
	langs[0] = "xx"
	if b.Languages()[0] != "en" {
		t.Error("Languages hands out its own slice")
	}
	// A site whose first language is not English.
	b = New(Options{Default: "es", Languages: []string{"es", "en"}})
	if b.Default() != "es" || b.PathFor("en", "/precios") != "/en/precios" || b.PathFor("es", "/precios") != "/precios" {
		t.Errorf("a Spanish-first site: %q %q", b.PathFor("en", "/precios"), b.PathFor("es", "/precios"))
	}
}

func TestPathFor(t *testing.T) {
	b := New(Options{Languages: []string{"en", "es", "pt-BR"}, Skip: []string{"/uploads", "/api/"}})
	for _, c := range []struct{ lang, path, want string }{
		{"es", "/pricing", "/es/pricing"},
		{"es", "/", "/es/"},
		{"es", "", "/es/"},
		{"es", "/pricing?x=1#top", "/es/pricing?x=1#top"},
		{"es", "/?x=1", "/es/?x=1"},
		{"es", "#top", "#top"},
		{"es", "?page=2", "?page=2"},
		{"en", "/pricing", "/pricing"},
		{"en", "/", "/"},
		{"pt-BR", "/pricing", "/pt-br/pricing"},
		// Already in a language: moved to the one asked for.
		{"es", "/es/pricing", "/es/pricing"},
		{"en", "/es/pricing", "/pricing"},
		{"en", "/es", "/"},
		{"en", "/es/", "/"},
		{"es", "/pt-br/pricing", "/es/pricing"},
		{"es", "/en/pricing", "/es/pricing"},
		{"es", "/espresso", "/es/espresso"},
		// Paths with no language versions.
		{"es", "/static/app.css", "/static/app.css"},
		{"es", "/healthz", "/healthz"},
		{"es", "/uploads", "/uploads"},
		{"es", "/uploads/3/complete", "/uploads/3/complete"},
		{"es", "/api/v1/me", "/api/v1/me"},
		{"es", "/uploadsx", "/es/uploadsx"},
		{"es", "/sitemap.xml", "/sitemap.xml"},
		// Not a path on this site.
		{"es", "https://other.example/x", "https://other.example/x"},
		{"es", "//other.example/x", "//other.example/x"},
		{"es", "mailto:a@example.com", "mailto:a@example.com"},
		{"es", "relative/page", "relative/page"},
		{"es", "/\\other.example", "/\\other.example"},
		// A language the site does not offer.
		{"fr", "/pricing", "/pricing"},
		{"", "/pricing", "/pricing"},
		{"fr", "/es/pricing", "/pricing"},
	} {
		if got := b.PathFor(c.lang, c.path); got != c.want {
			t.Errorf("PathFor(%q, %q) = %q, want %q", c.lang, c.path, got, c.want)
		}
	}
}

func TestPathUsesTheRequestsLanguage(t *testing.T) {
	b := testBundle()
	var got string
	h := b.Localize(handler(func(ctx reqCtx) {
		got = Path(ctx, "/pricing") + " " + Path(ctx, "/static/x.css") + " " + From(ctx).Default()
	}))
	ask(t, h, "GET", "/es/anything")
	if got != "/es/pricing /static/x.css en" {
		t.Errorf("on a Spanish page: %q", got)
	}
	ask(t, h, "GET", "/anything")
	if got != "/pricing /static/x.css en" {
		t.Errorf("on an English page: %q", got)
	}
}

func TestAlternates(t *testing.T) {
	b := New(Options{Languages: []string{"en", "es", "pt-BR"}})
	base, _ := url.Parse("https://example.com")
	want := []seo.Alternate{
		{Lang: "en", URL: "https://example.com/pricing"},
		{Lang: "es", URL: "https://example.com/es/pricing"},
		{Lang: "pt-BR", URL: "https://example.com/pt-br/pricing"},
		{Lang: "x-default", URL: "https://example.com/pricing"},
	}
	for _, path := range []string{"/pricing", "/es/pricing", "/pt-br/pricing"} {
		if got := b.Alternates(base, path); !reflect.DeepEqual(got, want) {
			t.Errorf("Alternates(%q) = %v", path, got)
		}
	}
	got := b.Alternates(base, "/")
	if got[0].URL != "https://example.com/" || got[1].URL != "https://example.com/es/" {
		t.Errorf("the home page: %v", got)
	}
	if got := b.Alternates(base, "/a b"); got[1].URL != "https://example.com/es/a%20b" {
		t.Errorf("a path that needs escaping: %v", got)
	}
	// A path with no language versions has no alternates, and neither has
	// a site with one language.
	if got := b.Alternates(base, "/static/app.css"); got != nil {
		t.Errorf("a static file: %v", got)
	}
	if got := New(Options{}).Alternates(base, "/pricing"); got != nil {
		t.Errorf("one language: %v", got)
	}
}

func TestPageDescribesThePageInItsLanguage(t *testing.T) {
	b := testBundle()
	base, _ := url.Parse("https://example.com")
	s := seo.Site{Name: "Example", URL: base, Locale: "en_US", TwitterSite: "@example"}

	es := b.Page(ui.WithLang(t.Context(), "es"), s, "/pricing", "Precios", "Lo que cuesta.")
	if es.Canonical != "https://example.com/es/pricing" {
		t.Errorf("the Spanish page's canonical address is %q", es.Canonical)
	}
	if es.Locale != "es_MX" || !reflect.DeepEqual(es.LocaleAlternates, []string{"en_GB"}) {
		t.Errorf("locale %q, alternates %v", es.Locale, es.LocaleAlternates)
	}
	if es.Title != "Precios" || es.Description != "Lo que cuesta." || es.SiteName != "Example" || es.TwitterSite != "@example" {
		t.Errorf("meta: %+v", es)
	}
	if len(es.Alternates) != 3 || es.Alternates[1] != (seo.Alternate{Lang: "es", URL: "https://example.com/es/pricing"}) {
		t.Errorf("alternates: %v", es.Alternates)
	}

	en := b.Page(t.Context(), s, "/pricing", "Pricing", "")
	if en.Canonical != "https://example.com/pricing" || en.Locale != "en_GB" || !reflect.DeepEqual(en.LocaleAlternates, []string{"es_MX"}) {
		t.Errorf("the English page: %+v", en)
	}
	// Without a locale for the language, the site's own stands for the
	// default language and the others name none.
	plain := New(Options{Languages: []string{"en", "es"}})
	if m := plain.Page(t.Context(), s, "/", "Home", ""); m.Locale != "en_US" || m.LocaleAlternates != nil {
		t.Errorf("default language without locales: %q %v", m.Locale, m.LocaleAlternates)
	}
	if m := plain.Page(ui.WithLang(t.Context(), "es"), s, "/", "Inicio", ""); m.Locale != "" {
		t.Errorf("Spanish without a locale claims %q", m.Locale)
	}
	// A site kept out of search engines stays out.
	s.NoIndex = true
	if !b.Page(t.Context(), s, "/", "Home", "").NoIndex {
		t.Error("NoIndex was lost")
	}
}

func TestSitemapListsEveryLanguage(t *testing.T) {
	b := testBundle()
	got := b.Sitemap([]seo.Entry{{Path: "/"}, {Path: "/pricing"}, {Path: "/static/x"}})
	var paths []string
	for _, e := range got {
		paths = append(paths, e.Path)
	}
	if strings.Join(paths, " ") != "/ /es/ /pricing /es/pricing /static/x" {
		t.Errorf("sitemap: %v", paths)
	}
}

func TestSuggest(t *testing.T) {
	b := New(Options{Languages: []string{"en", "es", "pt-BR"}})
	for _, c := range []struct{ page, accept, cookie, want string }{
		{"/pricing", "es-MX,es;q=0.9,en;q=0.8", "", "es"},
		{"/pricing", "es", "", "es"},
		{"/pricing", "ES-ar", "", "es"},
		{"/pricing", "pt", "", "pt-BR"},
		{"/pricing", "pt-PT, en;q=0.5", "", "pt-BR"},
		{"/pricing", "fr, es;q=0.4, en;q=0.6", "", ""},
		{"/pricing", "fr;q=0.9, de", "", ""},
		{"/pricing", "en-US,en;q=0.9", "", ""},
		{"/pricing", "", "", ""},
		{"/pricing", "*", "", ""},
		{"/pricing", "es;q=0, en", "", ""},
		{"/pricing", "es;q=nonsense", "", ""},
		{"/pricing", ";;;,,,es", "", "es"},
		{"/pricing", strings.Repeat("xx,", 400) + "es", "", ""},
		// Already reading the language the browser prefers.
		{"/es/pricing", "es-MX,es;q=0.9,en;q=0.8", "", ""},
		{"/es/pricing", "en-GB", "", "en"},
		// A visitor who chose is not asked again.
		{"/pricing", "es", "en", ""},
		{"/es/pricing", "en", "es", ""},
		{"/pricing", "es", "fr", "es"},
	} {
		var got string
		h := b.Localize(handler(func(ctx reqCtx) { got = b.Suggest(ctx.r) }))
		headers := []string{"Accept-Language", c.accept}
		if c.cookie != "" {
			headers = append(headers, "Cookie", CookieName+"="+c.cookie)
		}
		ask(t, h, "GET", c.page, headers...)
		if got != c.want {
			t.Errorf("on %s, browser %.30q, chose %q: suggested %q, want %q", c.page, c.accept, c.cookie, got, c.want)
		}
	}
}
