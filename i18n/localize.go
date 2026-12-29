package i18n

import (
	"context"
	"net/http"
	"net/url"
	"strings"

	"github.com/freddiehdxd/keel/ui"
)

// CookieName is the cookie that remembers the language a visitor chose with
// the switcher. It holds a language tag and nothing else. It is set only
// when the visitor asks for a language, so it needs no consent: it does what
// they asked and nothing more.
const CookieName = "keel_lang"

// ChoiceParam is the query parameter the switcher's links carry:
// /es/pricing?lang=es. Localize remembers the choice and redirects to the
// address without it, so the parameter never stays in the address bar.
const ChoiceParam = "lang"

// cookieMaxAge is how long a choice is remembered: one year.
const cookieMaxAge = 365 * 24 * 60 * 60

// state is what Localize keeps for one request.
type state struct {
	bundle *Bundle
	// original is the path the visitor asked for, language included.
	original string
	// escaped is the same path as it was sent, with its encoding.
	escaped string
	// query is the request's query string.
	query string
	// accept is what the browser says the visitor reads.
	accept string
	// chosen is the language the visitor picked earlier, or "".
	chosen string
}

// stateKey is the context key under which Localize keeps its state.
type stateKey struct{}

// stateOf returns the state Localize put in ctx, or nil.
func stateOf(ctx context.Context) *state {
	st, _ := ctx.Value(stateKey{}).(*state)
	return st
}

// From returns the site's Bundle for a request that passed through Localize,
// or nil.
func From(ctx context.Context) *Bundle {
	if st := stateOf(ctx); st != nil {
		return st.bundle
	}
	return nil
}

// Original returns the path the visitor asked for, with its language:
// "/es/pricing" where r.URL.Path is "/pricing". Use it for anything that
// must match the address bar. Without Localize it is r.URL.Path.
func Original(r *http.Request) string {
	if st := stateOf(r.Context()); st != nil {
		return st.original
	}
	return r.URL.Path
}

// Path returns the address of a page in the language of the request:
// Path(ctx, "/pricing") is "/es/pricing" on a Spanish page and "/pricing"
// on a page in the default language. Use it for every link, form action and
// redirect to a page of the site. See Bundle.PathFor for what it leaves
// unchanged. Without Localize it returns path as it is.
func Path(ctx context.Context, path string) string {
	st := stateOf(ctx)
	if st == nil {
		return path
	}
	return st.bundle.PathFor(ui.Lang(ctx), path)
}

