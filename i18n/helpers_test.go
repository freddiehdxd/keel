package i18n

import (
	"context"
	"net/http"
)

// reqCtx is a request's context with the request itself at hand, so a test
// handler can be written as one line.
type reqCtx struct {
	context.Context
	r *http.Request
}

// handler runs fn for every request.
func handler(fn func(reqCtx)) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fn(reqCtx{r.Context(), r})
	})
}
