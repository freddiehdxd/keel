package i18n

import (
	"bytes"
	"net/http"
	"regexp"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// page renders a component on the test site at an address and returns the
// markup.
func page(t *testing.T, b *Bundle, c func() templ.Component, target string, headers ...string) string {
	t.Helper()
	var out bytes.Buffer
	h := b.Localize(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := c().Render(r.Context(), &out); err != nil {
			t.Fatal(err)
		}
	}))
	ask(t, h, "GET", target, headers...)
	return out.String()
}

func TestSwitcherLinksToTheSamePageInEachLanguage(t *testing.T) {
	b := testBundle()
	menu := func() templ.Component { return Switcher(SwitcherProps{}) }
	out := page(t, b, menu, "/es/pricing?page=2")
	for _, want := range []string{
		`href="/pricing?page=2&amp;lang=en"`,
		`href="/es/pricing?page=2&amp;lang=es"`,
		`lang="en"`, `hreflang="en"`, `lang="es"`, `hreflang="es"`,
		`>English</a>`, `>Español</a>`,
		`aria-label="Idioma: Español"`,
		`popovertarget="language"`, `id="language"`,
		`role="menuitem"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	// A change of language is a new document, not a swap of the body.
	if n := strings.Count(out, `hx-boost="false"`); n != 2 {
		t.Errorf("%d links opt out of boosting, want 2", n)
	}
	// Exactly the language being read is marked.
	current := regexp.MustCompile(`<a[^>]*aria-current="true"[^>]*>`).FindAllString(out, -1)
	if len(current) != 1 || !strings.Contains(current[0], `hreflang="es"`) {
		t.Errorf("current language marks: %v", current)
	}

	out = page(t, b, menu, "/")
	for _, want := range []string{`href="/?lang=en"`, `href="/es/?lang=es"`, `aria-label="Language: English"`} {
		if !strings.Contains(out, want) {
			t.Errorf("on the home page: missing %s\n%s", want, out)
		}
	}
	// An earlier choice in the address is replaced, not repeated.
	out = page(t, b, menu, "/pricing?lang=fr&a=1")
	if !strings.Contains(out, `href="/es/pricing?a=1&amp;lang=es"`) {
		t.Errorf("a stale marker survived:\n%s", out)
	}

	// The address keeps its encoding: an encoded slash is not a slash.
	out = page(t, b, menu, "/es/files/a%2Fb%20c")
	for _, want := range []string{`href="/files/a%2Fb%20c?lang=en"`, `href="/es/files/a%2Fb%20c?lang=es"`} {
		if !strings.Contains(out, want) {
			t.Errorf("an encoded path: missing %s\n%s", want, out)
		}
	}

	out = page(t, b, func() templ.Component { return Switcher(SwitcherProps{Inline: true, ID: "foot-lang"}) }, "/es/pricing")
	for _, want := range []string{`<nav aria-label="Idioma"`, `href="/pricing?lang=en"`, `href="/es/pricing?lang=es"`, `hreflang="en"`, `aria-current="true"`} {
		if !strings.Contains(out, want) {
			t.Errorf("inline: missing %s\n%s", want, out)
		}
	}
	if strings.Contains(out, "popover") {
		t.Errorf("the inline switcher has a menu:\n%s", out)
	}
}

func TestSwitcherEscapesTheAddress(t *testing.T) {
	out := page(t, testBundle(), func() templ.Component { return Switcher(SwitcherProps{}) }, `/es/a%22%3E%3Cscript%3E?q=%22%3E%3Cscript%3Ealert(1)%3C/script%3E&x="><script>`)
	if strings.Contains(out, "<script") || strings.Contains(out, `""`) {
		t.Fatalf("markup got through:\n%s", out)
	}
	for _, tag := range regexp.MustCompile(`<a[^>]*>`).FindAllString(out, -1) {
		if strings.Count(tag, `"`)%2 != 0 {
			t.Errorf("unbalanced quotes in %s", tag)
		}
	}
}

func TestSwitcherNeedsSomethingToSwitch(t *testing.T) {
	one := New(Options{})
	if out := page(t, one, func() templ.Component { return Switcher(SwitcherProps{}) }, "/pricing"); strings.TrimSpace(out) != "" {
		t.Errorf("a site with one language shows a switcher:\n%s", out)
	}
	var out bytes.Buffer
	if err := Switcher(SwitcherProps{}).Render(t.Context(), &out); err != nil || strings.TrimSpace(out.String()) != "" {
		t.Errorf("without Localize: %v %q", err, out.String())
	}
	out.Reset()
	if err := Hint().Render(t.Context(), &out); err != nil || strings.TrimSpace(out.String()) != "" {
		t.Errorf("Hint without Localize: %v %q", err, out.String())
	}
}

func TestHintOffersTheBrowsersLanguage(t *testing.T) {
	b := testBundle()
	hint := func() templ.Component { return Hint() }
	out := page(t, b, hint, "/pricing?page=2", "Accept-Language", "es-MX,es;q=0.9")
	for _, want := range []string{
		"Esta página también está disponible en español.",
		"Leerla en español",
		`href="/es/pricing?page=2&amp;lang=es"`,
		`lang="es"`, `hreflang="es"`,
		// Dismissing it is choosing the language the page is in.
		`href="/pricing?page=2&amp;lang=en"`,
		`aria-label="Dismiss"`,
	} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	// The other way round, the offer is in English and the button in
	// Spanish, the language of the page.
	out = page(t, b, hint, "/es/pricing", "Accept-Language", "en-GB")
	for _, want := range []string{"This page is also available in English.", `href="/pricing?lang=en"`, `href="/es/pricing?lang=es"`, `aria-label="Cerrar"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s\n%s", want, out)
		}
	}
	for name, headers := range map[string][]string{
		"the page is already in the browser's language": {"Accept-Language", "en"},
		"the browser asks for nothing the site offers":  {"Accept-Language", "fr"},
		"the visitor has chosen":                        {"Accept-Language", "es", "Cookie", CookieName + "=en"},
		"no header":                                     nil,
	} {
		if out := page(t, b, hint, "/pricing", headers...); strings.TrimSpace(out) != "" {
			t.Errorf("%s, and yet:\n%s", name, out)
		}
	}
}
