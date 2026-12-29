package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

func quietLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestListenIsLoopbackOnly(t *testing.T) {
	ln, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	addr := ln.Addr().(*net.TCPAddr)
	if !addr.IP.Equal(net.IPv4(127, 0, 0, 1)) {
		t.Fatalf("listening on %s, want 127.0.0.1", addr.IP)
	}
}

func TestRunFailsPromptlyWhenPortIsTaken(t *testing.T) {
	ln, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	port := ln.Addr().(*net.TCPAddr).Port

	done := make(chan error, 1)
	go func() {
		done <- Run(context.Background(), Config{Port: port, ShutdownTimeout: time.Second}, http.NotFoundHandler(), quietLogger())
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("Run returned nil for a port that is in use")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Run did not return for a port that is in use")
	}
}

func TestRunRejectsInvalidPort(t *testing.T) {
	for _, port := range []int{0, -1, 70000} {
		err := Run(context.Background(), Config{Port: port}, http.NotFoundHandler(), quietLogger())
		if err == nil {
			t.Errorf("Run accepted port %d", port)
		}
	}
}

func TestShutdownLetsInFlightRequestsFinish(t *testing.T) {
	ln, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(300 * time.Millisecond)
		_, _ = io.WriteString(w, "finished")
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln, Config{ShutdownTimeout: 5 * time.Second}, h, quietLogger()) }()

	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- result{err: err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		got <- result{body: string(b), err: err}
	}()

	<-started
	cancel() // the same path a SIGTERM takes

	r := <-got
	if r.err != nil || r.body != "finished" {
		t.Fatalf("in-flight request: body=%q err=%v", r.body, r.err)
	}
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serve returned %v after a clean shutdown", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not return after shutdown")
	}
	// New connections are refused once shut down.
	if _, err := http.Get("http://" + ln.Addr().String() + "/"); err == nil {
		t.Fatal("server still accepts connections after shutdown")
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	l := config.NewLoaderFrom(func(string) (string, bool) { return "", false })
	cfg := LoadConfig(l)
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	if cfg.Port != 8080 || cfg.ShutdownTimeout != 15*time.Second {
		t.Fatalf("cfg = %+v", cfg)
	}
}

func TestNewLoggerFormat(t *testing.T) {
	var prod, dev bytes.Buffer
	NewLogger(config.Production, &prod).Info("hello", "k", "v")
	NewLogger(config.Development, &dev).Info("hello", "k", "v")
	var m map[string]any
	if err := json.Unmarshal(prod.Bytes(), &m); err != nil {
		t.Fatalf("production log is not JSON: %s", prod.String())
	}
	if json.Unmarshal(dev.Bytes(), &m) == nil {
		t.Fatalf("development log should be text, got JSON: %s", dev.String())
	}
}

// chain applies middleware in the order a site lists them.
func chain(h http.Handler, mws ...func(http.Handler) http.Handler) http.Handler {
	for i := len(mws) - 1; i >= 0; i-- {
		h = mws[i](h)
	}
	return h
}

func TestRequestLogLine(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	h := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
		_, _ = io.WriteString(w, "short and stout")
	}), RequestID, LogRequests(log))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/brew?token=secret-in-query", nil))

	var line map[string]any
	if err := json.Unmarshal(buf.Bytes(), &line); err != nil {
		t.Fatalf("log line is not JSON: %s", buf.String())
	}
	if line["method"] != "POST" || line["path"] != "/brew" || line["status"] != float64(418) || line["bytes"] != float64(15) {
		t.Fatalf("log line = %v", line)
	}
	if _, ok := line["duration_ms"]; !ok {
		t.Errorf("log line has no duration: %v", line)
	}
	id, _ := line["request_id"].(string)
	if len(id) != 32 {
		t.Errorf("request_id = %q, want 32 hex characters", id)
	}
	if rec.Header().Get("X-Request-ID") != id {
		t.Errorf("response X-Request-ID %q does not match the logged id %q", rec.Header().Get("X-Request-ID"), id)
	}
	if strings.Contains(buf.String(), "secret-in-query") {
		t.Fatalf("query string was logged: %s", buf.String())
	}
}

