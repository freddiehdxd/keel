package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Health serves the two health endpoints. Live answers "is the process up";
// Ready answers "can it do its job", by running the registered checks.
type Health struct {
	log          *slog.Logger
	checkTimeout time.Duration

	mu     sync.RWMutex
	checks []healthCheck
}

// healthCheck is one named readiness check.
type healthCheck struct {
	name string
	fn   func(context.Context) error
}

// NewHealth returns a Health with no checks. Failed checks are logged to log
// with their error; the HTTP response only names them.
func NewHealth(log *slog.Logger) *Health {
	return &Health{log: log, checkTimeout: 2 * time.Second}
}

// Add registers a readiness check, for example a database ping. name appears
// in the response when the check fails, so keep it short and free of detail.
func (h *Health) Add(name string, check func(context.Context) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.checks = append(h.checks, healthCheck{name: name, fn: check})
}

// Live responds 200 as long as the process can serve HTTP. Mount it at
// /healthz.
func (h *Health) Live(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, "ok\n")
}

// Ready runs every check, each with a short timeout, and responds 200 when
// all pass or 503 naming the ones that failed. Error details go to the log,
// never to the response. Mount it at /readyz.
func (h *Health) Ready(w http.ResponseWriter, r *http.Request) {
	h.mu.RLock()
	checks := append([]healthCheck(nil), h.checks...)
	h.mu.RUnlock()

	var failed []string
	for _, c := range checks {
		ctx, cancel := context.WithTimeout(r.Context(), h.checkTimeout)
		err := c.fn(ctx)
		cancel()
		if err != nil {
			failed = append(failed, c.name)
			h.log.Error("readiness check failed", "check", c.name, "error", err.Error())
		}
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if len(failed) > 0 {
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "unavailable: "+strings.Join(failed, ", ")+"\n")
		return
	}
	_, _ = io.WriteString(w, "ok\n")
}
