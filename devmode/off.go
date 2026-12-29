//go:build !keeldev

package devmode

import (
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/mail"
)

// Compiled reports whether this binary contains dev-only code. It is false
// here because the binary was built without the keeldev tag.
const Compiled = false

// Mount adds dev-only routes to r. In this build there are none, so it does
// nothing whatever env is.
func Mount(_ Router, _ config.Env, _ string) {}

// MountMail adds the captured-mail viewer to r. In this build it does not
// exist, so it does nothing.
func MountMail(_ Router, _ config.Env, _ *mail.Capture, _ string) {}
