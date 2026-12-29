//go:build !keeldev

package authweb

import "github.com/freddiehdxd/keel/config"

// MountLooks adds the development component preview. In this build it does
// not exist, so it does nothing.
func MountLooks(_ Router, _ config.Env, _ Config) {}