// Localize is the middleware that gives each request its language. Mount it
// outermost, before web.Errors, so that error pages are in the visitor's
// language too.
//
// The language is the first part of the address. For /es/pricing it sets
// Spanish (ui.Lang, and so ui.T), and hands the request on with the path
// /pricing, so the site's routes are written once, without languages.
// Original gives the address as the visitor wrote it. The default language
// has no prefix: /pricing is the English page, and /en/pricing redirects
// there (308), so that each page has one address. /es redirects to /es/.
//
// Only the languages the site lists are prefixes, written exactly as its
// addresses write them: /fr/pricing and /ES/pricing go to the router as
// they are and get its 404. Paths with no language versions (DefaultSkip
// and Options.Skip) are passed on untouched, and so is any path that does
// not start with exactly one slash.
//
// A visitor is never moved to another language because of what their
// browser prefers: that would hide pages from search engines and change
// what a shared link shows. Three things do choose the language of an
// address that names none:
//
//   - The switcher. Its links carry ?lang=es; Localize stores the choice
//     in a cookie (CookieName) and redirects to the clean address.
//   - That choice, afterwards. A page load of /pricing by a visitor who
//     chose Spanish is redirected to /es/pricing (302, never stored).
//   - The page a form or a script's request came from. A form on
//     /es/login that posts to /login is answered in Spanish, where it is,
//     because a post cannot be redirected without losing what it carries.
//     The page is read from the Referer header and counts only when it is
//     on the same host.
//
// A shared cache in front of the site sees none of this for a page it
// already holds: a visitor who chose Spanish and asks for a cached /pricing
// gets the English page, with the switcher on it. The redirects made here
// are marked so that they are never stored.
//
// A redirect that a handler or the router makes to a path of the site is
// kept in the request's language: on a Spanish page, a redirect to /account
// leaves as /es/account. The same goes for the htmx headers that name an
// address. Addresses of other sites are never touched.
//
// # Routers
//
// Localize changes r.URL.Path (and r.URL.RawPath, when the address has
// encoded characters) on a copy of the request before the router sees it.
//
// With http.ServeMux, wrap the mux: b.Localize(mux).
//
// With chi, wrap the router the same way, or make it the first middleware
// of the top-level router: r.Use(b.Localize). Both work because chi reads
// the path from the request when routing starts: at the top level its route
// context holds no path yet, so it routes on r.URL.RawPath, or r.URL.Path
// when that is empty. It does not work inside r.Route, r.Group after a
// Mount, or a sub-router, where chi has already taken its path: there the
// prefix would still be in the way.
func (b *Bundle) Localize(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if !plain(path) || b.skipped(path) {
			next.ServeHTTP(w, r)
			return
		}
		// The prefix must be there in the address as it was sent, not only
		// after decoding: /%65s/pricing is not a Spanish address.
		escaped := r.URL.EscapedPath()
		lang, rest, prefixed := b.cut(path)
		_, restEscaped, sent := b.cut(escaped)
		if prefixed && (!sent || !plain(rest) || !plain(restEscaped) || b.skipped(rest)) {
			next.ServeHTTP(w, r)
			return
		}
		if !prefixed {
			rest, restEscaped = path, escaped
		}
		st := &state{bundle: b, original: path, escaped: escaped, query: r.URL.RawQuery, accept: r.Header.Get("Accept-Language"), chosen: b.chosen(r)}
		page := r.Method == http.MethodGet || r.Method == http.MethodHead

		// The visitor used the switcher: remember it and show the clean
		// address.
		if page {
			if pick, query, ok := b.choice(r.URL.RawQuery); ok {
				http.SetCookie(w, &http.Cookie{
					Name: CookieName, Value: pick, Path: "/", MaxAge: cookieMaxAge,
					HttpOnly: true, Secure: b.secure, SameSite: http.SameSiteLaxMode,
				})
				w.Header().Set("Cache-Control", "no-store")
				redirect(w, http.StatusSeeOther, b.withPrefix(pick, restEscaped), query)
				return
			}
		}

		if prefixed {
			switch {
			case lang == b.def:
				// One address for each page: the default language has none
				// with a prefix.
				redirect(w, http.StatusPermanentRedirect, restEscaped, r.URL.RawQuery)
			case rest == "/" && !strings.HasSuffix(path, "/"):
				redirect(w, http.StatusPermanentRedirect, b.withPrefix(lang, "/"), r.URL.RawQuery)
			default:
				u := *r.URL
				u.Path = rest
				if u.RawPath != "" {
					u.RawPath = restEscaped
				}
				b.serve(next, w, r, st, lang, &u)
			}
			return
		}

		lang = b.def
		if !page || fromScript(r) {
			// Answered where it is, in the language of the page it came
			// from, or failing that the language the visitor chose.
			if from, ok := b.cameFrom(r); ok {
				lang = from
			} else if st.chosen != "" {
				lang = st.chosen
			}
		} else if st.chosen != "" && st.chosen != b.def {
			h := w.Header()
			h.Add("Vary", "Cookie")
			h.Set("Cache-Control", "no-store")
			redirect(w, http.StatusFound, b.withPrefix(st.chosen, escaped), r.URL.RawQuery)
			return
		}
		b.serve(next, w, r, st, lang, nil)
	})
}

// serve hands the request on with its language set. u, when not nil, is the
// address with the language taken off.
func (b *Bundle) serve(next http.Handler, w http.ResponseWriter, r *http.Request, st *state, lang string, u *url.URL) {
	ctx := ui.WithLang(context.WithValue(r.Context(), stateKey{}, st), lang)
	r = r.WithContext(ctx)
	if u != nil {
		r.URL = u
	}
	if lang != b.def {
		w = &langWriter{ResponseWriter: w, bundle: b, lang: lang}
	}
	next.ServeHTTP(w, r)
}

