package web

import "net/http"

// The helpers below read and write the headers htmx 4 uses. The names were
// taken from the htmx 4.0.2 source that Keel vendors.

// IsHTMX reports whether the request was made by htmx.
func IsHTMX(r *http.Request) bool { return r.Header.Get("HX-Request") == "true" }

// IsBoosted reports whether the request came from a boosted link or form.
func IsBoosted(r *http.Request) bool { return r.Header.Get("HX-Boosted") == "true" }

// IsPartial reports whether htmx will swap the response into part of the
// page, as opposed to replacing the whole body. Handlers use it to decide
// between rendering a fragment and rendering the full page.
func IsPartial(r *http.Request) bool { return r.Header.Get("HX-Request-Type") == "partial" }

// IsHistoryRestore reports whether htmx is re-fetching a page for the
// browser's back or forward button, in which case the full page is wanted.
func IsHistoryRestore(r *http.Request) bool {
	return r.Header.Get("HX-History-Restore-Request") == "true"
}

// HXTarget returns htmx's description of the element the response will be
// swapped into, for example "div#list".
func HXTarget(r *http.Request) string { return r.Header.Get("HX-Target") }

// HXSource returns htmx's description of the element that made the request.
func HXSource(r *http.Request) string { return r.Header.Get("HX-Source") }

// HXCurrentURL returns the URL the browser was on when it made the request.
// It is sent by the browser, so treat it as untrusted input.
func HXCurrentURL(r *http.Request) string { return r.Header.Get("HX-Current-URL") }

// HXRedirect tells htmx to navigate the browser to url with a full page load.
func HXRedirect(w http.ResponseWriter, url string) { w.Header().Set("HX-Redirect", url) }

// HXLocation tells htmx to load url into the page without a full reload.
func HXLocation(w http.ResponseWriter, url string) { w.Header().Set("HX-Location", url) }

// HXPushURL tells htmx to push url onto the browser history.
func HXPushURL(w http.ResponseWriter, url string) { w.Header().Set("HX-Push-Url", url) }

// HXReplaceURL tells htmx to replace the current browser history entry.
func HXReplaceURL(w http.ResponseWriter, url string) { w.Header().Set("HX-Replace-Url", url) }

// HXRefresh tells htmx to reload the whole page.
func HXRefresh(w http.ResponseWriter) { w.Header().Set("HX-Refresh", "true") }

// HXRetarget changes which element the response is swapped into.
func HXRetarget(w http.ResponseWriter, selector string) { w.Header().Set("HX-Retarget", selector) }

// HXReswap changes how the response is swapped in, for example "outerHTML".
func HXReswap(w http.ResponseWriter, swap string) { w.Header().Set("HX-Reswap", swap) }

// HXReselect changes which part of the response is used.
func HXReselect(w http.ResponseWriter, selector string) { w.Header().Set("HX-Reselect", selector) }

// HXTrigger makes htmx fire a browser event after it handles the response.
func HXTrigger(w http.ResponseWriter, event string) { w.Header().Set("HX-Trigger", event) }

// VaryHTMX marks a response as depending on whether htmx made the request.
// Call it in any handler that returns a fragment to htmx and a full page to
// everyone else, so that caches keep the two apart.
func VaryHTMX(w http.ResponseWriter) { w.Header().Add("Vary", "HX-Request") }
