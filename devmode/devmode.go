// Package devmode is the single gate for everything that must exist only on a
// developer's machine, such as live reload and, in later phases, the captured
// mail viewer.
//
// There are two independent locks, and both must be open:
//
//  1. Dev-only code is compiled only with the Go build tag "keeldev". The dev
//     runner's "run" command passes the tag; its "build" command never does.
//     A production binary does not contain the code at all.
//  2. A binary that was built with the tag refuses to start unless
//     KEEL_ENV=development (see Check).
//
// So a production server cannot have dev routes by accident: the code is
// absent, and a dev binary copied to a server will not start.
package devmode

import (
	"errors"
	"net/http"

	"github.com/freddiehdxd/keel/config"
)

// ReloadPath is the live-reload event stream's URL in development.
const ReloadPath = "/dev/reload"

// MailPath is where captured mail is shown in development.
const MailPath = "/dev/mail"

// Router is the part of a router Mount needs. chi.Router satisfies it.
type Router interface {
	Get(pattern string, h http.HandlerFunc)
}

// Enabled reports whether dev-only features are on: the binary was built
// with the keeldev tag and KEEL_ENV is development.
func Enabled(env config.Env) bool {
	return Compiled && env == config.Development
}

// Check returns an error when a binary built with dev-only code is started
// in any environment other than development. Every server calls it first
// thing at startup and exits on error. In a production build it always
// returns nil.
func Check(env config.Env) error {
	if Compiled && env != config.Development {
		return errors.New("this binary was built with dev-only code (build tag keeldev) and refuses to run unless KEEL_ENV=development; deploy a binary made by the build command instead")
	}
	return nil
}
