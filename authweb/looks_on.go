//go:build keeldev

package authweb

import (
	"net/http"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/ui"
)

// DevLook returns the look a developer chose on the looks page, for the
// site's page settings: ui.Page{Look: authweb.DevLook(r, env)}. Outside
// development it is always "", the default look.
func DevLook(r *http.Request, env config.Env) string {
	if !devmode.Enabled(env) {
		return ""
	}
	return lookFromCookie(r)
}

// MountLooks adds the development page for comparing the two looks: LooksPath
// shows every component and the real log-in form, and LooksPath/use?look=a|b
// switches the whole site between looks for this browser. It mounts nothing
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
		h.write(w, req, http.StatusOK, ui.T(req.Context(), "auth.looks.title"), looksScreen(lookFromCookie(req), sample), true)
	}))
	r.Method(http.MethodGet, LooksPath+"/use", http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		value := "a"
		if req.URL.Query().Get("look") == "b" {
			value = "b"
		}
		http.SetCookie(w, &http.Cookie{Name: lookCookie, Value: value, Path: "/", MaxAge: 30 * 24 * 60 * 60, HttpOnly: true, SameSite: http.SameSiteLaxMode})
		redirect(w, req, LooksPath)
	}))
}
