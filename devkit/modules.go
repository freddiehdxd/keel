package devkit

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"strings"
)

// KeelModule is Keel's module path.
const KeelModule = "github.com/freddiehdxd/keel"

// goListModule runs "go list -m" for modulePath in dir and returns one field.
func goListModule(ctx context.Context, dir, field, modulePath string) (string, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{."+field+"}}", modulePath)
	cmd.Dir = dir
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("go list -m %s in %s: %w: %s", modulePath, dir, err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(string(out)), nil
}

// ModuleDir returns the directory Go builds modulePath from when building in
// dir. It gives the right answer whether the module comes from the module
// cache, a replace line or a Go workspace.
func ModuleDir(ctx context.Context, dir, modulePath string) (string, error) {
	got, err := goListModule(ctx, dir, "Dir", modulePath)
	if err != nil {
		return "", err
	}
	if got == "" {
		return "", fmt.Errorf("%s is not downloaded yet; run \"go mod download\" in %s", modulePath, dir)
	}
	return got, nil
}

// ModuleVersion returns the version of modulePath in dir's build list, for
// example "v0.3.1118". go.mod is the only place that version is written.
func ModuleVersion(ctx context.Context, dir, modulePath string) (string, error) {
	got, err := goListModule(ctx, dir, "Version", modulePath)
	if err != nil {
		return "", err
	}
	if got == "" {
		return "", fmt.Errorf("%s has no version in %s's build list", modulePath, dir)
	}
	return got, nil
}
