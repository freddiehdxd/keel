//go:build !keeldev

package kitchensink

import (
	"io/fs"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/ui"
)

// mux adapts http.ServeMux to Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

// A production build has no kitchen sink, whatever the environment says, and
// does not carry the self-test script.
func TestProductionBuildHasNoKitchenSink(t *testing.T) {
	for _, env := range []config.Env{config.Production, config.Development, config.Test} {
		m := mux{http.NewServeMux()}
		Mount(m, env, func(*http.Request, string) ui.Page { return ui.Page{} })
		for _, path := range []string{Path, Path + "/selftest", Path + "/error?status=404"} {
			rec := httptest.NewRecorder()
			m.ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
			if rec.Code != http.StatusNotFound {
				t.Errorf("%s in %s: %d, want 404", path, env, rec.Code)
			}
		}
	}
	if _, err := fs.Stat(ui.Assets, "dev/selftest.js"); err == nil {
		t.Error("the self-test script is embedded in a production build")
	}
}
