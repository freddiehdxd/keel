package devkit

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// cmdBuild produces the production binary: generated code checked, minified
// CSS, assets embedded, no dev-only code. --os and --arch cross-compile, so a
// Linux binary can be built on Windows.
func (r *runner) cmdBuild(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("build", flag.ContinueOnError)
	fs.SetOutput(r.stderr)
	goos := fs.String("os", runtime.GOOS, "target operating system (for example linux)")
	goarch := fs.String("arch", runtime.GOARCH, "target architecture (for example amd64)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	_, err := r.build(ctx, *goos, *goarch)
	return err
}

// build returns the exact path to upload, including the platform suffix
// only when the target differs from this machine.
func (r *runner) build(ctx context.Context, goos, goarch string) (string, error) {
	cross := goos != runtime.GOOS || goarch != runtime.GOARCH
	r.say("generating templ code and CSS")
	if err := r.generate(ctx, true); err != nil {
		return "", err
	}
	if err := r.checkTempl(ctx); err != nil {
		return "", err
	}

	out := filepath.Join("bin", binaryName(r.site.Name, goos, goarch, cross))
	if err := os.MkdirAll(filepath.Join(r.dir, "bin"), 0o755); err != nil {
		return "", err
	}
	r.say("compiling %s for %s/%s", out, goos, goarch)
	if err := r.compileProduction(ctx, out, goos, goarch); err != nil {
		return "", err
	}
	path := filepath.Join(r.dir, out)
	info, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	r.say("built %s (%.1f MB)", out, float64(info.Size())/(1<<20))
	return path, nil
}

// compileProduction compiles the server without dev-only code.
//
// "-tags=" on the command line is what guarantees that: it overrides a
// -tags value from the GOFLAGS environment variable and from a GOFLAGS stored
// with "go env -w". Setting GOFLAGS to empty in the environment would not be
// enough, because Go then falls back to the stored value.
func (r *runner) compileProduction(ctx context.Context, out, goos, goarch string) error {
	env := append(os.Environ(), "CGO_ENABLED=0", "GOOS="+goos, "GOARCH="+goarch)
	return r.run(ctx, r.dir, env, "go", "build", "-tags=", "-trimpath", "-ldflags", "-s -w", "-o", out, r.site.ServerPkg)
}

// devBinary returns the path for the nth development build. Each build gets a
// new file name because Windows cannot replace an executable that is running.
func (r *runner) devBinary(n int) string {
	return filepath.Join(r.dir, ".keel", "bin", exe(fmt.Sprintf("%s-dev-%d", r.site.Name, n), runtime.GOOS))
}
