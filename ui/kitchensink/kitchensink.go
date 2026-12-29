// Package kitchensink is the development page that shows every Keel
// component in every state, with live htmx examples, at /kitchen-sink. It is
// where a site checks its theme.css, and where Keel's own script is tested in
// a real browser.
//
// The page exists only in a development build (the keeldev build tag)
// running in development. In a production build Mount does nothing and the
// page's handlers are not compiled in.
package kitchensink

import "net/http"

// Path is where the kitchen sink is served.
const Path = "/kitchen-sink"

// Router is the part of a router Mount needs. chi.Router satisfies it.
type Router interface {
	Method(method, pattern string, h http.Handler)
}
