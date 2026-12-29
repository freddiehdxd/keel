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
	cross := *goos != runtime.GOOS || *goarch != runtime.GOARCH

	r.say("generating templ code and CSS")
	if err := r.generate(ctx, true); err != nil {
		return err
	}
	if err := r.checkTempl(ctx); err != nil {
		return err
	}

	out := filepath.Join("bin", binaryName(r.site.Name, *goos, *goarch, cross))
	if err := os.MkdirAll(filepath.Join(r.dir, "bin"), 0o755); err != nil {
		return err
	}
	// The dev-only build tag is never passed here, and a tag smuggled in
	// through GOFLAGS is cleared, so a production binary cannot contain dev
	// code. KEEL_ENV is irrelevant at build time.
	env := append(os.Environ(),
		"CGO_ENABLED=0",
		"GOOS="+*goos,
		"GOARCH="+*goarch,
		"GOFLAGS=",
	)
	r.say("compiling %s for %s/%s", out, *goos, *goarch)
	if err := r.run(ctx, r.dir, env, "go", "build", "-trimpath", "-ldflags", "-s -w", "-o", out, r.site.ServerPkg); err != nil {
		return err
	}
	info, err := os.Stat(filepath.Join(r.dir, out))
	if err != nil {
		return err
	}
	r.say("built %s (%.1f MB)", out, float64(info.Size())/(1<<20))
	return nil
}

// devBinary returns the path for the nth development build. Each build gets a
// new file name because Windows cannot replace an executable that is running.
func (r *runner) devBinary(n int) string {
	return filepath.Join(r.dir, ".keel", "bin", exe(fmt.Sprintf("%s-dev-%d", r.site.Name, n), runtime.GOOS))
}
