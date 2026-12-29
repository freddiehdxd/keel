package storageweb

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/storage/s3fake"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// The dropzone's behaviour lives in JavaScript and in the browser's own
// rules about talking to another site, so it is tested where it runs: an
// installed Chrome or Edge loads a page with three dropzones from a server
// with the real security headers, and the parts go to a stand-in storage
// service at a different address over HTTPS, which answers the browser's
// cross-origin questions the way a bucket's CORS rule does. The page's
// self-test makes its own files, drives the dropzones and posts what it
// found back here.
func TestDropzoneInARealBrowser(t *testing.T) {
	keeltest.Browser(t) // skip, or fail when a browser is required, before any setup
	pool := keeltest.NewDB(t, storage.Migrations)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	const part = 64 << 10
	fake := s3fake.New(s3fake.Credentials{AccessKeyID: "browser-test", SecretAccessKey: "browser-secret"}, "private")
	t.Cleanup(fake.Close)
	fake.MinPart = part
	driver, err := storage.NewR2(storage.R2Config{
		Endpoint: fake.URL, AccessKeyID: "browser-test", SecretAccessKey: "browser-secret", Bucket: "private", HTTPClient: fake.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	files := storage.New(pool, driver, log, storage.Options{PartSize: part, CompleteWait: 300 * time.Millisecond})
	t.Cleanup(files.Wait)
	files.Register(storage.Kind{Name: "doc", MaxSize: 2 << 20, Types: storage.PDF})
	files.Register(storage.Kind{Name: "pic", MaxSize: 1 << 20, Types: storage.Images,
		Variants: []storage.Variant{{Name: "small", Width: 16, Height: 16, Fit: storage.Cover}}})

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
		"css/site.css":     &fstest.MapFile{Data: []byte(css)},
		"test/selftest.js": &fstest.MapFile{Data: selftest},
	})
	if err != nil {
		t.Fatal(err)
	}

	var (
		mu     sync.Mutex
		note   = []byte("null")
		report = make(chan []byte, 1)
	)
	m := mux{http.NewServeMux()}
	m.Handle(web.StaticPrefix, assets.Handler())
	Mount(m, Config{Files: files, Log: log, Owner: func(*http.Request) (int64, bool) { return 1, true }})
	m.HandleFunc("GET /test", func(w http.ResponseWriter, r *http.Request) {
		body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			zones := templ.Join(
				Dropzone(DropzoneProps{Files: files, Kind: "doc", Assets: assets, Multiple: true, MaxFiles: 40, ID: "many"}),
				Dropzone(DropzoneProps{Files: files, Kind: "doc", Assets: assets, Multiple: true, MaxFiles: 2, ID: "pair"}),
				Dropzone(DropzoneProps{Files: files, Kind: "pic", Assets: assets, ID: "single"}),
			)
			if err := zones.Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, `<script src="`+assets.Path("test/selftest.js")+`" defer nonce="`+web.Nonce(ctx)+`"></script>`)
			return err
		})
		page := ui.Page{Meta: seo.Meta{Title: "Dropzone self-test"}, Assets: assets}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = ui.Base(page).Render(templ.WithChildren(r.Context(), body), w)
	})
	// Switches the self-test flips on the stand-in storage service.
	m.HandleFunc("POST /test/slow", func(w http.ResponseWriter, r *http.Request) {
		ms, _ := strconv.Atoi(r.URL.Query().Get("ms"))
		fake.Slow(time.Duration(ms) * time.Millisecond)
	})
	m.HandleFunc("POST /test/fail", func(w http.ResponseWriter, r *http.Request) {
		n, _ := strconv.Atoi(r.URL.Query().Get("n"))
		fake.FailNextPart(n)
	})
	m.HandleFunc("GET /test/parts", func(w http.ResponseWriter, r *http.Request) {
		n := 0
		for _, req := range fake.Requests() {
			if strings.HasPrefix(req, "PUT /private/") {
				n++
			}
		}
		_, _ = io.WriteString(w, strconv.Itoa(n))
	})
	// What stage one of the self-test leaves for stage two, across a reload.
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

	policy := files.Policy()
	var h http.Handler = m
	h = web.CSRF(h)
	h = web.SecureHeaders(web.SecurityOptions{
		Env: config.Development, ConnectSources: policy.Connect, ImageSources: policy.Image, MediaSources: policy.Media, LocalPreviews: true,
	})(h)
	srv := httptest.NewServer(h)
	defer srv.Close()
	fake.AllowOrigin(srv.URL)

	// The stand-in's certificate is its own, so the browser is told not to
	// mind; the only pages it loads are this test's.
	run := keeltest.StartBrowser(t, srv.URL+"/test", "--ignore-certificate-errors")
	body := run.AwaitReport(t, report, 150*time.Second)

	var results []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &results); err != nil {
		t.Fatalf("unreadable self-test report: %v\n%.1000s", err, body)
	}
	if len(results) < 45 {
		t.Errorf("only %d checks ran; the self-test stopped early", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("FAILED: %s  %s", r.Name, r.Detail)
		}
	}
	t.Logf("%d checks ran in %s", len(results), run.Name())

	// Nothing the visitor cancelled is left at the storage service.
	deadline := time.Now().Add(5 * time.Second)
	for fake.Uploads() > 0 && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if n := fake.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left at the storage service", n)
	}
}
