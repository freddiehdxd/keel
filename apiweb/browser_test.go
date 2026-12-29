package apiweb

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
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

// The copy button lives in JavaScript, so it is tested where it runs: an
// installed Chrome or Edge loads the page that shows a new token, from a
// server with the real security headers, and the page's self-test posts
// what it found back here.
func TestCopyButtonInARealBrowser(t *testing.T) {
	keeltest.Browser(t) // skip, or fail when a browser is required, before any setup

	tokens, err := os.ReadFile(filepath.Join("..", "ui", "css", "keel.css"))
	if err != nil {
		t.Fatal(err)
	}
	selftest, err := os.ReadFile(filepath.Join("testdata", "selftest.js"))
	if err != nil {
		t.Fatal(err)
	}
	// The site's stylesheet hides what carries the hidden attribute, as
	// Tailwind's base styles do.
	css := string(tokens) + "\n[hidden]{display:none!important}\n"
	assets, err := web.NewAssets(ui.Assets, Assets, fstest.MapFS{
		"css/site.css":     &fstest.MapFile{Data: []byte(css)},
		"test/selftest.js": &fstest.MapFile{Data: selftest},
	})
	if err != nil {
		t.Fatal(err)
	}
	const token = "kpat_0123456789abcdefghijklmnopqrstuvwxyzABCDEFG"

	report := make(chan []byte, 1)
	m := http.NewServeMux()
	m.Handle(web.StaticPrefix, assets.Handler())
	m.HandleFunc("GET /test", func(w http.ResponseWriter, r *http.Request) {
		v := view{Path: DefaultPath, New: token, NewName: "Backup script", Script: assets.Path(ScriptName), Expires: expiryDefault}
		body := templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
			// The page under test, then the self-test, which finds the
			// token it expects in an attribute split in two so that the
			// token itself is in the page once.
			if _, err := io.WriteString(w, `<div id="expect" data-a="`+token[:20]+`" data-b="`+token[20:]+`"></div>`); err != nil {
				return err
			}
			if err := screen(v).Render(ctx, w); err != nil {
				return err
			}
			_, err := io.WriteString(w, `<script src="`+assets.Path("test/selftest.js")+`" defer nonce="`+web.Nonce(ctx)+`"></script>`)
			return err
		})
		page := ui.Page{Meta: seo.Meta{Title: "Copy button self-test"}, Assets: assets}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_ = ui.Base(page).Render(templ.WithChildren(r.Context(), body), w)
	})
	m.HandleFunc("POST /test/report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		select {
		case report <- body:
		default:
		}
	})
	srv := httptest.NewServer(web.SecureHeaders(web.SecurityOptions{Env: config.Development})(web.CSRF(m)))
	defer srv.Close()

	run := keeltest.StartBrowser(t, srv.URL+"/test")
	body := run.AwaitReport(t, report, 60*time.Second)

	var results []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &results); err != nil {
		t.Fatalf("unreadable self-test report: %v\n%.1000s", err, body)
	}
	if len(results) < 14 {
		t.Errorf("only %d checks ran; the self-test stopped early", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("FAILED: %s  %s", r.Name, r.Detail)
		}
	}
	names := make([]string, len(results))
	for i, r := range results {
		names[i] = r.Name
	}
	t.Logf("%d checks ran in %s: %s", len(results), run.Name(), strings.Join(names, "; "))
}
