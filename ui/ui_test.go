package ui

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/web"
)

func TestVendoredHTMXChecksum(t *testing.T) {
	for _, file := range []struct{ path, source, checksum string }{
		{"vendor/htmx.min.js", HTMXSource, HTMXSHA256},
		{"vendor/hx-preload.min.js", HTMXPreloadSource, HTMXPreloadSHA256},
	} {
		data, err := fs.ReadFile(Assets, file.path)
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(data)
		if got := hex.EncodeToString(sum[:]); got != file.checksum {
			t.Errorf("%s has SHA-256 %s, want %s", file.path, got, file.checksum)
		}
		if !strings.Contains(file.source, "/v"+HTMXVersion+"/") {
			t.Errorf("%q does not point at version %s", file.source, HTMXVersion)
		}
	}
}

func render(t *testing.T, p Page, body string) string {
	t.Helper()
	child := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		_, err := w.Write([]byte(body))
		return err
	})
	var buf bytes.Buffer
	if err := Base(p).Render(templ.WithChildren(context.Background(), child), &buf); err != nil {
		t.Fatal(err)
	}
	return buf.String()
}

func testAssets(t *testing.T) *web.Assets {
	t.Helper()
	site := fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}}
	a, err := web.NewAssets(Assets, site)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestBaseRendersHashedAssets(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "Hello <b>", Description: `A "quoted" page`}, Assets: testAssets(t)}, "<main>content</main>")

	for _, want := range []*regexp.Regexp{
		regexp.MustCompile(`<link rel="stylesheet" href="/static/css/site\.[0-9a-f]{12}\.css"`),
		regexp.MustCompile(`<script src="/static/vendor/htmx\.min\.[0-9a-f]{12}\.js" defer></script>`),
		regexp.MustCompile(`<html lang="en">`),
		regexp.MustCompile(`<main>content</main>`),
	} {
		if !want.MatchString(html) {
			t.Errorf("output lacks %s:\n%s", want, html)
		}
	}
	if !strings.Contains(html, "<title>Hello &lt;b&gt;</title>") {
		t.Errorf("title is not escaped:\n%s", html)
	}
	if !strings.Contains(html, `content="A &#34;quoted&#34; page"`) {
		t.Errorf("description is not escaped:\n%s", html)
	}
	if strings.Contains(html, "dev/reload") {
		t.Errorf("the live-reload script is present without Dev:\n%s", html)
	}
}

func TestBaseOptionalFavicon(t *testing.T) {
	assets, err := web.NewAssets(Assets, fstest.MapFS{"logo.svg": {Data: []byte("<svg/>")}})
	if err != nil {
		t.Fatal(err)
	}
	p := Page{Assets: assets}
	if strings.Contains(render(t, p, ""), `rel="icon"`) {
		t.Fatal("unexpected default favicon")
	}
	p.Favicon = "logo.svg"
	if !strings.Contains(render(t, p, ""), `<link rel="icon" href="`+assets.Path(p.Favicon)+`"`) {
		t.Fatal("missing hashed favicon link")
	}
}

func TestBaseOptionalFont(t *testing.T) {
	p := Page{Assets: testAssets(t)}
	if strings.Contains(render(t, p, ""), `as="font"`) {
		t.Fatal("a system font needs no preload")
	}
	p.FontURL = "/static/fonts/site.woff2"
	page := render(t, p, "")
	link := `<link rel="preload" href="` + p.FontURL + `" as="font" type="font/woff2" crossorigin="anonymous"`
	if strings.Count(page, link) != 1 || strings.Index(page, link) >= strings.Index(page, `rel="stylesheet"`) {
		t.Fatal("expected one font preload before the stylesheet")
	}
}

