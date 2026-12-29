package devkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// deployConfig is where and what a site deploys. It comes from
// deploy/deploy.env in the site's folder; the real environment wins.
type deployConfig struct {
	// Host is the SSH target: user@server.
	Host string
	// SSHPort is the server's SSH port.
	SSHPort int
	// Site is the site's short name on the server. It names the Linux
	// user, the folder under /srv, the systemd units and the Nginx file.
	Site string
	// Domain is the site's public host name, for the Nginx file.
	Domain string
	// Port is the port the site listens on, on 127.0.0.1, on that server.
	Port int
	// Arch is the server's processor: amd64 or arm64.
	Arch string
}

// Everything that is put into a command run on the server is checked
// against one of these first, so no value can carry a second command.
var (
	deploySite   = regexp.MustCompile(`^[a-z][a-z0-9-]{1,30}$`)
	deployHost   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*@[A-Za-z0-9][A-Za-z0-9.-]*$`)
	deployDomain = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)+$`)
	deployStamp  = regexp.MustCompile(`^[0-9]{8}-[0-9]{6}$`)
)

// loadDeployConfig reads and checks the deploy settings.
func loadDeployConfig(dir string, getenv func(string) string) (deployConfig, error) {
	values := map[string]string{}
	if f, err := os.Open(filepath.Join(dir, "deploy", "deploy.env")); err == nil {
		parsed, perr := config.ParseDotEnv(f)
		f.Close()
		if perr != nil {
			return deployConfig{}, fmt.Errorf("deploy/deploy.env: %w", perr)
		}
		values = parsed
	}
	get := func(key, def string) string {
		if v := getenv(key); v != "" {
			return v
		}
		if v := values[key]; v != "" {
			return v
		}
		return def
	}
	c := deployConfig{Host: get("DEPLOY_HOST", ""), Site: get("DEPLOY_SITE", ""), Domain: get("DEPLOY_DOMAIN", ""), Arch: get("DEPLOY_ARCH", "amd64")}
	var problems []string
	if !deployHost.MatchString(c.Host) {
		problems = append(problems, "DEPLOY_HOST must be user@server, for example deploy@server.example.com")
	}
	if !deploySite.MatchString(c.Site) {
		problems = append(problems, "DEPLOY_SITE must be a short lower-case name, for example mysite")
	}
	if !deployDomain.MatchString(c.Domain) {
		problems = append(problems, "DEPLOY_DOMAIN must be the site's host name, for example example.com")
	}
	if c.Arch != "amd64" && c.Arch != "arm64" {
		problems = append(problems, "DEPLOY_ARCH must be amd64 or arm64")
	}
	var err error
	if c.Port, err = strconv.Atoi(get("DEPLOY_PORT", "")); err != nil || c.Port < 1024 || c.Port > 65535 {
		problems = append(problems, "DEPLOY_PORT must be the site's port on the server, between 1024 and 65535")
	}
	if c.SSHPort, err = strconv.Atoi(get("DEPLOY_SSH_PORT", "22")); err != nil || c.SSHPort < 1 || c.SSHPort > 65535 {
		problems = append(problems, "DEPLOY_SSH_PORT must be a port number")
	}
	if len(problems) > 0 {
		return c, errors.New("the deploy settings are not complete (copy deploy/deploy.env.example to deploy/deploy.env and fill it in):\n  " + strings.Join(problems, "\n  "))
	}
	return c, nil
}

// commander runs a program on this machine. Tests replace it.
type commander func(ctx context.Context, name string, args ...string) error

// remote builds the commands a deploy runs on the server. Every value in
// them has passed the checks above.
type remote struct {
	c     deployConfig
	stamp string
}

func (m remote) base() string    { return "/srv/" + m.c.Site }
func (m remote) release() string { return m.base() + "/releases/" + m.stamp }

// The deploy login owns /srv/<site>/releases and the "current" link, so
// putting a release in place needs no root. Root is needed for two things
// only, both listed in deploy/sudoers: running the new binary as the site's
// own user with the site's settings (for the backup and the migration), and
// restarting the service.

// prepare makes the release's folder.
func (m remote) prepare() string { return "mkdir -p " + m.release() }

// finish makes the uploaded binary runnable.
func (m remote) finish() string { return "chmod 0755 " + m.release() + "/server" }

// asSite runs the new binary with the site's settings and user, the way the
// service itself runs it, and waits for it.
func (m remote) asSite(command string) string {
	return "sudo systemd-run --quiet --wait --collect --pipe" +
		" -p User=" + m.c.Site + " -p Group=" + m.c.Site +
		" -p EnvironmentFile=/etc/" + m.c.Site + "/env -p Environment=KEEL_ENV=production " +
		m.release() + "/server " + command
}

// current prints the release the site runs now, or nothing.
func (m remote) current() string {
	return "readlink " + m.base() + "/current 2>/dev/null || true"
}

// switchTo points "current" at a release in one step, so there is never a
// moment with no current release.
func (m remote) switchTo(release string) string {
	return "ln -sfn " + release + " " + m.base() + "/current.new && mv -T " + m.base() + "/current.new " + m.base() + "/current"
}

// restart restarts the service. The socket unit is left alone: systemd
// holds the port while the new binary starts, so nobody is refused.
func (m remote) restart() string { return "sudo systemctl restart " + m.c.Site + ".service" }

// ready waits up to 30 seconds for the site to say it is ready. Exit
// status 3 means curl, which does the asking, is not installed.
func (m remote) ready() string {
	url := "http://127.0.0.1:" + strconv.Itoa(m.c.Port) + "/readyz"
	return "command -v curl >/dev/null || exit 3; for i in $(seq 1 30); do curl -fsS -o /dev/null --max-time 3 " + url + " && exit 0; sleep 1; done; exit 1"
}

// hasCurl checks, before anything is changed, that the server can do the
// readiness check at all.
func (m remote) hasCurl() string { return "command -v curl >/dev/null" }

// prune removes all but the five newest releases.
func (m remote) prune() string {
	return "ls -1dt " + m.base() + "/releases/* | tail -n +6 | xargs -r rm -rf --"
}

// cmdDeploy builds the site for the server, uploads it, takes a database
// backup, migrates, switches to the new release and restarts, in that
// order, stopping at the first step that fails.
//
// Migrations only go forward, so the backup comes first and a failed backup
// stops the deploy before anything has changed. --skip-backup is for a site
// that has no backups set up yet, and has to be asked for.
func (r *runner) cmdDeploy(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("deploy", flag.ContinueOnError)
	fs.SetOutput(r.stderr)
	skipBackup := fs.Bool("skip-backup", false, "deploy without taking a database backup first (only for a site with no backups set up)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := loadDeployConfig(r.dir, os.Getenv)
	if err != nil {
		return err
	}
	for _, tool := range []string{"ssh", "scp"} {
		if _, err := exec.LookPath(tool); err != nil {
			return fmt.Errorf("%s was not found on PATH; deploying needs OpenSSH (on Windows: Settings, Optional features, OpenSSH Client)", tool)
		}
	}
	if err := r.cmdBuild(ctx, []string{"--os", "linux", "--arch", c.Arch}); err != nil {
		return err
	}
	binary := filepath.Join(r.dir, "bin", binaryName(r.site.Name, "linux", c.Arch, true))
	run := func(ctx context.Context, name string, args ...string) error {
		return r.run(ctx, r.dir, os.Environ(), name, args...)
	}
	output := func(ctx context.Context, name string, args ...string) (string, error) {
		out, err := exec.CommandContext(ctx, name, args...).Output()
		return string(out), err
	}
	return deploy(ctx, c, binary, time.Now().UTC().Format("20060102-150405"), *skipBackup, run, output, r.say)
}

// deploy is the deploy itself, with the programs it runs passed in.
func deploy(ctx context.Context, c deployConfig, binary, stamp string, skipBackup bool,
	run commander, output func(context.Context, string, ...string) (string, error), say func(string, ...any)) error {
	if !deployStamp.MatchString(stamp) {
		return errors.New("the release name is not a time stamp")
	}
	m := remote{c: c, stamp: stamp}
	port := strconv.Itoa(c.SSHPort)
	ssh := func(command string) error { return run(ctx, "ssh", "-p", port, c.Host, "--", command) }

	if err := ssh(m.hasCurl()); err != nil {
		return fmt.Errorf("the server cannot be reached over SSH, or curl is not installed there (the deploy uses it to ask the site whether it is ready; install it with: apt install curl). Nothing has changed: %w", err)
	}
	say("uploading the new binary to %s", c.Host)
	if err := ssh(m.prepare()); err != nil {
		return fmt.Errorf("the release folder could not be made on the server (is /srv/%s/releases owned by the deploy login?); nothing has changed: %w", c.Site, err)
	}
	if err := run(ctx, "scp", "-P", port, binary, c.Host+":"+m.release()+"/server"); err != nil {
		return fmt.Errorf("the upload failed; the running site is untouched: %w", err)
	}
	if err := ssh(m.finish()); err != nil {
		return fmt.Errorf("the binary could not be put in place; the running site is untouched: %w", err)
	}
	previous, _ := output(ctx, "ssh", "-p", port, c.Host, "--", m.current())
	previous = strings.TrimSpace(previous)

	if skipBackup {
		say("SKIPPING the database backup, as asked. If a migration goes wrong there is nothing to restore from")
	} else {
		say("taking a database backup before migrating")
		if err := ssh(m.asSite("backup")); err != nil {
			return fmt.Errorf("the backup failed, so the deploy stopped before migrating; the running site is untouched. "+
				"Fix backups (BACKUP_R2_BUCKET and pg_dump on the server), or pass --skip-backup to deploy without one: %w", err)
		}
	}

	say("applying database migrations")
	if err := ssh(m.asSite("migrate")); err != nil {
		return fmt.Errorf("a migration failed; the site is still running the previous release. "+
			"Look at the message above: the failed migration was rolled back, earlier ones in this run were not: %w", err)
	}

	say("switching to the new release and restarting")
	if err := ssh(m.switchTo(m.release())); err != nil {
		return fmt.Errorf("the new release could not be made current; the previous one is still running: %w", err)
	}
	if err := ssh(m.restart()); err != nil {
		return fmt.Errorf("the service could not be restarted; check it on the server with: systemctl status %s.service: %w", c.Site, err)
	}
	if err := ssh(m.ready()); err != nil {
		// Go back to the release that was running, if there was one and it
		// has the look of a release folder of this site.
		if strings.HasPrefix(previous, m.base()+"/releases/") && deployStamp.MatchString(strings.TrimPrefix(previous, m.base()+"/releases/")) {
			say("the new release did not become ready; going back to the previous one")
			// Going back is only done when the previous release answers
			// too: a restart that "worked" says nothing about whether the
			// binary stayed up.
			if rbErr := errors.Join(ssh(m.switchTo(previous)), ssh(m.restart()), ssh(m.ready())); rbErr != nil {
				return fmt.Errorf("the new release did not become ready, and the previous one did not come back either; THE SITE IS DOWN. "+
					"On the server: journalctl -u %s.service: %w", c.Site, rbErr)
			}
			return fmt.Errorf("the new release did not become ready within 30 seconds; the previous release is running again. "+
				"The database has already been migrated and stays migrated: the previous release runs on the new schema, "+
				"which works as long as the migration did not remove something it uses. On the server: journalctl -u %s.service", c.Site)
		}
		return fmt.Errorf("the new release did not become ready within 30 seconds and there is no earlier release to go back to. "+
			"On the server: journalctl -u %s.service", c.Site)
	}
	if err := ssh(m.prune()); err != nil {
		say("old releases could not be removed; that is harmless: %v", err)
	}
	say("deployed release %s of %s", stamp, c.Site)
	return nil
}

// deployTokens are the placeholders in the files under deploy/ that
// "deploy-files" fills in.
func deployTokens(c deployConfig) *strings.Replacer {
	return strings.NewReplacer("{{SITE}}", c.Site, "{{DOMAIN}}", c.Domain, "{{PORT}}", strconv.Itoa(c.Port))
}

// cmdDeployFiles writes this site's Nginx and systemd files, with the
// site's name, domain and port filled in, into deploy/out/ for copying to
// the server. The files under deploy/nginx and deploy/systemd are the
// templates; edit those, not the output.
func (r *runner) cmdDeployFiles(context.Context) error {
	c, err := loadDeployConfig(r.dir, os.Getenv)
	if err != nil {
		return err
	}
	fill := deployTokens(c)
	out := filepath.Join(r.dir, "deploy", "out")
	if err := os.MkdirAll(out, 0o755); err != nil {
		return err
	}
	for _, f := range []struct{ from, to string }{
		{"deploy/nginx/site.conf", c.Site + ".conf"},
		{"deploy/nginx/keel-http.conf", "keel-http.conf"},
		{"deploy/nginx/keel-proxy.conf", "keel-proxy.conf"},
		{"deploy/nginx/cloudflare-realip.conf", "cloudflare-realip.conf"},
		{"deploy/systemd/site.service", c.Site + ".service"},
		{"deploy/systemd/site.socket", c.Site + ".socket"},
		{"deploy/sudoers", c.Site + "-deploy.sudoers"},
	} {
		data, err := os.ReadFile(filepath.Join(r.dir, filepath.FromSlash(f.from)))
		if err != nil {
			return fmt.Errorf("%s is missing: %w", f.from, err)
		}
		text := fill.Replace(string(data))
		if strings.Contains(text, "{{") {
			return fmt.Errorf("%s has a placeholder that was not filled in", f.from)
		}
		if err := os.WriteFile(filepath.Join(out, f.to), []byte(text), 0o644); err != nil {
			return err
		}
		r.say("wrote deploy/out/%s", f.to)
	}
	r.say("copy these to the server as deploy/README.md describes")
	return nil
}
