package web

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRecoverWithCallsTheHookAfterAPanic(t *testing.T) {
	var got any
	var path string
	calls := 0
	hook := func(r *http.Request, recovered any) {
		calls++
		got, path = recovered, r.URL.Path
	}
	h := RecoverWith(quietLogger(), hook)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/boom" {
			panic("kaboom")
		}
		_, _ = io.WriteString(w, "fine")
	}))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "kaboom") {
		t.Fatalf("panic detail was sent to the client: %s", rec.Body.String())
	}
	if calls != 1 || got != "kaboom" || path != "/boom" {
		t.Fatalf("hook: calls=%d recovered=%v path=%q", calls, got, path)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ok", nil))
	if rec.Code != 200 || rec.Body.String() != "fine" || calls != 1 {
		t.Fatalf("a request that did not panic: %d %q, hook calls=%d", rec.Code, rec.Body.String(), calls)
	}
}

func TestRecoverWithSurvivesAHookThatPanics(t *testing.T) {
	h := RecoverWith(quietLogger(), func(*http.Request, any) { panic("the hook is broken") })(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestRecoverWithPassesAbortThroughWithoutTheHook(t *testing.T) {
	calls := 0
	h := RecoverWith(quietLogger(), func(*http.Request, any) { calls++ })(
		http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Fatalf("recovered %v, want http.ErrAbortHandler to pass through", v)
		}
		if calls != 0 {
			t.Fatalf("the hook ran for an aborted response")
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestRecoverWithANilHookIsRecover(t *testing.T) {
	h := RecoverWith(quietLogger(), nil)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") }))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want 500", rec.Code)
	}
}

func TestRecoverWithDoesNotWriteAfterTheResponseStarted(t *testing.T) {
	calls := 0
	h := RecoverWith(quietLogger(), func(*http.Request, any) { calls++ })(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "partial")
		panic("late")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusAccepted || rec.Body.String() != "partial" {
		t.Fatalf("a second response was written: %d %q", rec.Code, rec.Body.String())
	}
	if calls != 1 {
		t.Fatalf("hook calls = %d, want 1", calls)
	}
}
