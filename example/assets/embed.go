// Package assets holds this site's static files, embedded in the binary.
package assets

import (
	"embed"
	"io/fs"
)

//go:embed static
var embedded embed.FS

// Static is the site's static folder: hand-made files such as images, plus
// css/site.css, which the dev runner builds with Tailwind.
var Static fs.FS = mustSub(embedded, "static")

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
