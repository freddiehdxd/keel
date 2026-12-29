//go:build keeldev

package ui

import "embed"

// embedded holds Keel's static files, including the dev-only live-reload
// script, because this binary was built with the keeldev tag.
//
//go:embed assets/vendor assets/fonts assets/dev
var embedded embed.FS
