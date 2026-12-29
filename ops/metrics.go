package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/netip"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/web"
)

// MetricsOptions change how requests are counted. The zero value works.
type MetricsOptions struct {
	// Route names the route of a request, for routers that do not set the
	// request's Pattern. It is called after the handler has run. It must
	// return the route's pattern, such as "GET /files/{id}", never the
	// path the visitor asked for: every different answer becomes a line
	// in the output. Return "" for a request that matched no route.
	Route func(*http.Request) string
	// MaxRoutes is the most different routes that are counted on their
	// own. Requests to any further route are counted together as "other",
	// so a Route function that gets it wrong cannot make the output grow
	// without limit. The default is 200.
	MaxRoutes int
}

// otherRoute is the route label for requests whose route is not known, and
// for routes past the limit.
const otherRoute = "other"

// maxRouteLabel is the longest route label that is counted on its own.
const maxRouteLabel = 200

// latencyBuckets are the upper bounds, in seconds, of the request duration
// histogram. They are fixed, so the output's size does not depend on what
// requests arrive.
var latencyBuckets = [...]float64{0.005, 0.01, 0.025, 0.05, 0.1, 0.25, 0.5, 1, 2.5, 5, 10}

// statusClasses are the values of the status label.
var statusClasses = [...]string{"other", "1xx", "2xx", "3xx", "4xx", "5xx"}

// routeStats is what is counted for one route.
type routeStats struct {
	// status counts answers by class, in the order of statusClasses.
	status [len(statusClasses)]uint64
	// buckets counts durations: buckets[i] holds those above the bound
	// before it and up to latencyBuckets[i]; the last holds the rest.
	buckets [len(latencyBuckets) + 1]uint64
	sum     float64
	count   uint64
}

// reading is one value the site, or one of the ready helpers, added.
type reading struct {
	labels map[string]string
	read   func(ctx context.Context) (float64, error)
}

// readFamily is the readings that share a name.
type readFamily struct {
	name, help, kind string
	readings         []reading
}

// Metrics counts HTTP requests and serves them, with any values a site
// adds, in the Prometheus text format. Everything is kept in memory and
// starts from zero when the process starts.
type Metrics struct {
	o   MetricsOptions
	now func() time.Time

	inFlight atomic.Int64

	mu       sync.Mutex
	routes   map[string]*routeStats
	families map[string]*readFamily
	order    []string
}

// NewMetrics returns a Metrics with nothing counted yet.
func NewMetrics(o MetricsOptions) *Metrics {
	if o.MaxRoutes <= 0 {
		o.MaxRoutes = 200
	}
	return &Metrics{o: o, now: time.Now, routes: map[string]*routeStats{}, families: map[string]*readFamily{}}
}

// statusWriter remembers the status of a response.
type statusWriter struct {
	http.ResponseWriter
	status int
}

// WriteHeader records the status. Informational answers such as 103 are
// not the response and are passed on without being recorded.
func (w *statusWriter) WriteHeader(code int) {
	if w.status == 0 && (code < 100 || code > 199 || code == http.StatusSwitchingProtocols) {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

// Write records the status a first write implies.
func (w *statusWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.ResponseWriter.Write(p)
}

// Flush passes through to the underlying writer, which streaming responses
// rely on.
func (w *statusWriter) Flush() {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *statusWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

// Middleware counts every request that passes through it: how many, by
// route and status class (2xx, 4xx and so on); how long they took, as a
// histogram with fixed buckets by route; and how many are being answered
// right now. Mount it near the top of the chain, so refusals by the
// middleware below it are counted too.
//
// The route label is never the path the visitor asked for. It is the
// request's Pattern when the router sets it, otherwise what
// MetricsOptions.Route returns, otherwise "other". http.ServeMux sets
// Pattern on the request it is handed, so it is only seen here when no
// middleware in between replaces the request (r.WithContext does); with
// such middleware, or another router, give Route.
func (m *Metrics) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := m.now()
		m.inFlight.Add(1)
		sw := &statusWriter{ResponseWriter: w}
		finished := false
		defer func() {
			m.inFlight.Add(-1)
			status := sw.status
			if status == 0 {
				status = http.StatusOK
				if !finished {
					// The handler panicked before answering; whoever
					// recovers above this will answer 500.
					status = http.StatusInternalServerError
				}
			}
			m.observe(m.label(r), status, m.now().Sub(start))
		}()
		next.ServeHTTP(sw, r)
		finished = true
	})
}

// label returns the route label for a request that has been served.
func (m *Metrics) label(r *http.Request) string {
	route := r.Pattern
	if route == "" && m.o.Route != nil {
		route = m.o.Route(r)
	}
	if route == "" || len(route) > maxRouteLabel {
		return otherRoute
	}
	return route
}

// observe counts one served request.
func (m *Metrics) observe(route string, status int, took time.Duration) {
	class := 0
	if status >= 100 && status <= 599 {
		class = status / 100
	}
	seconds := took.Seconds()
	if seconds < 0 {
		seconds = 0
	}
	bucket := len(latencyBuckets)
	for i, le := range latencyBuckets {
		if seconds <= le {
			bucket = i
			break
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	st := m.routes[route]
	if st == nil {
		// "other" does not count towards the limit.
		known := len(m.routes)
		if _, has := m.routes[otherRoute]; has {
			known--
		}
		if route != otherRoute && known >= m.o.MaxRoutes {
			route = otherRoute
			st = m.routes[route]
		}
		if st == nil {
			st = &routeStats{}
			m.routes[route] = st
		}
	}
	st.status[class]++
	st.buckets[bucket]++
	st.sum += seconds
	st.count++
}

var (
	metricName = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]*$`)
	labelName  = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)
)

// Gauge adds a value that can go up and down, such as a queue's depth, read
// through a function each time the metrics are asked for. name and the
// label names follow Prometheus's rules; labels may be nil. Calls with the
// same name and different labels make one metric with several lines.
//
// read gets a context with a time limit. When it returns an error the value
// is left out of that answer and counted in keel_metrics_reads_failed.
//
// Call it while the site starts. A bad name, a name Keel uses itself, or
// the same name and labels twice is a mistake in the site's code and
// panics, as registering a bad route does.
func (m *Metrics) Gauge(name, help string, labels map[string]string, read func(ctx context.Context) (float64, error)) {
	m.add("gauge", name, help, labels, read)
}

// Counter adds a total that only ever goes up and is kept somewhere else,
// such as a count of finished jobs, read through a function like a Gauge.
// Its name must end in _total.
func (m *Metrics) Counter(name, help string, labels map[string]string, read func(ctx context.Context) (float64, error)) {
	if !strings.HasSuffix(name, "_total") {
		panic("ops: the counter " + strconv.Quote(name) + " must have a name that ends in _total")
	}
	m.add("counter", name, help, labels, read)
}

// add registers one reading.
func (m *Metrics) add(kind, name, help string, labels map[string]string, read func(ctx context.Context) (float64, error)) {
	if !metricName.MatchString(name) {
		panic("ops: " + strconv.Quote(name) + " is not a valid metric name")
	}
	if strings.HasPrefix(name, "keel_http_") || name == failedReadsName {
		panic("ops: the metric name " + strconv.Quote(name) + " is one of Keel's own")
	}
	if read == nil {
		panic("ops: the metric " + strconv.Quote(name) + " has no function to read it")
	}
	copied := make(map[string]string, len(labels))
	for k, v := range labels {
		if !labelName.MatchString(k) || strings.HasPrefix(k, "__") {
			panic("ops: " + strconv.Quote(k) + " is not a valid label name for the metric " + strconv.Quote(name))
		}
		copied[k] = v
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	fam := m.families[name]
	if fam == nil {
		fam = &readFamily{name: name, help: help, kind: kind}
		m.families[name] = fam
		m.order = append(m.order, name)
	}
	if fam.kind != kind {
		panic("ops: the metric " + strconv.Quote(name) + " is already registered as a " + fam.kind)
	}
	id := writeLabels(copied)
	for _, r := range fam.readings {
		if writeLabels(r.labels) == id {
			panic("ops: the metric " + strconv.Quote(name) + " is registered twice with the same labels")
		}
	}
	fam.readings = append(fam.readings, reading{labels: copied, read: read})
}

// escapeLabel escapes a label value: backslash, double quote and line
// break.
var escapeLabel = strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`)

// escapeHelp escapes HELP text: backslash and line break.
var escapeHelp = strings.NewReplacer(`\`, `\\`, "\n", `\n`)

// writeLabels writes labels as {a="1",b="2"} in name order, or "" when
// there are none.
func writeLabels(labels map[string]string) string {
	if len(labels) == 0 {
		return ""
	}
	names := make([]string, 0, len(labels))
	for k := range labels {
		names = append(names, k)
	}
	sort.Strings(names)
	var b strings.Builder
	b.WriteByte('{')
	for i, k := range names {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(k + `="` + escapeLabel.Replace(strings.ToValidUTF8(labels[k], "?")) + `"`)
	}
	b.WriteByte('}')
	return b.String()
}

// writeValue writes a number the way the text format wants it.
func writeValue(v float64) string {
	switch {
	case math.IsNaN(v):
		return "NaN"
	case math.IsInf(v, 1):
		return "+Inf"
	case math.IsInf(v, -1):
		return "-Inf"
	case v == math.Trunc(v) && math.Abs(v) < 1e15:
		return strconv.FormatInt(int64(v), 10)
	}
	return strconv.FormatFloat(v, 'g', -1, 64)
}

// header writes a family's HELP and TYPE lines.
func header(b *bytes.Buffer, name, help, kind string) {
	fmt.Fprintf(b, "# HELP %s %s\n# TYPE %s %s\n", name, escapeHelp.Replace(strings.ToValidUTF8(help, "?")), name, kind)
}

// failedReadsName is the metric that counts values that could not be read.
const failedReadsName = "keel_metrics_reads_failed"

// readTimeout bounds the reading of all added values for one answer.
const readTimeout = 5 * time.Second

// write renders everything in the Prometheus text format, version 0.0.4.
func (m *Metrics) write(ctx context.Context, b *bytes.Buffer) {
	// Copy what is counted under the lock; write, and call the site's
	// functions, outside it.
	m.mu.Lock()
	routes := make([]string, 0, len(m.routes))
	stats := make(map[string]routeStats, len(m.routes))
	for route, st := range m.routes {
		routes = append(routes, route)
		stats[route] = *st
	}
	families := make([]readFamily, 0, len(m.order))
	for _, name := range m.order {
		fam := *m.families[name]
		fam.readings = append([]reading(nil), fam.readings...)
		families = append(families, fam)
	}
	m.mu.Unlock()
	sort.Strings(routes)

	header(b, "keel_http_requests_total", "Requests answered, by route and status class.", "counter")
	for _, route := range routes {
		st := stats[route]
		for class, n := range st.status {
			if n > 0 {
				fmt.Fprintf(b, "keel_http_requests_total%s %d\n", writeLabels(map[string]string{"route": route, "status": statusClasses[class]}), n)
			}
		}
	}
	header(b, "keel_http_request_duration_seconds", "How long requests took to answer, by route.", "histogram")
	for _, route := range routes {
		st := stats[route]
		var running uint64
		for i, le := range latencyBuckets {
			running += st.buckets[i]
			fmt.Fprintf(b, "keel_http_request_duration_seconds_bucket%s %d\n",
				writeLabels(map[string]string{"route": route, "le": strconv.FormatFloat(le, 'g', -1, 64)}), running)
		}
		fmt.Fprintf(b, "keel_http_request_duration_seconds_bucket%s %d\n", writeLabels(map[string]string{"route": route, "le": "+Inf"}), st.count)
		only := writeLabels(map[string]string{"route": route})
		fmt.Fprintf(b, "keel_http_request_duration_seconds_sum%s %s\n", only, strconv.FormatFloat(st.sum, 'g', -1, 64))
		fmt.Fprintf(b, "keel_http_request_duration_seconds_count%s %d\n", only, st.count)
	}
	header(b, "keel_http_requests_in_flight", "Requests being answered right now.", "gauge")
	fmt.Fprintf(b, "keel_http_requests_in_flight %d\n", m.inFlight.Load())

	failed := 0
	for _, fam := range families {
		header(b, fam.name, fam.help, fam.kind)
		for _, r := range fam.readings {
			v, ok := readValue(ctx, r)
			if !ok {
				failed++
				continue
			}
			fmt.Fprintf(b, "%s%s %s\n", fam.name, writeLabels(r.labels), writeValue(v))
		}
	}
	header(b, failedReadsName, "Values that could not be read for this answer.", "gauge")
	fmt.Fprintf(b, "%s %d\n", failedReadsName, failed)
}

// readValue calls one reading's function. A function that fails or panics
// gives no value.
func readValue(ctx context.Context, r reading) (v float64, ok bool) {
	defer func() {
		if recover() != nil {
			v, ok = 0, false
		}
	}()
	v, err := r.read(ctx)
	return v, err == nil
}

// LoadMetricsToken reads METRICS_TOKEN, the token a caller on another
// machine must send to read the metrics. It is optional: without it only
// this machine can read them. When set it must be at least 16 characters.
func LoadMetricsToken(l *config.Loader) config.Secret {
	token := l.Secret("METRICS_TOKEN", config.Optional())
	if token != "" && len(token) < 16 {
		l.Problem("METRICS_TOKEN must be at least 16 characters")
	}
	return token
}

// local reports whether a request comes from this machine itself. The
// address is the one web.ClientIP worked out: it believes the proxy's
// X-Real-IP header only on connections from this machine, and the server
// listens on this machine only, so a visitor cannot make themselves look
// local. A request that carries a forwarding header came through a proxy
// and is never local, which keeps the metrics closed even if the proxy was
// set up without X-Real-IP. Without web.ClientIP in front nothing is known
// about the caller, and nobody is local.
func local(r *http.Request) bool {
	ip, err := netip.ParseAddr(web.ClientIPFrom(r.Context()))
	if err != nil || !ip.Unmap().IsLoopback() {
		return false
	}
	return r.Header.Get("X-Forwarded-For") == "" && r.Header.Get("Forwarded") == ""
}

// bearer returns the token of an "Authorization: Bearer" header.
func bearer(r *http.Request) (string, bool) {
	scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	return strings.TrimSpace(token), true
}

// Handler serves the metrics in the Prometheus text format, at whatever
// path the site mounts it on, usually GET /metrics. web.ClientIP must run
// before it.
//
// A caller on this machine is always served, which is how a Prometheus or
// an agent on the same server reads it. Anyone else must send
//
//	Authorization: Bearer <token>
//
// with the token given here (METRICS_TOKEN), which is compared in constant
// time; the token is never read from the address. A wrong or missing token
// gets 401. With no token set, anyone else gets the same 404 as a page
// that does not exist. Do not proxy the path from the public web server.
func (m *Metrics) Handler(token config.Secret) http.Handler {
	want := sha256.Sum256([]byte(token.Reveal()))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !local(r) {
			if token == "" {
				web.Error(w, r, http.StatusNotFound)
				return
			}
			// Hashing both sides first makes the comparison take the
			// same time whatever the lengths are.
			sent, ok := bearer(r)
			got := sha256.Sum256([]byte(sent))
			if !ok || subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
				w.Header().Set("WWW-Authenticate", `Bearer realm="metrics"`)
				web.Error(w, r, http.StatusUnauthorized)
				return
			}
		}
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			w.Header().Set("Allow", "GET, HEAD")
			web.Error(w, r, http.StatusMethodNotAllowed)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), readTimeout)
		defer cancel()
		var b bytes.Buffer
		m.write(ctx, &b)
		h := w.Header()
		h.Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		_, _ = w.Write(b.Bytes())
	})
}

// PoolGauges adds the database pool's state to m: connections in use, idle
// and being opened (keel_db_pool_connections), the pool's size limit
// (keel_db_pool_max_connections), and how often and for how long a request
// had to wait because every connection was in use (keel_db_pool_waits_total
// and keel_db_pool_wait_seconds_total). Waits that keep rising mean the
// pool is too small or queries are too slow.
func PoolGauges(m *Metrics, pool *pgxpool.Pool) {
	const conns = "keel_db_pool_connections"
	const help = "Database connections in the pool, by state."
	m.Gauge(conns, help, map[string]string{"state": "in_use"}, func(context.Context) (float64, error) {
		return float64(pool.Stat().AcquiredConns()), nil
	})
	m.Gauge(conns, help, map[string]string{"state": "idle"}, func(context.Context) (float64, error) {
		return float64(pool.Stat().IdleConns()), nil
	})
	m.Gauge(conns, help, map[string]string{"state": "opening"}, func(context.Context) (float64, error) {
		return float64(pool.Stat().ConstructingConns()), nil
	})
	m.Gauge("keel_db_pool_max_connections", "The most database connections the pool opens.", nil, func(context.Context) (float64, error) {
		return float64(pool.Stat().MaxConns()), nil
	})
	m.Counter("keel_db_pool_waits_total", "Times a connection was asked for while every one was in use.", nil, func(context.Context) (float64, error) {
		return float64(pool.Stat().EmptyAcquireCount()), nil
	})
	m.Counter("keel_db_pool_wait_seconds_total", "Time spent waiting for a free database connection.", nil, func(context.Context) (float64, error) {
		return pool.Stat().EmptyAcquireWaitTime().Seconds(), nil
	})
}

// BackupGauges adds two values about backups to m: how many seconds ago the
// newest good backup finished (keel_backup_age_seconds) and its size
// (keel_backup_last_size_bytes). With no good backup yet the age is +Inf,
// so a rule such as "older than 26 hours" fires, and the size is 0. Each
// reads one row from the database when the metrics are asked for.
func BackupGauges(m *Metrics, b *Backups) {
	latest := func(ctx context.Context) (Backup, bool, error) {
		bk, err := b.Latest(ctx)
		if errors.Is(err, ErrNoBackup) {
			return Backup{}, false, nil
		}
		return bk, err == nil, err
	}
	m.Gauge("keel_backup_age_seconds", "Seconds since the newest good database backup finished.", nil, func(ctx context.Context) (float64, error) {
		bk, ok, err := latest(ctx)
		if err != nil {
			return 0, err
		}
		if !ok {
			return math.Inf(1), nil
		}
		return math.Max(0, b.o.now().Sub(bk.FinishedAt).Seconds()), nil
	})
	m.Gauge("keel_backup_last_size_bytes", "Size of the newest good database backup.", nil, func(ctx context.Context) (float64, error) {
		bk, _, err := latest(ctx)
		if err != nil {
			return 0, err
		}
		return float64(bk.Size), nil
	})
}
