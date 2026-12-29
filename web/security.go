package web

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	"github.com/freddiehdxd/keel/config"
)

// SecurityOptions configures SecureHeaders. The zero value, plus Env, is a
// complete strict policy; the source lists exist for the few outside origins
// a site really needs.
type SecurityOptions struct {
	// Env is the mode the site runs in. HSTS is sent in production only.
	Env config.Env
	// FrameSources are origins the page may embed in a frame, for example
	// cloudflare.TurnstileOrigin.
	FrameSources []string
	// ImageSources are extra origins images may load from, for example a
	// file storage host. The site itself and data: URLs are always allowed.
	ImageSources []string
	// ConnectSources are extra origins scripts may connect to. The site
	// itself is always allowed.
	ConnectSources []string
	// MediaSources are extra origins video and audio may play from, for
	// example a file storage host. The site itself is always allowed.
	MediaSources []string
	// LocalPreviews lets a page show a picture or play a video the visitor
	// has just picked from their own device, before it is uploaded. It adds
	// blob: to the image and media sources and to nothing else. A blob:
	// address only ever points at data the page already holds, and scripts
	// still cannot be loaded from one.
	LocalPreviews bool
	// HSTSSubdomains adds includeSubDomains to the HSTS header. Turn it on
	// only when every subdomain of the site's domain is served over HTTPS.
	HSTSSubdomains bool
}

// sourcePattern is what an extra policy source must look like: an HTTPS
// origin and nothing else. Keywords such as 'unsafe-inline', wildcards and
// anything containing a separator are refused, so an option can never weaken
// the policy.
var sourcePattern = regexp.MustCompile(`^https://[a-z0-9]([a-z0-9.-]*[a-z0-9])?(:[0-9]{1,5})?$`)

// checkSources panics on a source that is not a plain HTTPS origin. It runs
// once at startup, when the middleware is built.
func checkSources(kind string, sources []string) {
	for _, s := range sources {
		if !sourcePattern.MatchString(s) {
			panic(fmt.Sprintf("web.SecureHeaders: %s source %q is not a plain https:// origin", kind, s))
		}
	}
}

// policyKey is the context key for the request's policy state.
type policyKey struct{}

// policyState is what SecureHeaders stores for a request.
type policyState struct {
	nonce  string
	static string // the policy to use if the response is publicly cached
}

// SecureHeaders sets the security headers every response gets:
//
//   - a strict Content Security Policy with a fresh nonce for each request.
//     Scripts run only if they carry the nonce; styles, fonts, images,
//     video, audio and connections come from the site itself; forms post
//     only to the site itself; the page cannot be framed.
//   - Strict-Transport-Security, in production only.
//   - X-Content-Type-Options, Referrer-Policy, X-Frame-Options,
//     Permissions-Policy and Cross-Origin-Opener-Policy.
//
// The nonce is available from Nonce; ui.Base puts it on its script tags.
// Development runs under the same policy as production, so a page that
// breaks the policy breaks on the developer's machine first.
func SecureHeaders(o SecurityOptions) func(http.Handler) http.Handler {
	checkSources("frame", o.FrameSources)
	checkSources("image", o.ImageSources)
	checkSources("connect", o.ConnectSources)
	checkSources("media", o.MediaSources)

	join := func(base string, extra []string) string {
		if len(extra) == 0 {
			return base
		}
		return base + " " + strings.Join(extra, " ")
	}
	// Everything except script-src is the same for every request.
	img, media := "img-src 'self' data:", "media-src 'self'"
	if o.LocalPreviews {
		img, media = img+" blob:", media+" blob:"
	}
	rest := []string{
		"style-src 'self'",
		join(img, o.ImageSources),
		join(media, o.MediaSources),
		"font-src 'self'",
		join("connect-src 'self'", o.ConnectSources),
	}
	if len(o.FrameSources) > 0 {
		rest = append(rest, "frame-src "+strings.Join(o.FrameSources, " "))
	}
	rest = append(rest,
		"form-action 'self'",
		"base-uri 'none'",
		"frame-ancestors 'none'",
		"manifest-src 'self'",
	)
	tail := "; " + strings.Join(rest, "; ")
	static := "default-src 'none'; script-src 'self'" + tail

	hsts := ""
	if o.Env == config.Production {
		hsts = "max-age=63072000"
		if o.HSTSSubdomains {
			hsts += "; includeSubDomains"
		}
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var b [16]byte
			if _, err := rand.Read(b[:]); err != nil {
				panic(err) // crypto/rand does not fail on supported platforms
			}
			nonce := base64.RawStdEncoding.EncodeToString(b[:])

			h := w.Header()
			h.Set("Content-Security-Policy", "default-src 'none'; script-src 'nonce-"+nonce+"' 'strict-dynamic'"+tail)
			if hsts != "" {
				h.Set("Strict-Transport-Security", hsts)
			}
			h.Set("X-Content-Type-Options", "nosniff")
			h.Set("Referrer-Policy", "strict-origin-when-cross-origin")
			h.Set("X-Frame-Options", "DENY")
			h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=(), payment=()")
			h.Set("Cross-Origin-Opener-Policy", "same-origin")

			ctx := context.WithValue(r.Context(), policyKey{}, &policyState{nonce: nonce, static: static})
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// Nonce returns the Content Security Policy nonce for this request, to be
// put on script tags. It is empty when SecureHeaders is not in use, or when
// the route uses StaticPolicy.
func Nonce(ctx context.Context) string {
	if st, ok := ctx.Value(policyKey{}).(*policyState); ok {
		return st.nonce
	}
	return ""
}

// StaticPolicy is for pages that a shared cache (Cloudflare) stores and
// serves to many visitors. A cached page would replay its nonce to everyone,
// so these pages get a fixed policy instead: scripts may load from the site
// itself, and Nonce returns "". Such pages cannot show widgets that need the
// nonce, such as Turnstile. Use it inside SecureHeaders, on the routes that
// are cached publicly.
func StaticPolicy(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if st, ok := r.Context().Value(policyKey{}).(*policyState); ok {
			w.Header().Set("Content-Security-Policy", st.static)
			r = r.WithContext(context.WithValue(r.Context(), policyKey{}, &policyState{static: st.static}))
		}
		next.ServeHTTP(w, r)
	})
}

// CSRF rejects state-changing requests that come from another site, using
// the standard library's http.CrossOriginProtection. Browsers label every
// request with where it came from (the Sec-Fetch-Site header, or Origin in
// older browsers); a POST, PUT, PATCH or DELETE labelled as coming from a
// different origin gets a 403. GET and HEAD are always allowed, so handlers
// must never change anything in response to them.
//
// A request with neither header is allowed: it comes from a tool, not a
// browser, and a tool does not carry a visitor's cookies.
func CSRF(next http.Handler) http.Handler {
	protection := http.NewCrossOriginProtection()
	protection.SetDenyHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Error(w, r, http.StatusForbidden)
	}))
	return protection.Handler(next)
}
