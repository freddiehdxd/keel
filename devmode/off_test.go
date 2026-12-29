//go:build !keeldev

package devmode

import (
	"net/http"
	"testing"

	"github.com/freddiehdxd/keel/config"
)

// fakeRouter records the routes Mount registers.
type fakeRouter struct{ patterns []string }

func (f *fakeRouter) Get(pattern string, _ http.HandlerFunc) {
	f.patterns = append(f.patterns, pattern)
}

// A production build must contain no dev-only behaviour at all, whatever the
// environment says.
func TestProductionBuildHasNoDevMode(t *testing.T) {
	if Compiled {
		t.Fatal("Compiled is true without the keeldev build tag")
	}
	for _, env := range []config.Env{config.Development, config.Test, config.Production} {
		if Enabled(env) {
			t.Errorf("Enabled(%s) is true in a production build", env)
		}
		// A production build runs as production and as nothing else. Started
		// in another mode it would run with that mode's weaker settings (no
		// HSTS, no host check, test keys) but without being a dev build.
		if err := Check(env); (err != nil) != (env != config.Production) {
			t.Errorf("Check(%s) = %v in a production build", env, err)
		}
		r := &fakeRouter{}
		Mount(r, env, "reload")
		if len(r.patterns) != 0 {
			t.Errorf("Mount registered %v in a production build (env %s)", r.patterns, env)
		}
		MountMail(r, env, nil, "")
		if len(r.patterns) != 0 {
			t.Errorf("MountMail registered %v in a production build (env %s)", r.patterns, env)
		}
	}
}
