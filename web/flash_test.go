package web

import (
	"encoding/base64"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// flashRun serves one request through Flash and returns the response. cookies
// are sent with the request.
func flashRun(secure bool, header map[string]string, cookies []*http.Cookie, fn http.HandlerFunc) *httptest.ResponseRecorder {
	r := httptest.NewRequest("POST", "/x", nil)
	for k, v := range header {
		r.Header.Set(k, v)
	}
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	Flash(secure)(fn).ServeHTTP(rec, r)
	return rec
}

// setFlashCookie returns the flash cookie set by a response, or nil.
func setFlashCookie(rec *httptest.ResponseRecorder) *http.Cookie {
	for _, c := range rec.Result().Cookies() {
		if strings.HasSuffix(c.Name, "keel_flash") {
			return c
		}
	}
	return nil
}

// take runs a second request carrying cookie and returns what TakeFlash gives
// and the response.
func take(secure bool, cookie *http.Cookie) ([]Message, *httptest.ResponseRecorder) {
	var got []Message
	rec := flashRun(secure, nil, []*http.Cookie{cookie}, func(w http.ResponseWriter, r *http.Request) {
		got = TakeFlash(w, r)
	})
	return got, rec
}

func TestFlashTravelsByCookieAcrossARedirect(t *testing.T) {
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		http.Redirect(w, r, "/next", http.StatusSeeOther)
	})
	c := setFlashCookie(rec)
	if c == nil {
		t.Fatal("no flash cookie on the redirect")
	}
	if c.Name != "__Host-keel_flash" || !c.Secure || !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.MaxAge != 300 {
		t.Errorf("cookie attributes: %+v", c)
	}
	got, next := take(true, c)
	if len(got) != 1 || got[0] != (Message{KindSuccess, "Saved."}) {
		t.Fatalf("next page got %+v", got)
	}
	if next.Header().Get("Cache-Control") != "no-store" {
		t.Error("a page showing a one-time message may be stored")
	}
	cleared := setFlashCookie(next)
	if cleared == nil || cleared.MaxAge >= 0 {
		t.Errorf("the cookie was not cleared: %+v", cleared)
	}
}

func TestFlashCookieNameWithoutHTTPS(t *testing.T) {
	rec := flashRun(false, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindNotice, "Hello.")
		http.Redirect(w, r, "/next", http.StatusSeeOther)
	})
	c := setFlashCookie(rec)
	if c == nil || c.Name != "keel_flash" || c.Secure {
		t.Fatalf("cookie: %+v", c)
	}
}

// On an htmx request that stays on the page the message shows now, as a
// toast, and no cookie is left to show it a second time.
func TestFlashOnAnHTMXRequestIsAToast(t *testing.T) {
	rec := flashRun(true, map[string]string{"HX-Request": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("HX-Trigger", "rowSaved, other")
		Notify(w, r, KindSuccess, "Saved.")
		Notify(w, r, KindWarning, "Check the date.")
		_, _ = w.Write([]byte("<tr></tr>"))
	})
	if setFlashCookie(rec) != nil {
		t.Error("a cookie was set as well as the toast")
	}
	header := rec.Header().Get("HX-Trigger")
	msgs := toastFrom(t, header)
	if len(msgs) != 2 || msgs[0].Text != "Saved." || msgs[1].Kind != KindWarning {
		t.Fatalf("toast = %+v", msgs)
	}
	if !strings.Contains(header, `"rowSaved"`) || !strings.Contains(header, `"other"`) {
		t.Errorf("the handler's own events were lost: %s", header)
	}
}

func TestFlashMergesWithAJSONTrigger(t *testing.T) {
	rec := flashRun(true, map[string]string{"HX-Request": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("HX-Trigger", `{"rowSaved":{"id":7}}`)
		Notify(w, r, KindSuccess, "Saved.")
		w.WriteHeader(http.StatusOK)
	})
	header := rec.Header().Get("HX-Trigger")
	if len(toastFrom(t, header)) != 1 || !strings.Contains(header, `"rowSaved":{"id":7}`) {
		t.Errorf("merged header: %s", header)
	}
}

