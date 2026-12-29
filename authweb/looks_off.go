//go:build !keeldev

package authweb

import (
	"net/http"

	"github.com/freddiehdxd/keel/config"
)

// DevLook returns the look a developer chose on the looks page. In this
// build there is no looks page, so it is always "", the default look.
func DevLook(_ *http.Request, _ config.Env) string { return "" }

// MountLooks adds the development page for comparing looks. In this build it
// does not exist, so it does nothing.
func MountLooks(_ Router, _ config.Env, _ Config) {}
