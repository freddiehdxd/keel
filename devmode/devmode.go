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

// Check returns an error when a binary is started in a mode it was not built
// for. Every server calls it first thing at startup and exits on error.
//
//   - A binary built with dev-only code runs only with KEEL_ENV=development.
//   - A production build runs only as production (KEEL_ENV unset or
//     "production"). Started in another mode it would not gain any dev
//     feature, but it would run with that mode's weaker settings: no HSTS,
//     no host check, and Turnstile's always-pass test keys.
func Check(env config.Env) error {
	if Compiled && env != config.Development {
		return errors.New("this binary was built with dev-only code (build tag keeldev) and refuses to run unless KEEL_ENV=development; deploy a binary made by the build command instead")
	}
	if !Compiled && env != config.Production {
		return errors.New("this is a production build and refuses to run unless KEEL_ENV is production or unset; for development use the dev runner's run command")
	}
	return nil
}
