package legal

import (
	"embed"
	"io/fs"
)

//go:embed assets/js
var embedded embed.FS

// Assets holds the banner's script, js/consent.js. Add it to the layers a
// site passes to web.NewAssets, next to ui.Assets.
var Assets = mustSub(embedded, "assets")

// ScriptName is the asset name of the banner's script.
const ScriptName = "js/consent.js"

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