// htmx never sees the headers of a redirect, and a toast raised on a page
// that is about to unload is lost. In every case where the browser goes
// somewhere else the message must travel by cookie.
func TestFlashOnAnHTMXRequestThatNavigatesUsesTheCookie(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"303": func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/next", http.StatusSeeOther) },
		"HX-Redirect": func(w http.ResponseWriter, r *http.Request) {
			HXRedirect(w, "/next")
			w.WriteHeader(http.StatusOK)
		},
		"HX-Location": func(w http.ResponseWriter, r *http.Request) {
			HXLocation(w, "/next")
			w.WriteHeader(http.StatusOK)
		},
		"HX-Refresh": func(w http.ResponseWriter, r *http.Request) {
			HXRefresh(w)
			w.WriteHeader(http.StatusOK)
		},
	}
	for name, respond := range cases {
		rec := flashRun(true, map[string]string{"HX-Request": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
			Notify(w, r, KindSuccess, "Saved.")
			respond(w, r)
		})
		if setFlashCookie(rec) == nil {
			t.Errorf("%s: no cookie", name)
		}
		if strings.Contains(rec.Header().Get("HX-Trigger"), ToastEvent) {
			t.Errorf("%s: a toast was raised on a page that is going away", name)
		}
	}
}

// htmx sends the same headers for a boosted page load and for a link that
// replaces one part of the page (hx-boost with hx-select), so the server
// cannot tell them apart. Every htmx request that stays on the page gets the
// toast; it works in both cases.
func TestFlashOnABoostedRequestIsAToast(t *testing.T) {
	rec := flashRun(true, map[string]string{"HX-Request": "true", "HX-Boosted": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		w.WriteHeader(http.StatusOK)
	})
	if setFlashCookie(rec) != nil || len(toastFrom(t, rec.Header().Get("HX-Trigger"))) != 1 {
		t.Errorf("cookie %v, trigger %q", setFlashCookie(rec), rec.Header().Get("HX-Trigger"))
	}
}

// When htmx restores a page from history it replaces everything, and the new
// page reads the cookie.
func TestFlashOnAHistoryRestoreUsesTheCookie(t *testing.T) {
	rec := flashRun(true, map[string]string{"HX-Request": "true", "HX-History-Restore-Request": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		w.WriteHeader(http.StatusOK)
	})
	if setFlashCookie(rec) == nil || rec.Header().Get("HX-Trigger") != "" {
		t.Errorf("cookie %v, trigger %q", setFlashCookie(rec), rec.Header().Get("HX-Trigger"))
	}
}

// A response that carries one visitor's message must never be stored for
// everyone, even when the handler marked the page as public. The flash is
// decided after the handler's headers are set, so it has the last word.
func TestAResponseWithAOneTimeMessageIsNeverPubliclyCacheable(t *testing.T) {
	public := func(w http.ResponseWriter) {
		w.Header().Set("Cache-Control", "public, max-age=60")
		w.Header().Set("CDN-Cache-Control", "max-age=3600")
	}
	check := func(name string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Errorf("%s: Cache-Control = %q, want no-store", name, cc)
		}
		if cdn := rec.Header().Get("CDN-Cache-Control"); cdn != "" {
			t.Errorf("%s: CDN-Cache-Control = %q, want none", name, cdn)
		}
	}
	// The message leaves in a cookie.
	check("cookie", flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		public(w)
		_, _ = w.Write([]byte("page"))
	}))
	// The message is in the page body.
	check("taken", flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		_ = TakeFlash(w, r)
		public(w)
		_, _ = w.Write([]byte("page with the message"))
	}))
	// The message is in a header of an htmx response.
	check("toast", flashRun(true, map[string]string{"HX-Request": "true"}, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Saved.")
		public(w)
		_, _ = w.Write([]byte("fragment"))
	}))
	// A request with nothing to say leaves the handler's choice alone.
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		_ = TakeFlash(w, r)
		public(w)
		_, _ = w.Write([]byte("public page"))
	})
	if rec.Header().Get("Cache-Control") != "public, max-age=60" || rec.Header().Get("CDN-Cache-Control") != "max-age=3600" {
		t.Errorf("a page with no message lost its caching: %q", rec.Header().Get("Cache-Control"))
	}
}

// A message added and rendered by the same request shows once: the page that
// takes it leaves nothing behind.
func TestFlashTakenInTheSameRequestLeavesNoCookie(t *testing.T) {
	var first, second []Message
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindError, "That name is taken.")
		first = TakeFlash(w, r)
		second = TakeFlash(w, r)
		_, _ = w.Write([]byte("page"))
	})
	if len(first) != 1 || first[0].Text != "That name is taken." {
		t.Fatalf("first take: %+v", first)
	}
	if second != nil {
		t.Errorf("second take: %+v", second)
	}
	if c := setFlashCookie(rec); c != nil && c.MaxAge >= 0 {
		t.Errorf("a cookie was left behind: %+v", c)
	}
}

