//go:build keeldev

package devmode

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// Same-origin frames share the browser's HTTP/1.1 connection pool just
// like tabs. Eight pages would exhaust it with a stream on each page.
func TestSharedLiveReload(t *testing.T) {
	assets, err := web.NewAssets(ui.Assets)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "reload")
	report := make(chan []byte, 1)
	mux := http.NewServeMux()
	mux.Handle(web.StaticPrefix, assets.Handler())
	mux.HandleFunc(ReloadPath, reloadStream(file))
	mux.HandleFunc("POST /change", func(w http.ResponseWriter, r *http.Request) {
		if err := os.WriteFile(file, []byte("changed"), 0o600); err != nil {
			t.Error(err)
		}
	})
	mux.HandleFunc("POST /report", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(io.LimitReader(r.Body, 1024))
		report <- body
	})
	mux.HandleFunc("GET /page", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><script>
			window.EventSource = class extends EventSource {
				constructor(url) {
					super(url);
					parent.streams++;
					this.addEventListener("hello", () => parent.connected());
				}
			};
		</script><script src="/static/dev/reload.js" defer></script>`)
	})
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `<!doctype html><body><script>
			window.streams = 0;
			function nextConnection() {
				return new Promise(resolve => window.connected = resolve);
			}
			function loaded(frame) {
				return new Promise(resolve => frame.onload = resolve);
			}
			async function run() {
				const first = nextConnection();
				const frames = [];
				for (let i = 0; i < 8; i++) {
					const frame = document.createElement("iframe");
					frame.src = "/page";
					const ready = loaded(frame);
					document.body.append(frame);
					await ready;
					frames.push(frame);
					if (i === 0) await first;
					if (streams > 1) return "multiple streams before handoff";
				}
				const second = nextConnection();
				frames.shift().remove();
				await second;
				if (streams !== 2) return "expected one replacement stream";
				const refreshed = Promise.all(frames.map(loaded));
				await fetch("/change", {method: "POST"});
				await refreshed;
				return "ok";
			}
			run().catch(String).then(body => fetch("/report", {method: "POST", body}));
		</script>`)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close) // Stop the browser and its open stream first.
	browser := keeltest.StartBrowser(t, srv.URL)
	if got := string(browser.AwaitReport(t, report, 20*time.Second)); got != "ok" {
		t.Fatal(got)
	}
}