func TestRequestIDIgnoresIncomingHeader(t *testing.T) {
	var seen string
	h := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = RequestIDFrom(r.Context())
	}))
	req := httptest.NewRequest("GET", "/", nil)
	req.Header.Set("X-Request-ID", "attacker-chosen")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if seen == "" || seen == "attacker-chosen" {
		t.Fatalf("request id = %q", seen)
	}
	if RequestIDFrom(context.Background()) != "" {
		t.Error("RequestIDFrom on a bare context should be empty")
	}
}

func TestRecoverTurnsPanicInto500AndKeepsServing(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	calls := 0
	h := chain(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == "/boom" {
			panic("kaboom with secret detail")
		}
		_, _ = io.WriteString(w, "fine")
	}), RequestID, LogRequests(log), Recover(log))

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/boom", nil))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d", rec.Code)
	}
	if strings.Contains(rec.Body.String(), "kaboom") {
		t.Fatalf("panic detail was sent to the client: %s", rec.Body.String())
	}
	if !strings.Contains(buf.String(), "kaboom") || !strings.Contains(buf.String(), "server_test.go") {
		t.Fatalf("panic and stack were not logged: %s", buf.String())
	}
	if !strings.Contains(buf.String(), `"status":500`) {
		t.Fatalf("request log does not show 500: %s", buf.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/ok", nil))
	if rec.Code != 200 || rec.Body.String() != "fine" {
		t.Fatalf("after a panic: %d %q", rec.Code, rec.Body.String())
	}
}

func TestRecoverUsesTheSiteErrorPage(t *testing.T) {
	pages := ErrorPages{Page: func(w http.ResponseWriter, _ *http.Request, status int) {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, "<h1>custom 500</h1>")
	}}
	h := Errors(pages)(Recover(quietLogger())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("x") })))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != 500 || rec.Body.String() != "<h1>custom 500</h1>" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
}

func TestRecoverAfterResponseStartedDoesNotWriteAgain(t *testing.T) {
	h := Recover(quietLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusAccepted)
		_, _ = io.WriteString(w, "partial")
		panic("late")
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/", nil))
	if rec.Code != http.StatusAccepted || rec.Body.String() != "partial" {
		t.Fatalf("a second response was written: %d %q", rec.Code, rec.Body.String())
	}
}

func TestRecoverPassesAbortThrough(t *testing.T) {
	h := Recover(quietLogger())(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic(http.ErrAbortHandler)
	}))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Fatalf("recovered %v, want http.ErrAbortHandler to pass through", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestLoggedResponseStillFlushes(t *testing.T) {
	h := LogRequests(quietLogger())(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := http.NewResponseController(w).Flush(); err != nil {
			t.Errorf("Flush through the logging wrapper failed: %v", err)
		}
		if _, ok := w.(http.Flusher); !ok {
			t.Error("the logging wrapper hides http.Flusher, which streaming responses need")
		}
	}))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
}

