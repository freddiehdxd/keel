package storageweb

import (
	"embed"
	"io/fs"
)

//go:embed assets/js
var embedded embed.FS

// Assets holds the dropzone's script, js/upload.js. Add it to the layers a
// site passes to web.NewAssets, next to ui.Assets.
var Assets = mustSub(embedded, "assets")

// ScriptName is the asset name of the dropzone's script.
const ScriptName = "js/upload.js"

func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
