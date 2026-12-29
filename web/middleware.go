package web

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"log/slog"
	"net/http"
	"runtime/debug"
	"time"
)

// requestIDKey is the context key for the request ID.
type requestIDKey struct{}

// RequestID gives every request a random ID, stores it in the request
// context and returns it in the X-Request-ID response header, so a log line
// can be matched to what a visitor reports. An X-Request-ID sent by the
// client is ignored: the ID is always generated here.
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b [16]byte
		if _, err := rand.Read(b[:]); err != nil {
			panic(err) // crypto/rand does not fail on supported platforms
		}
		id := hex.EncodeToString(b[:])
		w.Header().Set("X-Request-ID", id)
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), requestIDKey{}, id)))
	})
}

// RequestIDFrom returns the request ID stored by RequestID, or "" if there is
// none.
func RequestIDFrom(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

// recorder wraps a ResponseWriter to remember the status, the byte count and
// whether the response has started.
type recorder struct {
	http.ResponseWriter
	status  int
	bytes   int64
	started bool
}

// record returns w as a *recorder, reusing an existing one so that stacked
// middleware share the same state.
func record(w http.ResponseWriter) *recorder {
	if rec, ok := w.(*recorder); ok {
		return rec
	}
	return &recorder{ResponseWriter: w, status: http.StatusOK}
}

// WriteHeader records the status and marks the response as started.
func (r *recorder) WriteHeader(status int) {
	if !r.started {
		r.status = status
		r.started = true
	}
	r.ResponseWriter.WriteHeader(status)
}

// Write counts bytes and marks the response as started.
func (r *recorder) Write(p []byte) (int, error) {
	r.started = true
	n, err := r.ResponseWriter.Write(p)
	r.bytes += int64(n)
	return n, err
}

// Flush passes through to the underlying writer, which streaming responses
// such as server-sent events rely on.
func (r *recorder) Flush() {
	r.started = true
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// LogRequests logs one line per request with the method, path, status,
// response size, duration, request ID and client IP (when ClientIP runs
// before it). The query string is never logged,
// because it can carry tokens. Responses with a 5xx status are logged as
// errors.
func LogRequests(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()
			rec := record(w)
			defer func() {
				level := slog.LevelInfo
				if rec.status >= 500 {
					level = slog.LevelError
				}
				log.LogAttrs(r.Context(), level, "request",
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.Int("status", rec.status),
					slog.Int64("bytes", rec.bytes),
					slog.Float64("duration_ms", float64(time.Since(start).Microseconds())/1000),
					slog.String("request_id", RequestIDFrom(r.Context())),
					slog.String("ip", ClientIPFrom(r.Context())),
				)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}

// Recover turns a panic in a handler into a logged error and a 500 response,
// written through Error, so the visitor sees the site's error page when
// Errors is mounted above this middleware. Mount it after SecureHeaders, so
// that page carries the nonce its scripts need (see Errors). The log line carries the stack and
// the request ID. If the response had already started, nothing more is
// written. http.ErrAbortHandler is passed through, as net/http expects.
func Recover(log *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rec := record(w)
			defer func() {
				v := recover()
				if v == nil {
					return
				}
				if v == http.ErrAbortHandler {
					panic(v)
				}
				log.LogAttrs(r.Context(), slog.LevelError, "panic in handler",
					slog.Any("panic", v),
					slog.String("method", r.Method),
					slog.String("path", r.URL.Path),
					slog.String("request_id", RequestIDFrom(r.Context())),
					slog.String("stack", string(debug.Stack())),
				)
				if rec.started {
					return
				}
				Error(rec, r, http.StatusInternalServerError)
			}()
			next.ServeHTTP(rec, r)
		})
	}
}