func TestFlashKeepsUnreadMessagesWhenAddingMore(t *testing.T) {
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "One.")
		http.Redirect(w, r, "/a", http.StatusSeeOther)
	})
	rec = flashRun(true, nil, []*http.Cookie{setFlashCookie(rec)}, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Two.")
		http.Redirect(w, r, "/b", http.StatusSeeOther)
	})
	got, _ := take(true, setFlashCookie(rec))
	if len(got) != 2 || got[0].Text != "One." || got[1].Text != "Two." {
		t.Fatalf("got %+v", got)
	}
}

func TestFlashLimits(t *testing.T) {
	long := strings.Repeat("é", 500)
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		for i := 0; i < 9; i++ {
			Notify(w, r, MessageKind("shouting"), long)
		}
		http.Redirect(w, r, "/next", http.StatusSeeOther)
	})
	c := setFlashCookie(rec)
	if c == nil {
		t.Fatal("no cookie")
	}
	if len(c.Value) > 4000 {
		t.Errorf("the cookie value is %d bytes", len(c.Value))
	}
	got, _ := take(true, c)
	if len(got) != 4 {
		t.Fatalf("%d messages kept, want 4", len(got))
	}
	for _, m := range got {
		if m.Kind != KindNotice {
			t.Errorf("an unknown kind was kept: %q", m.Kind)
		}
		if n := len([]rune(m.Text)); n != 200 {
			t.Errorf("text is %d characters, want 200", n)
		}
	}
}

func TestFlashIgnoresABrokenCookie(t *testing.T) {
	for _, value := range []string{
		"not base64 !!",
		base64.RawURLEncoding.EncodeToString([]byte("not json")),
		base64.RawURLEncoding.EncodeToString([]byte(`{"k":"error"}`)),
		strings.Repeat("A", 9000),
	} {
		got, rec := take(true, &http.Cookie{Name: "__Host-keel_flash", Value: value})
		if got != nil {
			t.Errorf("%.20q gave %+v", value, got)
		}
		if c := setFlashCookie(rec); c == nil || c.MaxAge >= 0 {
			t.Errorf("%.20q: the broken cookie was not cleared", value)
		}
	}
}

func TestTakeFlashWithNothingDoesNotTouchTheResponse(t *testing.T) {
	got, rec := take(true, &http.Cookie{Name: "other", Value: "x"})
	if got != nil || setFlashCookie(rec) != nil || rec.Header().Get("Cache-Control") != "" {
		t.Errorf("got %+v, cookie %v, cache %q", got, setFlashCookie(rec), rec.Header().Get("Cache-Control"))
	}
}

func TestFlashIsSafeToNest(t *testing.T) {
	var got []Message
	h := Flash(true)(Flash(true)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindSuccess, "Once.")
		http.Redirect(w, r, "/next", http.StatusSeeOther)
	})))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/x", nil))
	got, _ = take(true, setFlashCookie(rec))
	if len(got) != 1 {
		t.Fatalf("nested middleware gave %+v", got)
	}
}

func TestFlashWithoutTheMiddleware(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	if got := TakeFlash(httptest.NewRecorder(), r); got != nil {
		t.Errorf("TakeFlash without the middleware gave %+v", got)
	}
	defer func() {
		v := recover()
		if v == nil || !strings.Contains(v.(string), "web.Flash") {
			t.Errorf("Notify without the middleware: %v", v)
		}
	}()
	Notify(httptest.NewRecorder(), r, KindNotice, "lost")
}

// Streaming responses flush through the wrapper.
func TestFlashWriterFlushes(t *testing.T) {
	rec := flashRun(true, nil, nil, func(w http.ResponseWriter, r *http.Request) {
		Notify(w, r, KindNotice, "Streaming.")
		f, ok := w.(http.Flusher)
		if !ok {
			t.Fatal("the wrapped writer cannot flush")
		}
		_, _ = w.Write([]byte("data: 1\n\n"))
		f.Flush()
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("ResponseController.Flush: %v", err)
		}
	})
	if !rec.Flushed || setFlashCookie(rec) == nil {
		t.Errorf("flushed %v, cookie %v", rec.Flushed, setFlashCookie(rec))
	}
}
