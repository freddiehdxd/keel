package web

import (
	"context"
	"io"
	"net/http"
)

// ErrorPages is how a site presents refusals and failures. Keel's own
// middleware (panic recovery, the cross-origin check, the host check, rate
// limits, the role check) and a site's handlers all answer through Error, so
// one ErrorPages value styles every one of them. ui.ErrorPages builds it from
// Keel's error page component.
type ErrorPages struct {
	// Page writes the complete HTML page for status, including the status
	// line. Nil means a plain-text sentence.
	Page func(w http.ResponseWriter, r *http.Request, status int)
	// Text returns one sentence for status in the request's language. It is
	// shown as a toast when an htmx request fails. Nil, or an empty result,
	// means ErrorText.
	Text func(r *http.Request, status int) string
}

// errorPagesKey is the context key under which Errors keeps the pages.
type errorPagesKey struct{}

// Errors makes p the way Error answers for every request that passes through
// it. Mount it outermost, so that every refusal below is answered with the
// site's page.
//
// The order of the rest matters for the page a panic produces: SecureHeaders
// must come before Recover. Recover answers with the request it was given;
// if SecureHeaders ran after it, the error page would be rendered without
// the nonce that the policy on the same response demands, and its scripts
// would be blocked. The order a site should use is Errors, RequestID,
// ClientIP, LogRequests, SecureHeaders, Recover, CSRF, RequireHost, Flash.
func Errors(p ErrorPages) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), errorPagesKey{}, &p)))
		})
	}
}

// ErrorText returns the default English sentence for an HTTP status.
func ErrorText(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "The request could not be understood."
	case http.StatusForbidden:
		return "You do not have access to this, or the request was refused."
	case http.StatusNotFound:
		return "This page does not exist."
	case http.StatusMethodNotAllowed:
		return "That action is not available here."
	case http.StatusMisdirectedRequest:
		return "This server does not serve that host."
	case http.StatusTooManyRequests:
		return "Too many requests. Please wait and try again."
	case http.StatusInternalServerError:
		return "Something went wrong on our side. Please try again."
	case http.StatusServiceUnavailable:
		return "The service is temporarily unavailable. Please try again shortly."
	}
	if text := http.StatusText(status); text != "" {
		return text + "."
	}
	return "The request failed."
}

// Error answers a request with an error status. Headers the caller has
// already set, such as Retry-After, are kept, and the response is marked as
// not to be stored.
//
// An ordinary request gets the site's error page (see Errors), or a plain
// sentence when there is none. An htmx request gets no page: htmx would swap
// it into whatever part of the page the request was aimed at, or, when the
// request selects one part of the answer (hx-select), find that part missing
// and empty the target. It gets the status, an instruction to change nothing,
// and a toast with one sentence, so the page the visitor was on stays intact.
//
// That includes boosted links and forms. htmx marks a boosted page load and
// a boosted link that replaces one part of the page in the same way, so the
// server cannot tell them apart; a toast is right for both. The one htmx
// request that gets the page is a restore from history, which replaces the
// whole document.
//
// A panic inside the site's page or text function is contained: the visitor
// still gets the status and the plain sentence.
func Error(w http.ResponseWriter, r *http.Request, status int) {
	pages, _ := r.Context().Value(errorPagesKey{}).(*ErrorPages)
	h := w.Header()
	h.Set("Cache-Control", "no-store")

	text := ErrorText(status)
	if pages != nil && pages.Text != nil {
		if t, ok := guard(func() string { return pages.Text(r, status) }); ok && t != "" {
			text = t
		}
	}

	if IsHTMX(r) && !IsHistoryRestore(r) {
		// Change nothing: not the page, and not the address in the bar.
		h.Set("HX-Reswap", "none")
		h.Set("HX-Push-Url", "false")
		h.Set("HX-Trigger", toastHeader(h.Get("HX-Trigger"), []Message{{Kind: KindError, Text: text}}))
		plainError(w, status, text)
		return
	}
	if pages != nil && pages.Page != nil {
		rec := record(w)
		_, ok := guard(func() string { pages.Page(rec, r, status); return "" })
		if ok || rec.started {
			return
		}
		w = rec
	}
	plainError(w, status, text)
}

// guard runs fn and reports whether it returned without panicking.
// http.ErrAbortHandler is passed on, as net/http expects.
func guard(fn func() string) (out string, ok bool) {
	defer func() {
		if v := recover(); v != nil {
			if v == http.ErrAbortHandler {
				panic(v)
			}
			out, ok = "", false
		}
	}()
	return fn(), true
}

// plainError writes status and one sentence as plain text.
func plainError(w http.ResponseWriter, status int, text string) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, text+"\n")
}
