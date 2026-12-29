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
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/web"
)

type fakeRouter struct {
	patterns []string
	handler  http.HandlerFunc
	handlers map[string]http.HandlerFunc
}

func (f *fakeRouter) Get(pattern string, h http.HandlerFunc) {
	f.patterns = append(f.patterns, pattern)
	f.handler = h
	if f.handlers == nil {
		f.handlers = map[string]http.HandlerFunc{}
	}
	f.handlers[pattern] = h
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

type reloadRecorder struct {
	*httptest.ResponseRecorder
	onFlush func()
}

func (w reloadRecorder) Flush() {
	w.ResponseRecorder.Flush()
	w.onFlush()
}

func TestReloadDuringHelloFlush(t *testing.T) {
	file := filepath.Join(t.TempDir(), "reload")
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	rec := httptest.NewRecorder()
	// Change the file before the first flush returns, as a fast client can.
	w := reloadRecorder{rec, func() {
		if strings.Contains(rec.Body.String(), "event: reload\n") {
			cancel()
			return
		}
		if err := os.WriteFile(file, []byte("1"), 0o644); err != nil {
			t.Fatal(err)
		}
	}}
	reloadStream(file)(w, httptest.NewRequestWithContext(ctx, "GET", ReloadPath, nil))
	if !strings.Contains(rec.Body.String(), "event: reload\n") {
		t.Fatalf("missed the change during hello: %q", rec.Body.String())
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

func mailFixture(t *testing.T) (*fakeRouter, *mail.Capture) {
	t.Helper()
	c, err := mail.NewCapture(filepath.Join(t.TempDir(), "mail"), "Site <no-reply@example.com>")
	if err != nil {
		t.Fatal(err)
	}
	r := &fakeRouter{}
	MountMail(r, config.Development, c, "/static/css/site.css")
	return r, c
}

func serve(h http.HandlerFunc, target string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	h(rec, httptest.NewRequest("GET", target, nil))
	return rec
}

func TestMailViewerListsAndShowsCapturedMail(t *testing.T) {
	r, c := mailFixture(t)
	for _, p := range []string{MailPath, MailPath + "/view", MailPath + "/html"} {
		if r.handlers[p] == nil {
			t.Fatalf("route %s was not mounted (have %v)", p, r.patterns)
		}
	}
	err := c.Send(context.Background(), mail.Message{
		To:      "person@example.org",
		Subject: `Verify <b>"now"</b>`,
		Text:    "Open http://127.0.0.1:8080/verify?token=abc&x=1 to verify.\n<script>alert(1)</script>",
		HTML:    `<p style="color:red">Verify</p>`,
	})
	if err != nil {
		t.Fatal(err)
	}
	list, _ := c.List()

	page := serve(r.handlers[MailPath], MailPath)
	body := page.Body.String()
	if page.Code != 200 || !strings.Contains(body, "person@example.org") {
		t.Fatalf("list page: %d\n%s", page.Code, body)
	}
	if strings.Contains(body, "<b>") || !strings.Contains(body, "Verify &lt;b&gt;") {
		t.Fatalf("the subject is not escaped on the list page:\n%s", body)
	}
	if !strings.Contains(body, "id="+list[0].ID) {
		t.Fatalf("list page does not link to the message:\n%s", body)
	}
	if strings.Contains(body, "<style") || strings.Contains(body, "style=") {
		t.Fatalf("the viewer page uses inline styles, which the policy blocks:\n%s", body)
	}

	view := serve(r.handlers[MailPath+"/view"], MailPath+"/view?id="+list[0].ID)
	body = view.Body.String()
	if view.Code != 200 {
		t.Fatalf("view: %d", view.Code)
	}
	if strings.Contains(body, "<script>alert") {
		t.Fatalf("the message text was rendered as HTML:\n%s", body)
	}
	// The link in the text is clickable, with the ampersand escaped.
	if !strings.Contains(body, `href="http://127.0.0.1:8080/verify?token=abc&amp;x=1"`) {
		t.Fatalf("the link in the text is not clickable:\n%s", body)
	}

	html := serve(r.handlers[MailPath+"/html"], MailPath+"/html?id="+list[0].ID)
	if html.Code != 200 || html.Body.String() != `<p style="color:red">Verify</p>` {
		t.Fatalf("html view: %d %q", html.Code, html.Body.String())
	}
	// The HTML body is shown in a sandbox: no scripts, nothing from outside.
	csp := html.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox") || !strings.Contains(csp, "default-src 'none'") || strings.Contains(csp, "script-src") {
		t.Fatalf("html view policy = %q", csp)
	}
}

func TestMailViewerRejectsBadIDs(t *testing.T) {
	r, _ := mailFixture(t)
	for _, id := range []string{"", "../secret", "nope", "1-zz"} {
		for _, p := range []string{MailPath + "/view", MailPath + "/html"} {
			if rec := serve(r.handlers[p], p+"?id="+id); rec.Code != http.StatusNotFound {
				t.Errorf("%s?id=%q returned %d", p, id, rec.Code)
			}
		}
	}
}

func TestMailViewerIsNotMountedOutsideDevelopment(t *testing.T) {
	c, _ := mail.NewCapture(t.TempDir(), "no-reply@example.com")
	for _, env := range []config.Env{config.Production, config.Test} {
		r := &fakeRouter{}
		MountMail(r, env, c, "")
		if len(r.patterns) != 0 {
			t.Errorf("env %s: mounted %v", env, r.patterns)
		}
	}
	r := &fakeRouter{}
	MountMail(r, config.Development, nil, "")
	if len(r.patterns) != 0 {
		t.Errorf("mounted %v without a capture", r.patterns)
	}
}
