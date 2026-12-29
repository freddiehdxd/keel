// Package ui is Keel's templ component library. In phase 1 it holds the base
// page layout, the design-token CSS and the vendored htmx file; the full
// component set arrives in later phases.
//
// Pages contain no inline scripts, inline styles or inline event handlers, so
// they work under a strict Content Security Policy.
package ui

import (
	"context"
	"io/fs"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/web"
)

// htmx is vendored as a single file. These three values are updated together
// when htmx is upgraded, and a test recomputes the hash of the file.
const (
	// HTMXVersion is the vendored htmx release.
	HTMXVersion = "4.0.2"
	// HTMXSource is where assets/vendor/htmx.min.js was downloaded from.
	HTMXSource = "https://github.com/bigskysoftware/htmx/releases/download/v4.0.2/htmx.min.js"
	// HTMXSHA256 is the SHA-256 of assets/vendor/htmx.min.js.
	HTMXSHA256 = "fd25ba3fe5e44768756f23862a6daa4f928192199a121e825e882e719bc8aabd"
)

// Inter is vendored for look B. These values are updated together when the
// font is upgraded, and a test recomputes the hash of the file. Its licence,
// the SIL Open Font License, sits beside it as the licence requires.
const (
	// InterVersion is the vendored Inter release.
	InterVersion = "4.1"
	// InterSource is where assets/fonts/InterVariable.woff2 came from.
	InterSource = "https://raw.githubusercontent.com/rsms/inter/v4.1/docs/font-files/InterVariable.woff2"
	// InterSHA256 is the SHA-256 of assets/fonts/InterVariable.woff2.
	InterSHA256 = "693b77d4f32ee9b8bfc995589b5fad5e99adf2832738661f5402f9978429a8e3"
)

// Assets holds Keel's static files: vendor/htmx.min.js, the fonts and, in
// dev builds only, dev/reload.js. Pass it to web.NewAssets before the site's own files.
var Assets fs.FS = mustSub(embedded, "assets")

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Page describes one HTML page for the Base layout.
type Page struct {
	// Title is the document title.
	Title string
	// Description is the meta description; empty leaves the tag out.
	Description string
	// Lang is the document language. Empty means "en".
	Lang string
	// Stylesheet is the asset name of the site's CSS. Empty means
	// "css/site.css".
	Stylesheet string
	// Assets resolves asset names to hashed URLs. Required.
	Assets *web.Assets
	// Dev adds the live-reload script. Set it to devmode.Enabled(env).
	Dev bool
	// Look selects a token set. Empty is the default look; "b" is the
	// alternative offered while the owner chooses between the two.
	Look string
	// NoIndex asks search engines not to index the page. Account screens
	// set it.
	NoIndex bool
}

// lang returns the document language.
func (p Page) lang() string {
	if p.Lang == "" {
		return "en"
	}
	return p.Lang
}

// stylesheet returns the asset name of the site's CSS.
func (p Page) stylesheet() string {
	if p.Stylesheet == "" {
		return "css/site.css"
	}
	return p.Stylesheet
}

// nonceAttrs returns the nonce attribute for a script tag, or nothing when
// the request has no Content Security Policy nonce (a publicly cached page,
// or a site that does not use web.SecureHeaders).
func nonceAttrs(ctx context.Context) templ.Attributes {
	if nonce := web.Nonce(ctx); nonce != "" {
		return templ.Attributes{"nonce": nonce}
	}
	return nil
}

// lookAttrs returns the attribute that selects a look, or nothing for the
// default. Only known looks are accepted, so the value can never be used to
// inject anything.
func lookAttrs(look string) templ.Attributes {
	if look == "b" {
		return templ.Attributes{"data-look": "b"}
	}
	return nil
}
