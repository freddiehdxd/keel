package ops

import (
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/web"
)

// scrape asks the metrics page for its output as this machine would, and
// parses it strictly.
func scrape(t *testing.T, m *Metrics) (map[string]*family, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.RemoteAddr = "127.0.0.1:50000"
	web.ClientIP(m.Handler("")).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("metrics page: status %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "text/plain; version=0.0.4; charset=utf-8" {
		t.Errorf("Content-Type = %q", ct)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	text := rec.Body.String()
	fams, err := parseExposition(text)
	if err != nil {
		t.Fatalf("the metrics output is not valid: %v\n%s", err, text)
	}
	return fams, text
}

// get sends one request through h.
func get(h http.Handler, method, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func testMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "home") })
	mux.HandleFunc("GET /items/{id}", func(w http.ResponseWriter, r *http.Request) {
		if r.PathValue("id") == "missing" {
			http.NotFound(w, r)
			return
		}
		_, _ = io.WriteString(w, "item")
	})
	mux.HandleFunc("POST /items", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusCreated) })
	mux.HandleFunc("GET /broken", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadGateway) })
	mux.HandleFunc("GET /moved", func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, "/", http.StatusFound) })
	return mux
}

const (
	reqs     = "keel_http_requests_total"
	duration = "keel_http_request_duration_seconds"
	inFlight = "keel_http_requests_in_flight"
)

func TestRequestsAreCountedByRouteAndStatusClass(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	// A clock that moves 30ms each time it is read: every request takes
	// 30ms.
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { now = now.Add(30 * time.Millisecond); return now }
	h := m.Middleware(testMux())

	get(h, "GET", "/")
	get(h, "GET", "/")
	get(h, "GET", "/items/1")
	get(h, "GET", "/items/2?token=abc")
	get(h, "GET", "/items/missing")
	get(h, "POST", "/items")
	get(h, "GET", "/broken")
	get(h, "GET", "/moved")
	get(h, "GET", "/no/such/page")

	fams, text := scrape(t, m)
	want := []struct {
		route, status string
		n             float64
	}{
		{"GET /{$}", "2xx", 2},
		{"GET /items/{id}", "2xx", 2},
		{"GET /items/{id}", "4xx", 1},
		{"POST /items", "2xx", 1},
		{"GET /broken", "5xx", 1},
		{"GET /moved", "3xx", 1},
		{"other", "4xx", 1},
	}
	for _, w := range want {
		got, ok := find(t, fams, reqs, reqs, "route="+w.route, "status="+w.status)
		if !ok || got != w.n {
			t.Errorf("requests{route=%q,status=%q} = %v (found %v), want %v", w.route, w.status, got, ok, w.n)
		}
	}
	if n := len(fams[reqs].samples); n != len(want) {
		t.Errorf("%d request series, want %d\n%s", n, len(want), text)
	}
	if fams[reqs].kind != "counter" || fams[duration].kind != "histogram" || fams[inFlight].kind != "gauge" {
		t.Errorf("wrong types\n%s", text)
	}

	// Each request took 30ms: it is in the 0.05 bucket and not in 0.025.
	if v, _ := find(t, fams, duration, duration+"_bucket", "route=GET /items/{id}", "le=0.025"); v != 0 {
		t.Errorf("0.025 bucket = %v, want 0", v)
	}
	if v, _ := find(t, fams, duration, duration+"_bucket", "route=GET /items/{id}", "le=0.05"); v != 3 {
		t.Errorf("0.05 bucket = %v, want 3", v)
	}
	if v, _ := find(t, fams, duration, duration+"_bucket", "route=GET /items/{id}", "le=+Inf"); v != 3 {
		t.Errorf("+Inf bucket = %v, want 3", v)
	}
	if v, _ := find(t, fams, duration, duration+"_count", "route=GET /items/{id}"); v != 3 {
		t.Errorf("count = %v, want 3", v)
	}
	if v, _ := find(t, fams, duration, duration+"_sum", "route=GET /items/{id}"); math.Abs(v-0.09) > 1e-9 {
		t.Errorf("sum = %v, want 0.09", v)
	}
	if v, ok := find(t, fams, inFlight, inFlight); !ok || v != 0 {
		t.Errorf("in flight = %v (found %v), want 0", v, ok)
	}
	for _, leak := range []string{"token=abc", "/items/1", "/no/such/page"} {
		if strings.Contains(text, leak) {
			t.Errorf("the output holds a raw path or query (%q)", leak)
		}
	}
}

