//go:build !keeldev

package authweb

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/freddiehdxd/keel/config"
)

func TestLooksPageDoesNotExistInProductionBuilds(t *testing.T) {
	m := mux{http.NewServeMux()}
	for _, env := range []config.Env{config.Development, config.Production} {
		MountLooks(m, env, Config{})
	}
	rec := httptest.NewRecorder()
	m.ServeHTTP(rec, httptest.NewRequest("GET", LooksPath, nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("%s returned %d in a production build", LooksPath, rec.Code)
	}
	r := httptest.NewRequest("GET", "/", nil)
	r.AddCookie(&http.Cookie{Name: lookCookie, Value: "b"})
	if DevLook(r, config.Development) != "" {
		t.Fatal("the look cookie is honoured in a production build")
	}
}
