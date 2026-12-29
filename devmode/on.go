//go:build keeldev

package devmode

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/web"
)

// Compiled reports whether this binary contains dev-only code. It is true
// here because the binary was built with the keeldev tag.
const Compiled = true

// startID identifies this run of the process. A browser that reconnects and
// sees a different ID knows the server restarted and reloads the page.
var startID = func() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}()

// Mount adds dev-only routes to r when env is development: the live-reload
// event stream at ReloadPath. reloadFile is a file the dev runner rewrites
// whenever the browser should reload without a server restart (for example
// after a CSS rebuild).
func Mount(r Router, env config.Env, reloadFile string) {
	if !Enabled(env) {
		return
	}
	r.Get(ReloadPath, reloadStream(reloadFile))
}

// reloadStream is a server-sent events endpoint. It sends "hello" with the
// process start ID on connect, then "reload" each time reloadFile changes.
func reloadStream(reloadFile string) http.HandlerFunc {
	read := func() string {
		b, _ := os.ReadFile(reloadFile)
		return string(b)
	}
	return func(w http.ResponseWriter, r *http.Request) {
		rc := http.NewResponseController(w)
		// The stream stays open, so the server's write timeout must not apply.
		_ = rc.SetWriteDeadline(time.Time{})
		h := w.Header()
		h.Set("Content-Type", "text/event-stream")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Accel-Buffering", "no")

		// Snapshot before advertising readiness. A change during the first
		// flush must still be visible to the next poll.
		last := read()
		fmt.Fprintf(w, "event: hello\ndata: %s\n\n", startID)
		if err := rc.Flush(); err != nil {
			return
		}

		poll := time.NewTicker(150 * time.Millisecond)
		defer poll.Stop()
		heartbeat := time.NewTicker(15 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-r.Context().Done():
				return
			case <-web.ShuttingDown(r.Context()):
				// The server is stopping; end the stream so shutdown does
				// not wait for it. The browser reconnects to the new server.
				return
			case <-heartbeat.C:
				fmt.Fprint(w, ": keep-alive\n\n")
			case <-poll.C:
				cur := read()
				if cur == last {
					continue
				}
				last = cur
				fmt.Fprint(w, "event: reload\ndata: changed\n\n")
			}
			if err := rc.Flush(); err != nil {
				return
			}
		}
	}
}
