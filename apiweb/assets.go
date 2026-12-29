package apiweb

import (
	"context"
	"embed"
	"io/fs"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

//go:embed assets/js
var embedded embed.FS

// Assets holds the copy button's script, js/copy.js. Add it to the layers a
// site passes to web.NewAssets, next to ui.Assets. Without it the token page
// still works; the new token is then copied by hand.
var Assets = mustSub(embedded, "assets")

// ScriptName is the asset name of the copy button's script.
const ScriptName = "js/copy.js"

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// scriptAttrs are the attributes of the script tag: the nonce the page's
// Content Security Policy asks for, when there is one.
func scriptAttrs(ctx context.Context) templ.Attributes {
	if nonce := web.Nonce(ctx); nonce != "" {
		return templ.Attributes{"nonce": nonce}
	}
	return nil
}

// expiryOptions are the choices of the "Expires" list.
func expiryOptions(ctx context.Context) []ui.Option {
	return []ui.Option{
		{Value: "30", Label: ui.T(ctx, "api.tokens.create.days_30")},
		{Value: "90", Label: ui.T(ctx, "api.tokens.create.days_90")},
		{Value: "365", Label: ui.T(ctx, "api.tokens.create.days_365")},
		{Value: expiryNever, Label: ui.T(ctx, "api.tokens.create.never")},
	}
}