func TestRequestsInFlightAreCounted(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	entered, release := make(chan struct{}), make(chan struct{})
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(entered)
		<-release
	}))
	done := make(chan struct{})
	go func() {
		get(h, "GET", "/slow")
		close(done)
	}()
	<-entered
	fams, _ := scrape(t, m)
	if v, _ := find(t, fams, inFlight, inFlight); v != 1 {
		t.Errorf("in flight during a request = %v, want 1", v)
	}
	close(release)
	<-done
	fams, _ = scrape(t, m)
	if v, _ := find(t, fams, inFlight, inFlight); v != 0 {
		t.Errorf("in flight afterwards = %v, want 0", v)
	}
}

func TestAPanicIsCountedAsAServerErrorAndPassedOn(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	h := m.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	func() {
		defer func() {
			if v := recover(); v != "boom" {
				t.Errorf("recovered %v, want the panic to pass through", v)
			}
		}()
		get(h, "GET", "/")
	}()
	fams, _ := scrape(t, m)
	if v, _ := find(t, fams, reqs, reqs, "route=other", "status=5xx"); v != 1 {
		t.Errorf("a panic was not counted as 5xx")
	}
	if v, _ := find(t, fams, inFlight, inFlight); v != 0 {
		t.Errorf("in flight after a panic = %v, want 0", v)
	}
}

func TestStreamingStillWorksThroughTheMiddleware(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	var flushErr error
	h := m.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusEarlyHints)
		_, _ = io.WriteString(w, "part")
		flushErr = http.NewResponseController(w).Flush()
		if _, ok := w.(http.Flusher); !ok {
			flushErr = errors.New("the writer is not an http.Flusher")
		}
	}))
	rec := get(h, "GET", "/stream")
	if flushErr != nil || !rec.Flushed {
		t.Errorf("flush: %v, flushed = %v", flushErr, rec.Flushed)
	}
	fams, _ := scrape(t, m)
	// The 103 was only a hint; the response itself was a 200.
	if v, _ := find(t, fams, reqs, reqs, "route=other", "status=2xx"); v != 1 {
		t.Errorf("the streamed response was not counted as 2xx")
	}
}

func TestTheRouteLabelComesFromThePatternThenTheSiteThenOneFixedLabel(t *testing.T) {
	// A router that does not set the request's pattern: the site's
	// function names the route.
	m := NewMetrics(MetricsOptions{Route: func(r *http.Request) string {
		if strings.HasPrefix(r.URL.Path, "/users/") {
			return "GET /users/{id}"
		}
		return ""
	}})
	plain := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	h := m.Middleware(plain)
	get(h, "GET", "/users/1")
	get(h, "GET", "/users/2")
	get(h, "GET", "/elsewhere")
	// With a pattern set by the router, the pattern wins.
	get(m.Middleware(testMux()), "GET", "/items/9")

	fams, text := scrape(t, m)
	for route, n := range map[string]float64{"GET /users/{id}": 2, "other": 1, "GET /items/{id}": 1} {
		if v, _ := find(t, fams, reqs, reqs, "route="+route, "status=2xx"); v != n {
			t.Errorf("route %q = %v, want %v\n%s", route, v, n, text)
		}
	}
}

func TestTheNumberOfRoutesStaysBounded(t *testing.T) {
	// The router's patterns bound the labels however many paths are asked
	// for.
	m := NewMetrics(MetricsOptions{})
	h := m.Middleware(testMux())
	for i := 0; i < 5000; i++ {
		get(h, "GET", fmt.Sprintf("/items/%d", i))
		get(h, "GET", fmt.Sprintf("/probe/%d/wp-login.php", i))
	}
	fams, _ := scrape(t, m)
	if n := len(fams[reqs].samples); n != 2 {
		t.Errorf("%d request series after 10000 different paths, want 2", n)
	}

	// Even a site function that wrongly returns the raw path cannot grow
	// the output without limit.
	m = NewMetrics(MetricsOptions{Route: func(r *http.Request) string { return r.URL.Path }, MaxRoutes: 20})
	h = m.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	for i := 0; i < 5000; i++ {
		get(h, "GET", fmt.Sprintf("/raw/%d", i))
	}
	get(h, "GET", "/"+strings.Repeat("long", 200))
	fams, text := scrape(t, m)
	if n := len(fams[reqs].samples); n != 21 {
		t.Errorf("%d request series, want 21: twenty routes and \"other\"", n)
	}
	if v, _ := find(t, fams, reqs, reqs, "route=other", "status=2xx"); v != 4981 {
		t.Errorf("other = %v, want 4981", v)
	}
	if len(text) > 200_000 {
		t.Errorf("the output is %d bytes", len(text))
	}
}

