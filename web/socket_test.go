//go:build !windows

package web

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// handedOver returns what systemd would give a service for a socket
// listening at addr: a copy of the listening socket as a file.
func handedOver(t *testing.T, addr string) (*os.File, string) {
	t.Helper()
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	f, err := ln.(*net.TCPListener).File()
	if err != nil {
		t.Fatal(err)
	}
	listening := ln.Addr().String()
	ln.Close() // the copy keeps the socket open, as systemd does
	return f, listening
}

func env(m map[string]string) func(string) string { return func(k string) string { return m[k] } }

func TestTheSocketSystemdHandsOverIsUsed(t *testing.T) {
	f, addr := handedOver(t, "127.0.0.1:0")
	ln, err := systemdListener(env(map[string]string{"LISTEN_PID": "4242", "LISTEN_FDS": "1"}), 4242, func(uintptr) *os.File { return f })
	if err != nil || ln == nil {
		t.Fatalf("listener = %v, %v", ln, err)
	}
	defer ln.Close()
	if ln.Addr().String() != addr {
		t.Errorf("listening on %s; want the handed-over %s", ln.Addr(), addr)
	}
}

func TestNoSocketMeansOpenThePort(t *testing.T) {
	never := func(uintptr) *os.File { t.Fatal("a descriptor was opened"); return nil }
	for name, vars := range map[string]map[string]string{
		"nothing set":         {},
		"meant for another":   {"LISTEN_PID": "1", "LISTEN_FDS": "1"},
		"a count with no pid": {"LISTEN_FDS": "1"},
	} {
		if ln, err := systemdListener(env(vars), 4242, never); ln != nil || err != nil {
			t.Errorf("%s: %v, %v", name, ln, err)
		}
	}
}

func TestASocketThatIsNotLoopbackIsRefused(t *testing.T) {
	f, _ := handedOver(t, "0.0.0.0:0")
	ln, err := systemdListener(env(map[string]string{"LISTEN_PID": "7", "LISTEN_FDS": "1"}), 7, func(uintptr) *os.File { return f })
	if err == nil || ln != nil || !strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("a socket on every address: %v, %v", ln, err)
	}
	if _, err := systemdListener(env(map[string]string{"LISTEN_PID": "7", "LISTEN_FDS": "2"}), 7, func(uintptr) *os.File { return nil }); err == nil {
		t.Error("two sockets were accepted")
	}
}

// TestARestartOnAHeldSocketDropsNoRequests is the reason for all this: the
// socket outlives the server, so while one server stops and the next starts
// nobody is refused.
func TestARestartOnAHeldSocketDropsNoRequests(t *testing.T) {
	held, addr := handedOver(t, "127.0.0.1:0") // what systemd keeps
	defer held.Close()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	start := func(name string) (stop func()) {
		ln, err := net.FileListener(held)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan struct{})
		go func() {
			defer close(done)
			serve(ctx, ln, Config{ShutdownTimeout: 5 * time.Second}, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				time.Sleep(5 * time.Millisecond)
				w.Write([]byte(name))
			}), log)
		}()
		return func() { cancel(); <-done }
	}

	var failed, served atomic.Int64
	var firstErr atomic.Pointer[error]
	stopLoad := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// A new connection for each request, as Nginx may make.
			client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
			for {
				select {
				case <-stopLoad:
					return
				default:
				}
				resp, err := client.Get("http://" + addr + "/")
				if err != nil {
					failed.Add(1)
					firstErr.CompareAndSwap(nil, &err)
					continue
				}
				io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
				served.Add(1)
			}
		}()
	}

	stopA := start("a")
	time.Sleep(100 * time.Millisecond)
	// Three restarts in a row, each with a gap in which no server runs.
	for i := 0; i < 3; i++ {
		stopA()
		time.Sleep(50 * time.Millisecond)
		stopA = start("b" + strconv.Itoa(i))
		time.Sleep(100 * time.Millisecond)
	}
	close(stopLoad)
	wg.Wait()
	stopA()
	if failed.Load() != 0 || served.Load() < 50 {
		why := "none"
		if e := firstErr.Load(); e != nil {
			why = (*e).Error()
		}
		t.Fatalf("%d requests failed and %d were served across three restarts; the first failure: %s", failed.Load(), served.Load(), why)
	}
}