func TestHealth(t *testing.T) {
	var buf bytes.Buffer
	health := NewHealth(slog.New(slog.NewTextHandler(&buf, nil)))

	rec := httptest.NewRecorder()
	health.Live(rec, httptest.NewRequest("GET", "/healthz", nil))
	if rec.Code != 200 {
		t.Fatalf("Live = %d", rec.Code)
	}

	health.Add("db", func(context.Context) error { return nil })
	rec = httptest.NewRecorder()
	health.Ready(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != 200 {
		t.Fatalf("Ready with passing checks = %d", rec.Code)
	}

	health.Add("cache", func(context.Context) error { return errors.New("dial tcp 10.0.0.5:6379: password=hunter2") })
	rec = httptest.NewRecorder()
	health.Ready(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Ready with a failing check = %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "cache") || strings.Contains(rec.Body.String(), "db") {
		t.Fatalf("body should name only the failing check: %q", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "hunter2") || strings.Contains(rec.Body.String(), "10.0.0.5") {
		t.Fatalf("error detail was sent to the client: %q", rec.Body.String())
	}
	if !strings.Contains(buf.String(), "10.0.0.5") {
		t.Fatalf("the failure detail should be logged for the operator: %q", buf.String())
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("health responses must not be cached")
	}
}

func TestHealthCheckTimesOut(t *testing.T) {
	health := NewHealth(quietLogger())
	health.checkTimeout = 50 * time.Millisecond
	health.Add("slow", func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	})
	rec := httptest.NewRecorder()
	start := time.Now()
	health.Ready(rec, httptest.NewRequest("GET", "/readyz", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("Ready = %d", rec.Code)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("a hanging check was not cut off")
	}
}

func TestHTMXHelpers(t *testing.T) {
	plain := httptest.NewRequest("GET", "/", nil)
	if IsHTMX(plain) || IsBoosted(plain) || IsPartial(plain) || IsHistoryRestore(plain) {
		t.Fatal("a plain request was reported as an htmx request")
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("HX-Request", "true")
	r.Header.Set("HX-Boosted", "true")
	r.Header.Set("HX-Request-Type", "partial")
	r.Header.Set("HX-Target", "div#list")
	r.Header.Set("HX-Source", "button#more")
	r.Header.Set("HX-Current-URL", "http://127.0.0.1:8080/items")
	r.Header.Set("HX-History-Restore-Request", "true")
	if !IsHTMX(r) || !IsBoosted(r) || !IsPartial(r) || !IsHistoryRestore(r) {
		t.Fatal("htmx request headers were not recognised")
	}
	if HXTarget(r) != "div#list" || HXSource(r) != "button#more" || HXCurrentURL(r) != "http://127.0.0.1:8080/items" {
		t.Fatal("htmx request values were not returned")
	}

	w := httptest.NewRecorder()
	HXRedirect(w, "/login")
	HXLocation(w, "/next")
	HXPushURL(w, "/items/2")
	HXReplaceURL(w, "/items/3")
	HXRefresh(w)
	HXRetarget(w, "#errors")
	HXReswap(w, "outerHTML")
	HXReselect(w, "#form")
	HXTrigger(w, "saved")
	VaryHTMX(w)
	want := map[string]string{
		"HX-Redirect": "/login", "HX-Location": "/next", "HX-Push-Url": "/items/2", "HX-Replace-Url": "/items/3",
		"HX-Refresh": "true", "HX-Retarget": "#errors", "HX-Reswap": "outerHTML", "HX-Reselect": "#form", "HX-Trigger": "saved",
	}
	for k, v := range want {
		if got := w.Header().Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
	if !strings.Contains(strings.Join(w.Header().Values("Vary"), ","), "HX-Request") {
		t.Errorf("Vary = %v", w.Header().Values("Vary"))
	}
}

// A streaming response (server-sent events) never finishes by itself, so a
// stream must be able to learn that the server is stopping. Without that,
// every shutdown would wait out the full drain timeout.
func TestShutdownEndsStreamsThatWatchForIt(t *testing.T) {
	ln, err := listenLoopback(0)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, ": open\n\n")
		_ = http.NewResponseController(w).Flush()
		close(started)
		select {
		case <-ShuttingDown(r.Context()):
		case <-r.Context().Done():
		}
	})
	ctx, cancel := context.WithCancel(context.Background())
	served := make(chan error, 1)
	go func() { served <- serve(ctx, ln, Config{ShutdownTimeout: 20 * time.Second}, h, quietLogger()) }()

	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err == nil {
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	}()
	<-started
	start := time.Now()
	cancel()
	select {
	case err := <-served:
		if err != nil {
			t.Fatalf("serve returned %v", err)
		}
		if took := time.Since(start); took > 3*time.Second {
			t.Fatalf("shutdown took %s with an open stream", took)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("shutdown is stuck behind an open stream")
	}
}

func TestShuttingDownWithoutAServerNeverFires(t *testing.T) {
	select {
	case <-ShuttingDown(context.Background()):
		t.Fatal("ShuttingDown fired on a context that has no server")
	case <-time.After(50 * time.Millisecond):
	}
	ch := make(chan struct{})
	ctx := WithShutdownSignal(context.Background(), ch)
	close(ch)
	select {
	case <-ShuttingDown(ctx):
	case <-time.After(time.Second):
		t.Fatal("ShuttingDown did not fire after the signal closed")
	}
}

// mustURL parses a URL for a test.
func mustURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}