func TestLabelValuesAndHelpAreEscaped(t *testing.T) {
	odd := "a \"quoted\" \\ back\\slash\nand a new line, {braces}, =, é"
	m := NewMetrics(MetricsOptions{Route: func(*http.Request) string { return odd }})
	get(m.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})), "GET", "/")
	m.Gauge("site_queue_depth", "Jobs waiting.\nBy \\queue\\.", map[string]string{"queue": odd, "kind": `"`}, func(context.Context) (float64, error) { return 7, nil })

	fams, text := scrape(t, m)
	if v, ok := find(t, fams, reqs, reqs, "route="+odd, "status=2xx"); !ok || v != 1 {
		t.Errorf("the odd route label did not survive:\n%s", text)
	}
	if v, ok := find(t, fams, "site_queue_depth", "site_queue_depth", "queue="+odd, `kind="`); !ok || v != 7 {
		t.Errorf("the odd gauge label did not survive:\n%s", text)
	}
	if help := fams["site_queue_depth"].help; help != "Jobs waiting.\nBy \\queue\\." {
		t.Errorf("help = %q", help)
	}
}

func TestGaugesAndCountersTheSiteAdds(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	depth := 3.0
	var sawDeadline bool
	m.Gauge("site_jobs_waiting", "Jobs waiting to run.", map[string]string{"queue": "default"}, func(ctx context.Context) (float64, error) {
		_, sawDeadline = ctx.Deadline()
		return depth, nil
	})
	m.Gauge("site_up", "Always one.", nil, func(context.Context) (float64, error) { return 1, nil })
	// Registered after another family, but written with its own.
	m.Gauge("site_jobs_waiting", "Jobs waiting to run.", map[string]string{"queue": "mail"}, func(context.Context) (float64, error) { return 1.5, nil })
	m.Gauge("site_broken", "Cannot be read.", nil, func(context.Context) (float64, error) { return 0, errors.New("the database is away") })
	m.Gauge("site_infinite", "No value yet.", nil, func(context.Context) (float64, error) { return math.Inf(1), nil })
	m.Counter("site_jobs_done_total", "Jobs finished.", nil, func(context.Context) (float64, error) { return 1234567, nil })

	fams, text := scrape(t, m)
	if v, _ := find(t, fams, "site_jobs_waiting", "site_jobs_waiting", "queue=default"); v != 3 {
		t.Errorf("default queue = %v", v)
	}
	if v, _ := find(t, fams, "site_jobs_waiting", "site_jobs_waiting", "queue=mail"); v != 1.5 {
		t.Errorf("mail queue = %v", v)
	}
	if v, ok := find(t, fams, "site_up", "site_up"); !ok || v != 1 || fams["site_up"].kind != "gauge" {
		t.Errorf("site_up = %v, %v", v, ok)
	}
	if v, ok := find(t, fams, "site_infinite", "site_infinite"); !ok || !math.IsInf(v, 1) {
		t.Errorf("site_infinite = %v, %v", v, ok)
	}
	if v, _ := find(t, fams, "site_jobs_done_total", "site_jobs_done_total"); v != 1234567 || fams["site_jobs_done_total"].kind != "counter" {
		t.Errorf("counter = %v\n%s", v, text)
	}
	if !strings.Contains(text, "site_jobs_done_total 1234567\n") {
		t.Errorf("a large whole number is not written plainly:\n%s", text)
	}
	// A value that cannot be read is left out, and counted.
	if _, ok := find(t, fams, "site_broken", "site_broken"); ok {
		t.Errorf("a gauge that failed still has a value")
	}
	if strings.Contains(text, "the database is away") {
		t.Errorf("an error message is in the output")
	}
	if v, _ := find(t, fams, "keel_metrics_reads_failed", "keel_metrics_reads_failed"); v != 1 {
		t.Errorf("failed reads = %v, want 1", v)
	}
	if !sawDeadline {
		t.Errorf("a gauge was read without a time limit")
	}
	depth = 9
	fams, _ = scrape(t, m)
	if v, _ := find(t, fams, "site_jobs_waiting", "site_jobs_waiting", "queue=default"); v != 9 {
		t.Errorf("the gauge is not read anew on each request: %v", v)
	}
}

