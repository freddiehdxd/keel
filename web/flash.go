package web

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
)

// Limits on one-time messages. They keep the cookie well inside what every
// browser accepts.
const (
	flashMaxMessages = 4
	flashMaxRunes    = 200
	flashMaxValue    = 3800
	flashMaxAge      = 300 // seconds
)

// flashState is what Flash keeps for one request.
type flashState struct {
	secure  bool
	request *http.Request
	// pending are messages added by Notify and not yet delivered.
	pending []Message
	// cookieTaken is set once the request's cookie has been read by
	// TakeFlash, so it is not shown twice.
	cookieTaken bool
	// decided is set once the response has started.
	decided bool
	// personal is set once the response carries something meant for this
	// visitor alone: a message in the page, in a header or in a cookie.
	personal bool
}

// flashKey is the context key under which Flash keeps its state.
type flashKey struct{}

// Flash is the middleware behind one-time messages: Notify and TakeFlash work
// on requests that pass through it. secure says whether the site is served
// over HTTPS (SiteConfig.Secure); it selects the cookie's name and Secure
// attribute. Nesting it is harmless: an inner Flash does nothing.
//
// A handler calls Notify to tell the visitor something ("Saved."). How the
// message travels is decided when the response starts, because only then is
// it known where the browser is going:
//
//   - a redirect, or an htmx instruction to go elsewhere (HX-Redirect,
//     HX-Location, HX-Refresh): a short-lived cookie, read by the next page;
//   - any other htmx request, boosted or not: a toast now, through the
//     HX-Trigger header, merged with the handler's own events;
//   - anything else, and an htmx restore from history: the cookie.
//
// A response that carries a message, in the page, in a header or in the
// cookie, is marked no-store when it starts, whatever caching headers the
// handler set: one visitor's message must never be stored for everyone.
//
// The cookie is HttpOnly and SameSite=Lax, lives five minutes, and carries
// the __Host- prefix on HTTPS so another subdomain cannot plant one. It is
// not signed: its text is only ever shown escaped, to the browser that holds
// it.
func Flash(secure bool) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if _, ok := r.Context().Value(flashKey{}).(*flashState); ok {
				next.ServeHTTP(w, r)
				return
			}
			st := &flashState{secure: secure}
			r = r.WithContext(context.WithValue(r.Context(), flashKey{}, st))
			st.request = r
			fw := &flashWriter{ResponseWriter: w, st: st}
			next.ServeHTTP(fw, r)
			// A handler that wrote nothing gets an implicit 200.
			fw.decide(http.StatusOK)
		})
	}
}

// Notify queues a message for the visitor. See Flash for how it is delivered.
// An unknown kind becomes KindNotice, and long text is cut. It panics on a
// request that did not pass through Flash, because the message would
// otherwise be lost without a trace.
func Notify(w http.ResponseWriter, r *http.Request, kind MessageKind, text string) {
	st, ok := r.Context().Value(flashKey{}).(*flashState)
	if !ok {
		panic("web.Notify: the request did not pass through the web.Flash middleware")
	}
	if m, ok := cleanMessage(Message{Kind: kind, Text: text}); ok {
		st.pending = append(st.pending, m)
	}
}

// TakeFlash returns the one-time messages for this page: those carried by the
// cookie from an earlier request and those queued by Notify in this one. It
// clears both, so each message is shown once, and marks the response as not
// to be stored. Call it before the response starts, while building the page.
// It returns nil when there is nothing, and on a request that did not pass
// through Flash.
func TakeFlash(w http.ResponseWriter, r *http.Request) []Message {
	st, ok := r.Context().Value(flashKey{}).(*flashState)
	if !ok {
		return nil
	}
	var msgs []Message
	if !st.cookieTaken {
		st.cookieTaken = true
		if c, err := r.Cookie(flashCookieName(st.secure)); err == nil {
			msgs = decodeFlash(c.Value)
			http.SetCookie(w, flashCookie(st.secure, "", -1))
			st.personal = true
		}
	}
	msgs = append(msgs, st.pending...)
	st.pending = nil
	if len(msgs) > 0 {
		st.personal = true
	}
	if st.personal {
		// Also enforced when the response starts, in case the handler sets
		// its own caching headers after this.
		w.Header().Set("Cache-Control", "no-store")
	}
	if len(msgs) == 0 {
		return nil
	}
	return msgs
}

