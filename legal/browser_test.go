package legal

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// The banner's behaviour lives in JavaScript, in the browser's cookie jar
// and in what the server puts in the next page, so it is tested where it
// runs: an installed Chrome or Edge loads a page with the banner from a
// server with the real security headers. The page's self-test answers the
// banner the way a visitor would (refuse, reopen, accept, choose), reloads
// between answers, and posts what it found back here.
func TestBannerInARealBrowser(t *testing.T) {
	t.Run("default", func(t *testing.T) { testBanner(t) })
	t.Run("reduced motion", func(t *testing.T) { testBanner(t, "--force-prefers-reduced-motion") })
}

func testBanner(t *testing.T, flags ...string) {
	keeltest.Browser(t) // skip, or fail when a browser is required, before any setup

	tokens, err := os.ReadFile(filepath.Join("..", "ui", "css", "keel.css"))
	if err != nil {
		t.Fatal(err)
	}
	selftest, err := os.ReadFile(filepath.Join("testdata", "selftest.js"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(tokens) + "\n[hidden]{display:none!important}\n"
	assets, err := web.NewAssets(ui.Assets, Assets, fstest.MapFS{
		"css/site.css":      &fstest.MapFile{Data: []byte(css)},
		"test/selftest.js":  &fstest.MapFile{Data: selftest},
		"test/analytics.js": &fstest.MapFile{Data: []byte("window.keelTestAnalytics = true;\n")},
		"test/marketing.js": &fstest.MapFile{Data: []byte("window.keelTestMarketing = true;\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	consents := New(Options{Categories: []Category{Analytics, Marketing}, Assets: assets, PolicyHref: "/privacy", Endpoint: DefaultPath})

	var (
		mu       sync.Mutex
		note     = []byte("null")
		report   = make(chan []byte, 1)
		kept     atomic.Int64
		keptBad  atomic.Int64
		keepPath = consents.Handler()
	)
	m := http.NewServeMux()
	m.Handle(web.StaticPrefix, assets.Handler())
	// The real handler, counted: every answer must reach it and come back
	// with the cookie set by the server.
	m.HandleFunc("POST "+DefaultPath, func(w http.ResponseWriter, r *http.Request) {
		keepPath.ServeHTTP(w, r)
		if strings.HasPrefix(w.Header().Get("Set-Cookie"), CookieName+"="+consents.Version()+":") {
			kept.Add(1)
		} else {
			keptBad.Add(1)
		}
	})
	m.HandleFunc("GET /test", func(w http.ResponseWriter, r *http.Request) {
		answer := FromRequest(r)
		body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			decided := "false"
			if answer.Decided() {
				decided = "true"
			}
			parts := templ.Join(
				consents.Banner(),
				templ.Raw(`<main><a id="behind" href="/test">A link behind the banner</a> `),
				SettingsLink(),
				templ.Raw(`<div id="server" data-decided="`+decided+`" data-allowed="`+strings.Join(answer.Categories(), " ")+`"></div></main>`),
				Script("analytics", assets.Path("test/analytics.js")),
				Script("marketing", assets.Path("test/marketing.js")),
			)
			if err := parts.Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, `<script src="`+assets.Path("test/selftest.js")+`" defer nonce="`+web.Nonce(ctx)+`"></script>`)
			return err
		})
		page := ui.Page{Meta: seo.Meta{Title: "Consent self-test"}, Assets: assets}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = ui.Base(page).Render(templ.WithChildren(r.Context(), body), w)
	})
	m.HandleFunc("GET /test/kept", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strconv.FormatInt(kept.Load(), 10))
	})
	// What each stage of the self-test leaves for the next, across a reload.
	m.HandleFunc("POST /test/note", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		mu.Lock()
		note = body
		mu.Unlock()
	})
	m.HandleFunc("GET /test/note", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(note)
	})
	m.HandleFunc("POST /test/report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		select {
		case report <- body:
		default:
		}
	})

	var h http.Handler = consents.Middleware(m)
	h = web.CSRF(h)
	h = web.SecureHeaders(web.SecurityOptions{Env: config.Development})(h)
	srv := httptest.NewServer(h)
	defer srv.Close()

	run := keeltest.StartBrowser(t, srv.URL+"/test", flags...)
	body := run.AwaitReport(t, report, 90*time.Second)

	var results []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &results); err != nil {
		t.Fatalf("unreadable self-test report: %v\n%.1000s", err, body)
	}
	if len(results) < 80 {
		t.Errorf("only %d checks ran; the self-test stopped early", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("FAILED: %s  %s", r.Name, r.Detail)
		}
	}
	// Three answers were given: refuse, accept, choose.
	if kept.Load() != 3 || keptBad.Load() != 0 {
		t.Errorf("the site set the cookie %d times and declined %d times, want 3 and 0", kept.Load(), keptBad.Load())
	}
	t.Logf("%d checks ran in %s", len(results), run.Name())
}

// With Options.Reload the banner loads the page again after an answer that
// changes what the server should put in it, and only then.
func TestBannerReloadsWhenAsked(t *testing.T) {
	keeltest.Browser(t)
	selftest, err := os.ReadFile(filepath.Join("testdata", "reloadtest.js"))
	if err != nil {
		t.Fatal(err)
	}
	assets, err := web.NewAssets(ui.Assets, Assets, fstest.MapFS{
		"css/site.css":       &fstest.MapFile{Data: []byte("[hidden]{display:none!important}\n")},
		"test/reloadtest.js": &fstest.MapFile{Data: selftest},
		"test/analytics.js":  &fstest.MapFile{Data: []byte("window.keelTestAnalytics = true;\n")},
	})
	if err != nil {
		t.Fatal(err)
	}
	consents := New(Options{Categories: []Category{Analytics}, Assets: assets, Endpoint: DefaultPath, Reload: true})

	var loads atomic.Int64
	report := make(chan []byte, 1)
	m := http.NewServeMux()
	m.Handle(web.StaticPrefix, assets.Handler())
	Mount(muxRouter{m}, consents)
	m.HandleFunc("GET /test", func(w http.ResponseWriter, r *http.Request) {
		loads.Add(1)
		body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			parts := templ.Join(consents.Banner(), SettingsLink(), Script("analytics", assets.Path("test/analytics.js")))
			if err := parts.Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, `<script src="`+assets.Path("test/reloadtest.js")+`" defer nonce="`+web.Nonce(ctx)+`"></script>`)
			return err
		})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_ = ui.Base(ui.Page{Meta: seo.Meta{Title: "Reload self-test"}, Assets: assets}).Render(templ.WithChildren(r.Context(), body), w)
	})
	m.HandleFunc("GET /test/loads", func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, strconv.FormatInt(loads.Load(), 10))
	})
	m.HandleFunc("POST /test/report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		select {
		case report <- body:
		default:
		}
	})
	var h http.Handler = consents.Middleware(m)
	h = web.CSRF(h)
	h = web.SecureHeaders(web.SecurityOptions{Env: config.Development})(h)
	srv := httptest.NewServer(h)
	defer srv.Close()

	run := keeltest.StartBrowser(t, srv.URL+"/test")
	body := run.AwaitReport(t, report, 60*time.Second)
	var got struct {
		Error     string `json:"error"`
		Loads     int    `json:"loads"`
		Allowed   string `json:"allowed"`
		Analytics bool   `json:"analytics"`
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("unreadable report: %v\n%.500s", err, body)
	}
	if got.Error != "" || got.Loads != 2 || got.Allowed != "analytics" || !got.Analytics {
		t.Errorf("after accepting: %+v; want the page loaded twice, with the analytics script allowed and run", got)
	}
}
