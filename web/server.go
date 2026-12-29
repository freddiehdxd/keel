// Package web holds the HTTP pieces every site shares: the server lifecycle,
// request logging, panic recovery, health checks, htmx helpers and static
// asset serving.
package web

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// Config holds the HTTP server settings.
type Config struct {
	// Port is the TCP port on 127.0.0.1. Each site on a server gets its own.
	Port int
	// ShutdownTimeout is how long open requests may take to finish after a
	// stop signal.
	ShutdownTimeout time.Duration
}

// LoadConfig reads PORT (default 8080) and SHUTDOWN_TIMEOUT (default 15s).
func LoadConfig(l *config.Loader) Config {
	return Config{
		Port:            l.Int("PORT", config.Default("8080")),
		ShutdownTimeout: l.Duration("SHUTDOWN_TIMEOUT", config.Default("15s")),
	}
}

// NewLogger returns the logger a site uses: readable text in development and
// JSON, one object per line, everywhere else.
func NewLogger(env config.Env, w io.Writer) *slog.Logger {
	if env == config.Development {
		return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
	}
	return slog.New(slog.NewJSONHandler(w, nil))
}

// loopback is the only address a Keel server listens on. Nginx is the only
// thing exposed to the internet; the Go process is reachable from the same
// machine alone. It is a constant on purpose: there is no setting for it.
const loopback = "127.0.0.1"

// listenLoopback opens a TCP listener on 127.0.0.1.
func listenLoopback(port int) (net.Listener, error) {
	return net.Listen("tcp4", net.JoinHostPort(loopback, strconv.Itoa(port)))
}

// Run serves h on 127.0.0.1:cfg.Port until ctx is cancelled or the process
// receives an interrupt or terminate signal. It then stops accepting
// connections, lets open requests finish for up to cfg.ShutdownTimeout, and
// returns nil. It returns an error at once if the port cannot be opened.
//
// The listen address is always loopback; only the port is configurable.
func Run(ctx context.Context, cfg Config, h http.Handler, log *slog.Logger) error {
	if cfg.Port < 1 || cfg.Port > 65535 {
		return fmt.Errorf("PORT must be between 1 and 65535")
	}
	ln, err := listenLoopback(cfg.Port)
	if err != nil {
		return fmt.Errorf("listen on %s:%d: %w", loopback, cfg.Port, err)
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, ln, cfg, h, log)
}

// shutdownKey is the context key for the server's shutdown signal.
type shutdownKey struct{}

// WithShutdownSignal returns a context carrying a channel that is closed when
// the server begins to shut down. Run puts one into every request's context;
// tests of streaming handlers use this function to supply their own.
func WithShutdownSignal(ctx context.Context, stopping <-chan struct{}) context.Context {
	return context.WithValue(ctx, shutdownKey{}, stopping)
}

// ShuttingDown returns a channel that is closed when the server handling this
// request begins to shut down. A handler that keeps its response open, such
// as a server-sent events stream, must select on it and return, otherwise
// every restart would wait out the full shutdown timeout:
//
//	select {
//	case <-web.ShuttingDown(r.Context()):
//		return
//	case <-r.Context().Done():
//		return
//	case msg := <-events:
//		...
//	}
//
// On a context that did not come from Run the channel never closes.
func ShuttingDown(ctx context.Context) <-chan struct{} {
	ch, _ := ctx.Value(shutdownKey{}).(<-chan struct{})
	return ch
}

// serve runs the server on ln until ctx is done, then shuts down gracefully.
func serve(ctx context.Context, ln net.Listener, cfg Config, h http.Handler, log *slog.Logger) error {
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
	stopping := make(chan struct{})
	var stoppingSignal <-chan struct{} = stopping
	srv.BaseContext = func(net.Listener) context.Context {
		return WithShutdownSignal(context.Background(), stoppingSignal)
	}
	failed := make(chan error, 1)
	go func() {
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			failed <- err
		}
	}()
	log.Info("server listening", "addr", ln.Addr().String())

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
	}

	timeout := cfg.ShutdownTimeout
	if timeout <= 0 {
		timeout = 15 * time.Second
	}
	log.Info("server stopping", "drain_timeout", timeout.String())
	// Tell open streams to finish; ordinary requests simply run to the end.
	close(stopping)
	shutdownCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("shutdown did not finish in %s: %w", timeout, err)
	}
	log.Info("server stopped")
	return nil
}
