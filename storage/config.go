package storage

import (
	"github.com/freddiehdxd/keel/config"
)

// The values STORAGE_DRIVER may have.
const (
	// DriverR2 keeps files in Cloudflare R2.
	DriverR2 = "r2"
	// DriverDisk keeps files in a folder. Development builds only.
	DriverDisk = "disk"
)

// Config is the storage settings a site reads from its environment.
type Config struct {
	// Driver is DriverR2 or DriverDisk.
	Driver string
	// R2 holds the R2 settings when Driver is DriverR2.
	R2 R2Config
	// Dir is the disk driver's folder.
	Dir string
}

// LoadConfig reads the storage settings:
//
//   - STORAGE_DRIVER: "r2" or "disk". The default is "disk" where the disk
//     driver is allowed and "r2" everywhere else.
//   - R2_ENDPOINT, R2_ACCESS_KEY_ID, R2_SECRET_ACCESS_KEY, R2_BUCKET:
//     required for R2.
//   - R2_PUBLIC_BUCKET and R2_PUBLIC_URL: optional, set together.
//   - STORAGE_DIR: the disk driver's folder, ".keel/storage" by default.
//
// allowDisk says whether the disk driver may be chosen. Pass
// devmode.Enabled(env): the disk driver serves files through the site
// itself and is for a developer's machine, so a production build reports
// STORAGE_DRIVER=disk as a problem instead of starting with it.
func LoadConfig(l *config.Loader, allowDisk bool) Config {
	def := DriverR2
	if allowDisk {
		def = DriverDisk
	}
	c := Config{Driver: l.String("STORAGE_DRIVER", config.Default(def))}
	switch c.Driver {
	case DriverR2:
		c.R2 = R2Config{
			Endpoint:        l.String("R2_ENDPOINT"),
			AccessKeyID:     l.String("R2_ACCESS_KEY_ID"),
			SecretAccessKey: l.Secret("R2_SECRET_ACCESS_KEY"),
			Bucket:          l.String("R2_BUCKET"),
			PublicBucket:    l.String("R2_PUBLIC_BUCKET", config.Optional()),
			PublicURL:       l.String("R2_PUBLIC_URL", config.Optional()),
		}
		if c.R2.Endpoint != "" && c.R2.AccessKeyID != "" && c.R2.SecretAccessKey != "" && c.R2.Bucket != "" {
			if _, err := NewR2(c.R2); err != nil {
				l.Problem(err.Error())
			}
		}
	case DriverDisk:
		if !allowDisk {
			l.Problem("STORAGE_DRIVER=disk is only for development builds; use r2")
		}
		c.Dir = l.String("STORAGE_DIR", config.Default(".keel/storage"))
	default:
		l.Problem("STORAGE_DRIVER must be r2 or disk")
	}
	return c
}

// Open returns the driver the settings ask for. It does not contact R2.
func Open(c Config) (Driver, error) {
	if c.Driver == DriverDisk {
		return NewDisk(c.Dir, DiskPath)
	}
	return NewR2(c.R2)
}