// flashCookieName returns the cookie's name.
func flashCookieName(secure bool) string {
	if secure {
		return "__Host-keel_flash"
	}
	return "keel_flash"
}

// flashCookie builds the cookie. A negative maxAge deletes it.
func flashCookie(secure bool, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     flashCookieName(secure),
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		Secure:   secure,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	}
}

// cleanMessage applies the limits to one message. It reports false for a
// message with no text.
func cleanMessage(m Message) (Message, bool) {
	if m.Text == "" {
		return m, false
	}
	if !m.Kind.valid() {
		m.Kind = KindNotice
	}
	if r := []rune(m.Text); len(r) > flashMaxRunes {
		m.Text = string(r[:flashMaxRunes])
	}
	return m, true
}

// encodeFlash returns the cookie value for msgs, dropping the oldest until
// the value fits.
func encodeFlash(msgs []Message) string {
	if len(msgs) > flashMaxMessages {
		msgs = msgs[len(msgs)-flashMaxMessages:]
	}
	for len(msgs) > 0 {
		data, err := json.Marshal(msgs)
		if err != nil {
			return ""
		}
		if value := base64.RawURLEncoding.EncodeToString(data); len(value) <= flashMaxValue {
			return value
		}
		msgs = msgs[1:]
	}
	return ""
}

// decodeFlash reads a cookie value. Anything that is not what encodeFlash
// writes gives nil: the cookie comes from the browser and is not trusted.
func decodeFlash(value string) []Message {
	if len(value) > flashMaxValue {
		return nil
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil
	}
	var raw []Message
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil
	}
	var msgs []Message
	for _, m := range raw {
		if m, ok := cleanMessage(m); ok && len(msgs) < flashMaxMessages {
			msgs = append(msgs, m)
		}
	}
	return msgs
}

// flashWriter delivers pending messages at the moment the response starts.
type flashWriter struct {
	http.ResponseWriter
	st *flashState
}

// decide delivers the pending messages, once, for a response with status.
// It runs when the response starts, after the handler has set its headers,
// so it also has the last word on caching: a response that carries one
// visitor's message is never left marked as storable for everyone.
func (w *flashWriter) decide(status int) {
	st := w.st
	if st.decided {
		return
	}
	st.decided = true
	h := w.Header()
	if len(st.pending) > 0 {
		st.personal = true
		leaving := (status >= 300 && status < 400) ||
			h.Get("HX-Redirect") != "" || h.Get("HX-Location") != "" || h.Get("HX-Refresh") != ""
		if IsHTMX(st.request) && !IsHistoryRestore(st.request) && !leaving {
			h.Set("HX-Trigger", toastHeader(h.Get("HX-Trigger"), st.pending))
		} else {
			msgs := st.pending
			if !st.cookieTaken {
				// Keep what an earlier request left and this one did not show.
				if c, err := st.request.Cookie(flashCookieName(st.secure)); err == nil {
					msgs = append(decodeFlash(c.Value), msgs...)
				}
			}
			if value := encodeFlash(msgs); value != "" {
				http.SetCookie(w.ResponseWriter, flashCookie(st.secure, value, flashMaxAge))
			}
		}
		st.pending = nil
	}
	if st.personal {
		h.Set("Cache-Control", "no-store")
		h.Del("CDN-Cache-Control")
		h.Del("Cloudflare-CDN-Cache-Control")
	}
}

// WriteHeader delivers pending messages before the status line goes out.
func (w *flashWriter) WriteHeader(status int) {
	if status >= 200 {
		w.decide(status)
	}
	w.ResponseWriter.WriteHeader(status)
}

// Write delivers pending messages before the first byte of the body.
func (w *flashWriter) Write(p []byte) (int, error) {
	w.decide(http.StatusOK)
	return w.ResponseWriter.Write(p)
}

// Flush passes through to the underlying writer, which streaming responses
// such as server-sent events rely on.
func (w *flashWriter) Flush() {
	w.decide(http.StatusOK)
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *flashWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }
