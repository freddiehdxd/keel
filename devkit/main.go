// Package devkit is the library behind every site's cmd/dev: the dev tasks
// (run with live reload, build, test, migrate, seed, generate, doctor) written
// in Go so they work the same on Windows and Linux with no shell scripts, no
// Makefile and no Node.
//
// A site's cmd/dev/main.go is a few lines:
//
//	func main() { devkit.Main(devkit.Site{Name: "mysite"}) }
//
// devkit uses the standard library only. It runs three outside tools: the go
// command, the templ generator (at the version in the site's go.mod) and the
// Tailwind standalone CLI (at TailwindVersion, checksum-verified).
package devkit

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
)

// Site describes a site to the dev runner. Only Name is required.
type Site struct {
	// Name is the name of the built binary, without extension.
	Name string
	// ServerPkg is the server's main package. Default "./cmd/server".
	ServerPkg string
	// CSSInput is the Tailwind entry file. Default "assets/css/site.css".
	CSSInput string
	// CSSOutput is the built stylesheet, inside the folder the site embeds.
	// Default "assets/static/css/site.css".
	CSSOutput string
}

// withDefaults fills in unset fields.
func (s Site) withDefaults() Site {
	if s.ServerPkg == "" {
		s.ServerPkg = "./cmd/server"
	}
	if s.CSSInput == "" {
		s.CSSInput = "assets/css/site.css"
	}
	if s.CSSOutput == "" {
		s.CSSOutput = "assets/static/css/site.css"
	}
	return s
}

// runner carries what every command needs.
type runner struct {
	site   Site
	dir    string // the site's root folder
	stdout io.Writer
	stderr io.Writer
}

const siteUsage = `Usage: go run ./cmd/dev <command>

Commands:
  features   List the optional features this site uses
  add        Add features, for example add admin,uploads [--dry-run]
  remove     Remove features, for example remove payments [--dry-run]
  run        Start the site with live reload
  build      Build one production binary into bin/  (--os, --arch to cross-compile)
  test       Run go vet and the tests (extra arguments go to "go test")
  migrate    Apply database migrations
  seed       Load development data
  check-storage  Try the configured file storage, and its CORS rule, end to end
  generate   Regenerate templ code and CSS
  doctor     Check that this machine is ready and say how to fix what is not
  vuln       Check the code and its dependencies for known vulnerabilities
  deploy     Build for the server, upload, back up the database, migrate and restart  (--skip-backup)
  deploy-files    Write this site's Nginx and systemd files into deploy/out/
  cloudflare-ips  Refresh the list of Cloudflare's address ranges for Nginx
`

// Main runs the dev command named on the command line for a site and exits.
// Call it from the site's cmd/dev, started in the site's root folder.
func Main(site Site) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := mainSite(ctx, site, os.Args[1:])
	stop()
	os.Exit(code)
}

// mainSite is Main without the process exit.
func mainSite(ctx context.Context, site Site, args []string) int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "keel:", err)
		return 1
	}
	r := &runner{site: site.withDefaults(), dir: dir, stdout: os.Stdout, stderr: os.Stderr}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(r.stdout, siteUsage)
		return 0
	}
	if site.Name == "" {
		return r.fail(errors.New("devkit.Site.Name is not set in cmd/dev"))
	}
	if _, err := os.Stat(filepath.Join(dir, "go.mod")); err != nil {
		return r.fail(errors.New("run this from the site's root folder (the one with go.mod)"))
	}
	switch args[0] {
	case "features", "add", "remove":
		err = r.cmdFeatures(ctx, args[0], args[1:])
	case "run":
		err = r.cmdRun(ctx)
	case "build":
		err = r.cmdBuild(ctx, args[1:])
	case "test":
		err = r.cmdTest(ctx, args[1:])
	case "migrate":
		err = r.serverCommand(ctx, "migrate")
	case "seed":
		err = r.serverCommand(ctx, "seed")
	case "check-storage":
		// For sites that use Keel's storage package: the site's server
		// binary does the check, with the settings from .env.
		err = r.serverCommand(ctx, "check-storage")
	case "generate":
		err = r.generate(ctx, false)
	case "doctor":
		err = r.cmdDoctor(ctx)
	case "vuln":
		err = r.cmdVuln(ctx)
	case "deploy":
		err = r.cmdDeploy(ctx, args[1:])
	case "deploy-files":
		err = r.cmdDeployFiles(ctx)
	case "cloudflare-ips":
		err = r.cmdCloudflareIPs(ctx)
	default:
		fmt.Fprintf(r.stderr, "keel: unknown command %q\n\n%s", args[0], siteUsage)
		return 2
	}
	if err != nil {
		return r.fail(err)
	}
	return 0
}

// fail prints an error and returns the exit code for it.
func (r *runner) fail(err error) int {
	if ctxDone(err) {
		return 130
	}
	fmt.Fprintln(r.stderr, "keel:", err)
	return 1
}

// ctxDone reports whether err is only "the user pressed Ctrl+C".
func ctxDone(err error) bool { return errors.Is(err, context.Canceled) }

// say prints a progress line.
func (r *runner) say(format string, args ...any) {
	fmt.Fprintf(r.stdout, "keel: "+format+"\n", args...)
}

// exe adds the platform's executable extension.
func exe(name, goos string) string {
	if goos == "windows" {
		return name + ".exe"
	}
	return name
}

// binaryName returns the file name of a built binary. Cross-compiled binaries
// carry their platform so they cannot be mistaken for a local build.
func binaryName(name, goos, goarch string, cross bool) string {
	if cross {
		name += "-" + goos + "-" + goarch
	}
	return exe(name, goos)
}

// run executes a command in dir with the given environment, passing its
// output through.
func (r *runner) run(ctx context.Context, dir string, env []string, name string, args ...string) error {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("%s %s: %w", name, strings.Join(args, " "), err)
	}
	return nil
}

// keelDir returns where Keel is on disk for this site, and whether that
// folder is a working copy (a workspace or replace target) as opposed to the
// read-only module cache.
func (r *runner) keelDir(ctx context.Context) (dir string, writable bool, err error) {
	dir, err = ModuleDir(ctx, r.dir, KeelModule)
	if err != nil {
		return "", false, err
	}
	out, err := exec.CommandContext(ctx, "go", "env", "GOMODCACHE").Output()
	if err != nil {
		return "", false, fmt.Errorf("go env GOMODCACHE: %w", err)
	}
	cache := strings.TrimSpace(string(out))
	return dir, cache == "" || !insideDir(dir, cache), nil
}

// generate regenerates templ code and rebuilds the stylesheet. When Keel is a
// working copy its templ code is regenerated too, so editing a Keel component
// while working on a site just works.
func (r *runner) generate(ctx context.Context, minify bool) error {
	keel, writable, err := r.keelDir(ctx)
	if err != nil {
		return err
	}
	if err := r.generateTempl(ctx, keel, writable); err != nil {
		return err
	}
	return r.css(ctx, keel, minify)
}

// css writes .keel/keel.css and runs Tailwind.
func (r *runner) css(ctx context.Context, keel string, minify bool) error {
	if err := WriteKeelCSS(r.dir, keel); err != nil {
		return err
	}
	return BuildCSS(ctx, r.dir, r.site.CSSInput, r.site.CSSOutput, minify)
}

// sameOrInside reports whether p is dir or inside it.
func sameOrInside(p, dir string) bool {
	a, errA := filepath.Abs(p)
	b, errB := filepath.Abs(dir)
	if errA != nil || errB != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		a, b = strings.ToLower(a), strings.ToLower(b)
	}
	return a == b || insideDir(a, b)
}

// checkTempl fails when generated code in the site or in Keel was produced by
// a templ version other than the runtime version in go.mod.
func (r *runner) checkTempl(ctx context.Context) error {
	version, err := ModuleVersion(ctx, r.dir, TemplModule)
	if err != nil {
		return err
	}
	if err := CheckTemplVersions(r.dir, version); err != nil {
		return err
	}
	keel, _, err := r.keelDir(ctx)
	if err != nil {
		return err
	}
	if sameOrInside(keel, r.dir) {
		return nil
	}
	if err := CheckTemplVersions(keel, version); err != nil {
		return fmt.Errorf("Keel: %w", err)
	}
	return nil
}

// siteEnv returns the environment for a child process: the real environment,
// .env, then the forced values.
func (r *runner) siteEnv(forced map[string]string) ([]string, error) {
	dotenv, err := loadEnvFile(r.dir)
	if err != nil {
		return nil, err
	}
	return childEnv(dotenv, forced), nil
}

// serverCommand runs one of the server's own subcommands (migrate, seed,
// check) in development mode.
func (r *runner) serverCommand(ctx context.Context, sub string) error {
	env, err := r.siteEnv(map[string]string{"KEEL_ENV": "development"})
	if err != nil {
		return err
	}
	return r.run(ctx, r.dir, env, "go", "run", "-tags", "keeldev", r.site.ServerPkg, sub)
}

// cmdTest runs go vet and the tests, in the production configuration and
// again with the dev-only code compiled in. Tests that need real services
// fail, instead of skipping, when the services are not configured.
func (r *runner) cmdTest(ctx context.Context, extra []string) error {
	if err := r.checkTempl(ctx); err != nil {
		return err
	}
	env, err := r.siteEnv(testEnv())
	if err != nil {
		return err
	}
	return r.vetAndTest(ctx, r.dir, env, extra)
}

// testEnv is the environment the test command forces. Tests that need real
// services fail, instead of skipping, when one is not configured: both
// Postgres and Redis are required unless KEEL_TEST_REQUIRE already says
// otherwise (a CI job without Redis sets it to "postgres").
func testEnv() map[string]string {
	env := map[string]string{"KEEL_ENV": "test"}
	if _, set := os.LookupEnv("KEEL_TEST_REQUIRE"); !set {
		env["KEEL_TEST_REQUIRE"] = "postgres,redis"
	}
	return env
}

// vetAndTest runs vet and test with and without the keeldev tag.
func (r *runner) vetAndTest(ctx context.Context, dir string, env, extra []string) error {
	for _, tags := range [][]string{nil, {"-tags", "keeldev"}} {
		label := "production build"
		if tags != nil {
			label = "dev build"
		}
		r.say("go vet (%s)", label)
		if err := r.run(ctx, dir, env, "go", append(append([]string{"vet"}, tags...), "./...")...); err != nil {
			return err
		}
		r.say("go test (%s)", label)
		args := append([]string{"test"}, tags...)
		args = append(args, extra...)
		if !hasPackageArg(extra) {
			args = append(args, "./...")
		}
		if err := r.run(ctx, dir, env, "go", args...); err != nil {
			return err
		}
	}
	return nil
}

// GovulncheckVersion is the govulncheck release the vuln command runs. Like
// the templ generator it is run with "go run module@version", so it is a tool
// and not an entry in any go.mod.
const GovulncheckVersion = "v1.11.0"

// cmdVuln runs govulncheck over the module in the current folder. It reports
// known vulnerabilities in code the module actually calls, in its
// dependencies and in the Go standard library.
func (r *runner) cmdVuln(ctx context.Context) error {
	r.say("govulncheck %s", GovulncheckVersion)
	return r.run(ctx, r.dir, os.Environ(), "go", "run", "golang.org/x/vuln/cmd/govulncheck@"+GovulncheckVersion, "./...")
}

// hasPackageArg reports whether the extra test arguments already name
// packages, in which case "./..." is not added.
func hasPackageArg(extra []string) bool {
	for _, a := range extra {
		if strings.HasPrefix(a, "./") || strings.HasPrefix(a, "../") || a == "." {
			return true
		}
	}
	return false
}

var libraryUsage = `Usage: go run ./cmd/dev <command>

Commands:
  generate   Regenerate Keel's templ code
  test       Run go vet and Keel's tests (extra arguments go to "go test")
  vuln       Check the code and its dependencies for known vulnerabilities
  starter    Export example/ as a standalone site: starter [--version vX.Y.Z] <folder> (defaults to ` + starterVersion + `).
             starter --blank [--with piece,piece] <folder> leaves the demo site out: the core, one page,
             and the pieces asked for (` + strings.Join(starterPieces, ", ") + `, or all)
`

// LibraryMain is the dev runner for the Keel repository itself, which has no
// server to run: it offers generate and test. Call it from Keel's cmd/dev,
// started in the repository root.
func LibraryMain() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	code := mainLibrary(ctx, os.Args[1:])
	stop()
	os.Exit(code)
}

// mainLibrary is LibraryMain without the process exit.
func mainLibrary(ctx context.Context, args []string) int {
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintln(os.Stderr, "keel:", err)
		return 1
	}
	r := &runner{dir: dir, stdout: os.Stdout, stderr: os.Stderr}
	if len(args) == 0 || args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprint(r.stdout, libraryUsage)
		return 0
	}
	switch args[0] {
	case "generate":
		err = Generate(ctx, dir)
		if err == nil {
			err = updateBlankSnapshot(dir)
		}
	case "test":
		err = r.libraryTest(ctx, args[1:])
	case "vuln":
		err = r.cmdVuln(ctx)
	case "starter":
		err = r.cmdStarter(ctx, args[1:])
	default:
		fmt.Fprintf(r.stderr, "keel: unknown command %q\n\n%s", args[0], libraryUsage)
		return 2
	}
	if err != nil {
		return r.fail(err)
	}
	return 0
}

// libraryTest checks Keel's generated code and runs Keel's vet and tests.
// Settings come from .env in the repository root, then from example/.env for
// anything the first does not set, so one file is enough.
func (r *runner) libraryTest(ctx context.Context, extra []string) error {
	version, err := ModuleVersion(ctx, r.dir, TemplModule)
	if err != nil {
		return err
	}
	if err := CheckTemplVersions(r.dir, version); err != nil {
		return err
	}
	dotenv, err := loadEnvFile(r.dir)
	if err != nil {
		return err
	}
	fallback, err := loadEnvFile(filepath.Join(r.dir, "example"))
	if err != nil {
		return err
	}
	for k, v := range fallback {
		if _, ok := dotenv[k]; !ok {
			dotenv[k] = v
		}
	}
	env := childEnv(dotenv, testEnv())
	return r.vetAndTest(ctx, r.dir, env, extra)
}