func TestAGaugeThatPanicsDoesNotBreakThePage(t *testing.T) {
	m := NewMetrics(MetricsOptions{})
	m.Gauge("site_bad", "Panics.", nil, func(context.Context) (float64, error) { panic("gauge bug") })
	m.Gauge("site_good", "Fine.", nil, func(context.Context) (float64, error) { return 2, nil })
	fams, _ := scrape(t, m)
	if v, ok := find(t, fams, "site_good", "site_good"); !ok || v != 2 {
		t.Errorf("site_good = %v, %v", v, ok)
	}
	if v, _ := find(t, fams, "keel_metrics_reads_failed", "keel_metrics_reads_failed"); v != 1 {
		t.Errorf("failed reads = %v, want 1", v)
	}
}

func TestBadMetricNamesAreRefusedAtStartup(t *testing.T) {
	read := func(context.Context) (float64, error) { return 0, nil }
	mustPanic := func(name string, f func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Errorf("%s was accepted", name)
			}
		}()
		f()
	}
	m := NewMetrics(MetricsOptions{})
	mustPanic("a name with a dash", func() { m.Gauge("site-depth", "x", nil, read) })
	mustPanic("an empty name", func() { m.Gauge("", "x", nil, read) })
	mustPanic("a label with a dash", func() { m.Gauge("site_depth", "x", map[string]string{"queue-name": "a"}, read) })
	mustPanic("a reserved label", func() { m.Gauge("site_depth", "x", map[string]string{"__name__": "a"}, read) })
	mustPanic("a nil function", func() { m.Gauge("site_depth", "x", nil, nil) })
	mustPanic("a counter not ending in _total", func() { m.Counter("site_done", "x", nil, read) })
	mustPanic("one of Keel's own names", func() { m.Gauge("keel_http_requests_total", "x", nil, read) })
	mustPanic("a name inside Keel's histogram", func() { m.Gauge("keel_http_request_duration_seconds_count", "x", nil, read) })
	m.Gauge("site_depth", "x", map[string]string{"queue": "a"}, read)
	mustPanic("the same series twice", func() { m.Gauge("site_depth", "x", map[string]string{"queue": "a"}, read) })
	mustPanic("a gauge registered again as a counter", func() { m.Counter("site_depth", "x", map[string]string{"queue": "b"}, read) })
	m.Counter("site_done_total", "x", nil, read)
	mustPanic("a counter registered again as a gauge", func() { m.Gauge("site_done_total", "x", map[string]string{"a": "b"}, read) })
}

