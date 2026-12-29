//go:build keeldev

package main

import "github.com/freddiehdxd/keel-starter/internal/site"

// seed loads development data. It exists only in development builds, so a
// production binary has no seed command to run by mistake.
var seed = site.Seed
