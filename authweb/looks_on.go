//go:build keeldev

package authweb

import (
	"net/http"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/ui"
)

// MountLooks adds the development page that shows every component and the
// real log-in form with the current theme, at LooksPath. It mounts nothing
// outside development.
func MountLooks(r Router, env config.Env, c Config) {
	if !devmode.Enabled(env) {
		return
	}
	h := &handler{Config: c}
	if h.Home == "" {
		h.Home = "/"
	}
	r.Method(http.MethodGet, LooksPath, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		sample := formView{Email: "ana@example.com", Google: true}
		h.write(w, req, http.StatusOK, ui.T(req.Context(), "auth.looks.title"), looksScreen(sample), true)
	}))
}
