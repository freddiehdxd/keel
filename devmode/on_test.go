//go:build keeldev

package devmode

import (
	"bufio"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/web"
)

type fakeRouter struct {
	patterns []string
	handler  http.HandlerFunc
}

func (f *fakeRouter) Get(pattern string, h http.HandlerFunc) {
	f.patterns = append(f.patterns, pattern)
	f.handler = h
}

func TestDevBuildRefusesToRunOutsideDevelopment(t *testing.T) {
	if !Compiled {
		t.Fatal("Compiled is false with the keeldev build tag")
	}
	if err := Check(config.Development); err != nil {
		t.Fatalf("Check(development) = %v", err)
	}
	for _, env := range []config.Env{config.Production, config.Test} {
		if err := Check(env); err == nil {
			t.Errorf("a dev build accepted KEEL_ENV=%s", env)
		}
		if Enabled(env) {
			t.Errorf("Enabled(%s) is true", env)
		}
		r := &fakeRouter{}
		Mount(r, env, "reload")
		if len(r.patterns) != 0 {
			t.Errorf("Mount registered %v for env %s", r.patterns, env)
		}
	}
}

func TestReloadStreamSendsHelloThenReload(t *testing.T) {
	reloadFile := filepath.Join(t.TempDir(), "reload")
	r := &fakeRouter{}
	Mount(r, config.Development, reloadFile)
	if len(r.patterns) != 1 || r.patterns[0] != ReloadPath {
		t.Fatalf("Mount registered %v, want [%s]", r.patterns, ReloadPath)
	}
	srv := httptest.NewServer(r.handler)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("Content-Type = %q", ct)
	}
	if resp.Header.Get("X-Accel-Buffering") != "no" {
		t.Error("the stream must tell Nginx not to buffer it")
	}

	events := make(chan string, 8)
	go func() {
		sc := bufio.NewScanner(resp.Body)
		for sc.Scan() {
			if name, ok := strings.CutPrefix(sc.Text(), "event: "); ok {
				events <- name
			}
		}
		close(events)
	}()
	expect := func(want string) {
		t.Helper()
		select {
		case got, ok := <-events:
			if !ok || got != want {
				t.Fatalf("event = %q (open=%v), want %q", got, ok, want)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("no %q event arrived", want)
		}
	}
	expect("hello")
	if err := os.WriteFile(reloadFile, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect("reload")
	if err := os.WriteFile(reloadFile, []byte("2"), 0o644); err != nil {
		t.Fatal(err)
	}
	expect("reload")
}

func TestReloadStreamEndsWhenTheServerStops(t *testing.T) {
	r := &fakeRouter{}
	Mount(r, config.Development, filepath.Join(t.TempDir(), "reload"))
	stopping := make(chan struct{})
	srv := httptest.NewUnstartedServer(r.handler)
	srv.Config.BaseContext = func(net.Listener) context.Context {
		return web.WithShutdownSignal(context.Background(), stopping)
	}
	srv.Start()
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	ended := make(chan struct{})
	go func() {
		_, _ = io.Copy(io.Discard, resp.Body)
		close(ended)
	}()
	select {
	case <-ended:
		t.Fatal("the stream ended before the server was told to stop")
	case <-time.After(300 * time.Millisecond):
	}
	close(stopping)
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("the live-reload stream stayed open after the server began stopping; shutdown would hang on it")
	}
}