func TestWhoMayReadTheMetrics(t *testing.T) {
	const token = "metrics-token-0123456789"
	m := NewMetrics(MetricsOptions{})
	tests := []struct {
		name   string
		token  string
		remote string
		header map[string]string
		method string
		want   int
	}{
		{name: "this machine, no token set", remote: "127.0.0.1:5000", want: 200},
		{name: "this machine over IPv6", remote: "[::1]:5000", want: 200},
		{name: "this machine, a token set but not sent", token: token, remote: "127.0.0.1:5000", want: 200},
		{name: "another machine, no token set", remote: "203.0.113.9:5000", want: 404},
		{name: "another machine sending a token when none is set", remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Bearer anything"}, want: 404},
		{name: "another machine sending an empty token when none is set", remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Bearer "}, want: 404},
		{name: "another machine with the token", token: token, remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Bearer " + token}, want: 200},
		{name: "the scheme in lower case", token: token, remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "bearer " + token}, want: 200},
		{name: "another machine without the token", token: token, remote: "203.0.113.9:5000", want: 401},
		{name: "another machine with a wrong token", token: token, remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Bearer metrics-token-012345678X"}, want: 401},
		{name: "a token that only starts the same", token: token, remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Bearer metrics-token"}, want: 401},
		{name: "the token under another scheme", token: token, remote: "203.0.113.9:5000", header: map[string]string{"Authorization": "Basic " + token}, want: 401},
		{name: "a visitor behind the proxy on this machine", remote: "127.0.0.1:5000", header: map[string]string{"X-Real-IP": "203.0.113.9"}, want: 404},
		{name: "a visitor behind the proxy, with the token", token: token, remote: "127.0.0.1:5000", header: map[string]string{"X-Real-IP": "203.0.113.9", "Authorization": "Bearer " + token}, want: 200},
		{name: "a request that says it was forwarded is not local", remote: "127.0.0.1:5000", header: map[string]string{"X-Forwarded-For": "203.0.113.9"}, want: 404},
		{name: "a request with a Forwarded header is not local", remote: "127.0.0.1:5000", header: map[string]string{"Forwarded": "for=203.0.113.9"}, want: 404},
		{name: "a visitor who claims to be this machine", remote: "203.0.113.9:5000", header: map[string]string{"X-Real-IP": "127.0.0.1"}, want: 404},
		{name: "a POST from this machine", remote: "127.0.0.1:5000", method: "POST", want: 405},
		{name: "a POST from another machine", remote: "203.0.113.9:5000", method: "POST", want: 404},
		{name: "HEAD from this machine", remote: "127.0.0.1:5000", method: "HEAD", want: 200},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			method := tc.method
			if method == "" {
				method = "GET"
			}
			// The token in the address must never count.
			req := httptest.NewRequest(method, "/metrics?token="+token+"&access_token="+token, nil)
			req.RemoteAddr = tc.remote
			for k, v := range tc.header {
				req.Header.Set(k, v)
			}
			rec := httptest.NewRecorder()
			web.ClientIP(m.Handler(config.Secret(tc.token))).ServeHTTP(rec, req)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}
			if tc.want != 200 && strings.Contains(rec.Body.String(), "keel_") {
				t.Errorf("metrics were sent with status %d", rec.Code)
			}
			if tc.want == 401 && !strings.HasPrefix(rec.Header().Get("WWW-Authenticate"), "Bearer") {
				t.Errorf("a 401 without WWW-Authenticate")
			}
		})
	}

	// Without web.ClientIP in front nothing is known about the caller, so
	// nobody counts as this machine.
	req := httptest.NewRequest("GET", "/metrics", nil)
	req.RemoteAddr = "127.0.0.1:5000"
	rec := httptest.NewRecorder()
	m.Handler("").ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("without ClientIP: status = %d, want 404", rec.Code)
	}
}

func TestTheMetricsTokenSetting(t *testing.T) {
	l := loaderFor(map[string]string{})
	if tok := LoadMetricsToken(l); tok != "" || l.Err() != nil {
		t.Fatalf("with nothing set: %q, %v", tok.Reveal(), l.Err())
	}
	l = loaderFor(map[string]string{"METRICS_TOKEN": "metrics-token-0123456789"})
	if tok := LoadMetricsToken(l); tok.Reveal() != "metrics-token-0123456789" || l.Err() != nil {
		t.Fatalf("a good token: %v", l.Err())
	}
	l = loaderFor(map[string]string{"METRICS_TOKEN": "short-token"})
	LoadMetricsToken(l)
	if err := l.Err(); err == nil || !strings.Contains(err.Error(), "METRICS_TOKEN") || strings.Contains(err.Error(), "short-token") {
		t.Fatalf("a short token: %v", err)
	}
}

// plainBackups returns a Backups on a fresh database with a clock the test
// sets, for tests that never run pg_dump.
func plainBackups(t *testing.T, now *time.Time) (*Backups, *fixture) {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations)
	f := &fixture{pool: pool, dbURL: keeltest.DatabaseURL(t, pool), tempDir: t.TempDir()}
	f.log, f.logs = newLog()
	newFixtureDriver(t, f)
	return f.open(t, f.dbURL, BackupOptions{now: func() time.Time { return *now }}), f
}