// withPrefix puts a language in front of an escaped path. The default
// language has none.
func (b *Bundle) withPrefix(lang, escaped string) string {
	if lang == b.def {
		return escaped
	}
	if escaped == "/" {
		return "/" + b.prefix[lang] + "/"
	}
	return "/" + b.prefix[lang] + escaped
}

// redirect answers with a redirect to a path on this site. Whatever the
// path, the address written starts with exactly one slash, so a browser
// can never read it as the name of another site.
func redirect(w http.ResponseWriter, code int, escapedPath, rawQuery string) {
	loc := "/" + strings.TrimLeft(escapedPath, `/\`)
	if rawQuery != "" {
		loc += "?" + rawQuery
	}
	w.Header().Set("Location", loc)
	w.WriteHeader(code)
}

// chosen returns the language the visitor picked earlier, or "" when they
// did not, or when the cookie names a language the site does not offer.
func (b *Bundle) chosen(r *http.Request) string {
	c, err := r.Cookie(CookieName)
	if err != nil || !b.Has(c.Value) {
		return ""
	}
	return c.Value
}

// choice looks for the switcher's parameter in a query string. When it
// names one of the site's languages, choice returns that language and the
// query without the parameter.
func (b *Bundle) choice(rawQuery string) (lang, rest string, ok bool) {
	if !strings.Contains(rawQuery, ChoiceParam) {
		return "", rawQuery, false
	}
	var kept []string
	for _, pair := range strings.Split(rawQuery, "&") {
		key, value, _ := strings.Cut(pair, "=")
		if k, err := url.QueryUnescape(key); err != nil || k != ChoiceParam {
			kept = append(kept, pair)
			continue
		}
		if v, err := url.QueryUnescape(value); err == nil && b.Has(v) {
			lang, ok = v, true
		}
	}
	if !ok {
		return "", rawQuery, false
	}
	return lang, strings.Join(kept, "&"), true
}

// fromScript reports whether a request was made by a script on a page
// (fetch, htmx) and not by the browser loading a page. Browsers say which
// in the Sec-Fetch-Mode header; without it the request counts as a page
// load.
func fromScript(r *http.Request) bool {
	mode := r.Header.Get("Sec-Fetch-Mode")
	return mode != "" && mode != "navigate"
}

// cameFrom returns the language of the page a request came from, read from
// the Referer header. Only a page on the same host counts.
func (b *Bundle) cameFrom(r *http.Request) (string, bool) {
	ref := r.Header.Get("Referer")
	if ref == "" || len(ref) > 2048 {
		return "", false
	}
	u, err := url.Parse(ref)
	if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) || !plain(u.Path) {
		return "", false
	}
	if lang, _, ok := b.cut(u.Path); ok {
		return lang, true
	}
	return b.def, true
}

// addressHeaders are the response headers that name an address the browser
// will go to or show.
var addressHeaders = []string{"Location", "Hx-Redirect", "Hx-Location", "Hx-Push-Url", "Hx-Replace-Url"}

// langWriter keeps the addresses a response sends the browser to in the
// request's language.
type langWriter struct {
	http.ResponseWriter
	bundle *Bundle
	lang   string
	done   bool
}

// fix puts the language in front of every address header that holds a path
// of the site without one. It runs once, just before the headers are sent.
func (w *langWriter) fix() {
	if w.done {
		return
	}
	w.done = true
	h := w.Header()
	for _, name := range addressHeaders {
		v := h.Get(name)
		if !plain(v) {
			continue
		}
		p, _ := splitTail(v)
		if _, _, named := w.bundle.cut(p); named {
			// The handler chose a language itself.
			continue
		}
		if to := w.bundle.PathFor(w.lang, v); to != v {
			h.Set(name, to)
		}
	}
}

// WriteHeader fixes the address headers and sends the status.
func (w *langWriter) WriteHeader(code int) {
	w.fix()
	w.ResponseWriter.WriteHeader(code)
}

// Write fixes the address headers before the first byte of the body.
func (w *langWriter) Write(p []byte) (int, error) {
	w.fix()
	return w.ResponseWriter.Write(p)
}

// Flush passes through to the underlying writer, which streaming responses
// need.
func (w *langWriter) Flush() {
	w.fix()
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *langWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
