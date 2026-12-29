package devkit

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/freddiehdxd/keel/config"
)

// loadEnvFile reads <dir>/.env. A missing file is not an error: it yields an
// empty map.
func loadEnvFile(dir string) (map[string]string, error) {
	f, err := os.Open(filepath.Join(dir, ".env"))
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	values, err := config.ParseDotEnv(f)
	if err != nil {
		return nil, fmt.Errorf(".env: %w", err)
	}
	return values, nil
}

// childEnv builds the environment for a process the runner starts: the real
// environment, then .env values for names the real environment does not set,
// then forced values, which always win.
func childEnv(dotenv, forced map[string]string) []string {
	env := os.Environ()
	appendSorted := func(m map[string]string, onlyIfUnset bool) {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if onlyIfUnset {
				if _, set := os.LookupEnv(k); set {
					continue
				}
			}
			env = append(env, k+"="+m[k])
		}
	}
	appendSorted(dotenv, true)
	appendSorted(forced, false)
	return env
}
