package seo

import (
	"regexp"
	"strings"
	"testing"
)

func TestHeadListsTheOtherLanguages(t *testing.T) {
	m := Meta{
		Title:     "Precios",
		Canonical: "https://example.com/es/pricing",
		Locale:    "es_MX",
		Alternates: []Alternate{
			{Lang: "en", URL: "https://example.com/pricing"},
			{Lang: "es", URL: "https://example.com/es/pricing"},
			{Lang: "pt-BR", URL: "https://example.com/pt-br/pricing"},
			{Lang: DefaultAlternate, URL: "https://example.com/pricing"},
		},
		LocaleAlternates: []string{"en_GB", "pt_BR"},
	}
	out := head(t, m)
	for _, want := range []string{
		`<link rel="canonical" href="https://example.com/es/pricing">`,
		`<link rel="alternate" hreflang="en" href="https://example.com/pricing">`,
		`<link rel="alternate" hreflang="es" href="https://example.com/es/pricing">`,
		`<link rel="alternate" hreflang="pt-BR" href="https://example.com/pt-br/pricing">`,
		`<link rel="alternate" hreflang="x-default" href="https://example.com/pricing">`,
		`<meta property="og:locale" content="es_MX">`,
		`<meta property="og:locale:alternate" content="en_GB">`,
		`<meta property="og:locale:alternate" content="pt_BR">`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	// The page's own language is listed too: every version names every
	// version, itself included, or search engines ignore the set.
	if n := strings.Count(out, `rel="alternate"`); n != 4 {
		t.Errorf("%d alternate links, want 4", n)
	}
}

func TestHeadWithoutLanguagesHasNoAlternates(t *testing.T) {
	out := head(t, Meta{Title: "Home", Canonical: "https://example.com/", Locale: "en_GB"})
	for _, not := range []string{"alternate", "hreflang"} {
		if strings.Contains(out, not) {
			t.Errorf("a page in one language still produced %q\n%s", not, out)
		}
	}
}

// A page that is kept out of search engines has no use for the list, and
// the locale alternates belong to a locale.
func TestHeadLeavesAlternatesOutWhereTheyMeanNothing(t *testing.T) {
	alts := []Alternate{{Lang: "en", URL: "https://example.com/account"}, {Lang: "es", URL: "https://example.com/es/account"}}
	if out := head(t, Meta{Title: "Account", NoIndex: true, Alternates: alts}); strings.Contains(out, "hreflang") {
		t.Errorf("a noindex page lists its other languages:\n%s", out)
	}
	if out := head(t, Meta{Title: "Home", LocaleAlternates: []string{"es_MX"}}); strings.Contains(out, "og:locale") {
		t.Errorf("locale alternates without a locale:\n%s", out)
	}
}

func TestHeadRefusesBadAlternates(t *testing.T) {
	evil := `"><script>alert(1)</script><x y="`
	out := head(t, Meta{Title: "x", Locale: "en_GB", LocaleAlternates: []string{evil, "", "es_MX"}, Alternates: []Alternate{
		{Lang: "es", URL: "javascript:alert(1)"},
		{Lang: "es", URL: "/es/relative"},
		{Lang: evil, URL: "https://example.com/a"},
		{Lang: "", URL: "https://example.com/b"},
		{Lang: "es us", URL: "https://example.com/c"},
		{Lang: "fr", URL: "https://example.com/?q=" + evil},
	}})
	if strings.Contains(out, "<script") || strings.Contains(out, "<x ") || strings.Contains(out, "javascript:") {
		t.Fatalf("markup got through:\n%s", out)
	}
	if n := strings.Count(out, `rel="alternate"`); n != 1 {
		t.Errorf("%d alternate links, want only the French one\n%s", n, out)
	}
	if n := strings.Count(out, `og:locale:alternate`); n != 1 {
		t.Errorf("%d locale alternates, want only es_MX\n%s", n, out)
	}
	for _, tag := range regexp.MustCompile(`<(meta|link)[^>]*>`).FindAllString(out, -1) {
		if strings.Count(tag, `"`)%2 != 0 {
			t.Errorf("unbalanced quotes in %s", tag)
		}
	}
}