func TestBasePreloadIsOptIn(t *testing.T) {
	p := Page{Assets: testAssets(t)}
	if html := render(t, p, ""); strings.Contains(html, "hx-preload") || strings.Contains(html, "htmx-config") {
		t.Fatalf("preloading is enabled by default: %s", html)
	}
	p.Preload = true
	page := render(t, p, "")
	config := strings.Index(page, `name="htmx-config" content="preload:{&#34;autoBoost&#34;:false}"`)
	core := strings.Index(page, p.Assets.Path("vendor/htmx.min.js"))
	extension := strings.Index(page, p.Assets.Path("vendor/hx-preload.min.js")+`" defer`)
	if config < 0 || core <= config || extension <= core {
		t.Fatalf("expected preload config, htmx, then the deferred preload extension: %s", page)
	}
}

// A strict Content Security Policy arrives in phase 2. Pages must not depend
// on inline code or inline styles.
func TestBaseHasNoInlineCode(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t), Dev: true}, "")
	if strings.Contains(html, "<style") {
		t.Error("inline <style> element")
	}
	if regexp.MustCompile(`\sstyle=`).MatchString(html) {
		t.Error("inline style attribute")
	}
	if regexp.MustCompile(`(?i)\son[a-z]+=`).MatchString(html) {
		t.Error("inline event handler")
	}
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(html, -1) {
		if !strings.Contains(tag, "src=") {
			t.Errorf("inline script: %s", tag)
		}
	}
	if !strings.Contains(html, "/static/dev/reload") {
		t.Errorf("Dev page lacks the live-reload script:\n%s", html)
	}
}

func TestBaseLangAndStylesheetOverrides(t *testing.T) {
	site := fstest.MapFS{"css/other.css": &fstest.MapFile{Data: []byte("x")}}
	a, err := web.NewAssets(Assets, site)
	if err != nil {
		t.Fatal(err)
	}
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Lang: "es", Stylesheet: "css/other.css", Assets: a}, "")
	if !strings.Contains(html, `<html lang="es">`) || !regexp.MustCompile(`/static/css/other\.[0-9a-f]{12}\.css`).MatchString(html) {
		t.Fatalf("overrides were ignored:\n%s", html)
	}
}

// Under the Content Security Policy a script runs only if it carries the
// request's nonce.
func TestBaseScriptsCarryTheNonce(t *testing.T) {
	assets := testAssets(t)
	var html, nonce string
	h := web.SecureHeaders(web.SecurityOptions{})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		nonce = web.Nonce(r.Context())
		var buf bytes.Buffer
		if err := Base(Page{Meta: seo.Meta{Title: "t"}, Assets: assets, Dev: true, Preload: true}).Render(r.Context(), &buf); err != nil {
			t.Fatal(err)
		}
		html = buf.String()
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if nonce == "" {
		t.Fatal("no nonce in the request context")
	}
	scripts := regexp.MustCompile(`<script[^>]*>`).FindAllString(html, -1)
	if len(scripts) != 5 {
		t.Fatalf("found %d script tags, want 5:\n%s", len(scripts), html)
	}
	for _, tag := range scripts {
		if !strings.Contains(tag, `nonce="`+nonce+`"`) {
			t.Errorf("script tag has no nonce: %s", tag)
		}
	}
}

func TestBaseWithoutPolicyHasNoNonceAttribute(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}, "")
	if strings.Contains(html, "nonce") {
		t.Fatalf("an empty nonce attribute was rendered:\n%s", html)
	}
}

// The head is described by seo.Meta and rendered once, by seo.Head.
func TestBaseRendersTheHeadFromMeta(t *testing.T) {
	p := Page{Assets: testAssets(t)}
	p.Title = "Pricing"
	p.Canonical = "https://example.com/pricing"
	p.NoIndex = true
	html := render(t, p, "")
	for _, want := range []string{
		`<title>Pricing</title>`,
		`<link rel="canonical" href="https://example.com/pricing">`,
		`<meta name="robots" content="noindex">`,
		`<meta property="og:title" content="Pricing">`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s", want)
		}
	}
	if strings.Count(html, "<title>") != 1 || strings.Count(html, `name="robots"`) != 1 {
		t.Error("a head tag is rendered twice")
	}
	// The character set must come before anything a browser has to decode.
	if strings.Index(html, `<meta charset="utf-8">`) > strings.Index(html, "<title>") {
		t.Error("the title comes before the character set")
	}
}
