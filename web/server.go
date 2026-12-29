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
	"sync"
	"sync/atomic"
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
//
// When systemd started the process with a listening socket (socket
// activation: a .socket unit beside the service), that socket is used
// instead of opening the port. systemd keeps the socket open across a
// restart of the service, so connections that arrive while the new binary
// starts wait in the socket's queue instead of being refused: a deploy
// drops no requests. A socket handed over this way is refused unless it is
// a TCP socket on 127.0.0.1.
func Run(ctx context.Context, cfg Config, h http.Handler, log *slog.Logger) error {
	ln, err := systemdListener(os.Getenv, os.Getpid(), func(fd uintptr) *os.File { return os.NewFile(fd, "systemd-socket") })
	if err != nil {
		return err
	}
	if ln != nil {
		// The variables are for this process only; a program it starts
		// (ffmpeg, pg_dump) must not think the socket is its own.
		os.Unsetenv("LISTEN_PID")
		os.Unsetenv("LISTEN_FDS")
		os.Unsetenv("LISTEN_FDNAMES")
		log.Info("using the listening socket systemd handed over")
	} else {
		if cfg.Port < 1 || cfg.Port > 65535 {
			return fmt.Errorf("PORT must be between 1 and 65535")
		}
		if ln, err = listenLoopback(cfg.Port); err != nil {
			return fmt.Errorf("listen on %s:%d: %w", loopback, cfg.Port, err)
		}
	}
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return serve(ctx, ln, cfg, h, log)
}

// systemdFirstFD is the number of the first socket systemd passes.
const systemdFirstFD = 3

// systemdListener returns the listening socket systemd handed to this
// process, or nil when there is none. systemd says so with two variables:
// LISTEN_PID, which must be this process's id (so a child that inherits the
// environment does not take the socket for its own), and LISTEN_FDS, the
// number of sockets, starting at file descriptor 3. Exactly one is
// accepted, and only a TCP socket bound to 127.0.0.1: the rule that a Keel
// server listens on loopback alone holds however it is started.
func systemdListener(getenv func(string) string, pid int, open func(fd uintptr) *os.File) (net.Listener, error) {
	if getenv("LISTEN_FDS") == "" || getenv("LISTEN_PID") != strconv.Itoa(pid) {
		return nil, nil
	}
	if getenv("LISTEN_FDS") != "1" {
		return nil, errors.New("systemd handed over " + getenv("LISTEN_FDS") + " sockets; the service's .socket unit must have exactly one ListenStream")
	}
	f := open(systemdFirstFD)
	if f == nil {
		return nil, errors.New("the socket systemd handed over could not be opened")
	}
	// FileListener makes its own copy of the descriptor.
	defer f.Close()
	ln, err := net.FileListener(f)
	if err != nil {
		return nil, fmt.Errorf("the socket systemd handed over cannot be used: %w", err)
	}
	addr, ok := ln.Addr().(*net.TCPAddr)
	if !ok || !addr.IP.Equal(net.ParseIP(loopback)) {
		_ = ln.Close()
		return nil, fmt.Errorf("the socket systemd handed over listens on %s; it must be a TCP socket on %s (ListenStream=%s:PORT)", ln.Addr(), loopback, loopback)
	}
	return ln, nil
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

// openConns keeps count of the connections the server has open.
type openConns struct {
	mu  sync.Mutex
	set map[net.Conn]struct{}
}

// track is the server's ConnState hook.
func (o *openConns) track(c net.Conn, state http.ConnState) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if state == http.StateClosed || state == http.StateHijacked {
		delete(o.set, c)
	} else {
		o.set[c] = struct{}{}
	}
}

// count returns how many connections are open.
func (o *openConns) count() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.set)
}

// serve runs the server on ln until ctx is done, then shuts down gracefully.
//
// Stopping is done in an order that loses no request that reached this
// process. Go's own Shutdown drops a request it reads after shutdown has
// begun, even on a connection it accepted a moment earlier. So Shutdown is
// left for last. First the listener is closed: nothing new is accepted,
// and with a socket held by systemd new connections simply wait there for
// the next process. Then keep-alives are switched off, so every connection
// closes after the answer it is owed and a proxy stops sending new requests
// down old connections. The server then waits, serving as usual, until
// every connection it accepted has been answered and closed. Only then is
// Shutdown called, with nothing left for it to drop.
func serve(ctx context.Context, ln net.Listener, cfg Config, h http.Handler, log *slog.Logger) error {
	open := &openConns{set: map[net.Conn]struct{}{}}
	srv := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
		ConnState:         open.track,
	}
	stopping := make(chan struct{})
	var stoppingSignal <-chan struct{} = stopping
	srv.BaseContext = func(net.Listener) context.Context {
		return WithShutdownSignal(context.Background(), stoppingSignal)
	}
	var closing atomic.Bool
	failed := make(chan error, 1)
	accepting := make(chan struct{})
	go func() {
		defer close(accepting)
		// Once stopping has begun, the listener is closed on purpose and
		// the error that causes is not a failure.
		if err := srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) && !closing.Load() {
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
	deadline := time.Now().Add(timeout)
	log.Info("server stopping", "drain_timeout", timeout.String())
	// Tell open streams to finish; ordinary requests simply run to the end.
	close(stopping)

	// Stop accepting. When the accept loop has returned, every connection
	// it took is known to the count below.
	closing.Store(true)
	_ = ln.Close()
	<-accepting
	// Each connection now closes after its answer; idle ones close at once.
	srv.SetKeepAlivesEnabled(false)
	for open.count() > 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}

	shutdownCtx, cancel := context.WithDeadline(context.Background(), deadline.Add(100*time.Millisecond))
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil {
		_ = srv.Close()
		return fmt.Errorf("shutdown did not finish in %s: %w", timeout, err)
	}
	log.Info("server stopped")
	return nil
}