func TestPoolAndBackupGauges(t *testing.T) {
	now := time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC)
	b, f := plainBackups(t, &now)
	pool := f.pool

	m := NewMetrics(MetricsOptions{})
	PoolGauges(m, pool)
	BackupGauges(m, b)

	fams, text := scrape(t, m)
	if v, ok := find(t, fams, "keel_db_pool_max_connections", "keel_db_pool_max_connections"); !ok || v != float64(pool.Config().MaxConns) {
		t.Errorf("max connections = %v (found %v)\n%s", v, ok, text)
	}
	total := 0.0
	for _, state := range []string{"in_use", "idle", "opening"} {
		v, ok := find(t, fams, "keel_db_pool_connections", "keel_db_pool_connections", "state="+state)
		if !ok {
			t.Errorf("no pool connections gauge for state %q", state)
		}
		total += v
	}
	if total < 1 {
		t.Errorf("the pool gauges count %v connections, want at least one", total)
	}
	for _, name := range []string{"keel_db_pool_waits_total", "keel_db_pool_wait_seconds_total"} {
		if _, ok := find(t, fams, name, name); !ok || fams[name].kind != "counter" {
			t.Errorf("%s is missing or not a counter", name)
		}
	}
	// With no good backup the age is infinite, so "older than a day" is
	// true and an alert rule fires.
	if v, ok := find(t, fams, "keel_backup_age_seconds", "keel_backup_age_seconds"); !ok || !math.IsInf(v, 1) {
		t.Errorf("backup age with no backup = %v (found %v), want +Inf", v, ok)
	}
	if v, ok := find(t, fams, "keel_backup_last_size_bytes", "keel_backup_last_size_bytes"); !ok || v != 0 {
		t.Errorf("last backup size with no backup = %v (found %v), want 0", v, ok)
	}

	if _, err := pool.Exec(context.Background(), `insert into keel.backups (key, size, sha256, started_at, finished_at, status) values ('k', 4096, 'x', $1, $1, 'ok')`, now.Add(-90*time.Minute)); err != nil {
		t.Fatal(err)
	}
	fams, _ = scrape(t, m)
	if v, _ := find(t, fams, "keel_backup_age_seconds", "keel_backup_age_seconds"); v != 5400 {
		t.Errorf("backup age = %v, want 5400", v)
	}
	if v, _ := find(t, fams, "keel_backup_last_size_bytes", "keel_backup_last_size_bytes"); v != 4096 {
		t.Errorf("last backup size = %v, want 4096", v)
	}
}

func TestCheckBackupAgeRaisesTheMissedBackupAlert(t *testing.T) {
	now := time.Date(2026, 3, 14, 12, 0, 0, 0, time.UTC)
	b, f := plainBackups(t, &now)
	af := newAlertFixture(t, nil)
	ctx := context.Background()

	// No backup at all.
	if err := CheckBackupAge(ctx, b, af.a, 26*time.Hour); err != nil {
		t.Fatal(err)
	}
	af.wait(t)
	mails := af.mail.all()
	if len(mails) != 1 || !strings.Contains(mails[0].Subject, "no good database backup") {
		t.Fatalf("with no backup: %+v", mails)
	}

	// A backup 25 hours old is fine; at 27 hours it is missed.
	if _, err := f.pool.Exec(ctx, `insert into keel.backups (key, size, sha256, started_at, finished_at, status) values ('k', 1, 'x', $1, $1, 'ok')`, now.Add(-25*time.Hour)); err != nil {
		t.Fatal(err)
	}
	af.advance(time.Hour)
	if err := CheckBackupAge(ctx, b, af.a, 26*time.Hour); err != nil {
		t.Fatal(err)
	}
	af.wait(t)
	if n := len(af.mail.all()); n != 1 {
		t.Fatalf("%d emails with a fresh backup, want still 1", n)
	}
	now = now.Add(2 * time.Hour)
	if err := CheckBackupAge(ctx, b, af.a, 26*time.Hour); err != nil {
		t.Fatal(err)
	}
	af.wait(t)
	mails = af.mail.all()
	if len(mails) != 2 || !strings.Contains(mails[1].Subject, "27 hours") {
		t.Fatalf("with an old backup: %+v", mails)
	}
}
