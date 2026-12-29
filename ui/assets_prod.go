//go:build !keeldev

package ui

import "embed"

// embedded holds Keel's static files. The dev-only files under assets/dev are
// left out of production builds.
//
//go:embed assets/vendor assets/fonts
var embedded embed.FS
