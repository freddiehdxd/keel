//go:build !keeldev

package kitchensink

import (
	"net/http"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/ui"
)

// Mount adds the kitchen sink to a development build. This is a production
// build, where the page does not exist, so it does nothing.
func Mount(Router, config.Env, func(r *http.Request, title string) ui.Page) {}
