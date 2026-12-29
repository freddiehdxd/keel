package devkit

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

var testDeploy = deployConfig{Host: "deploy@server.example.com", SSHPort: 22, Site: "mysite", Domain: "example.com", Port: 8101, Arch: "amd64"}

// recorded runs a deploy with stand-ins for ssh and scp and returns every
// command, in order. failOn makes the first command that contains it fail.
func recorded(t *testing.T, skipBackup bool, previous string, failOn ...string) ([]string, error) {
	t.Helper()
	return recordBuild(t, "bin/site-linux-amd64", skipBackup, previous, failOn...)
}

func recordBuild(t *testing.T, binary string, skipBackup bool, previous string, failOn ...string) ([]string, error) {
	t.Helper()
	build := func(_ context.Context, goos, goarch string) (string, error) {
		if goos != "linux" || goarch != testDeploy.Arch {
			t.Fatalf("deploy built for %s/%s", goos, goarch)
		}
		return binary, nil
	}
	var commands []string
	spent := map[string]bool{}
	run := func(_ context.Context, name string, args ...string) error {
		line := name + " " + strings.Join(args, " ")
		commands = append(commands, line)
		for _, f := range failOn {
			// "once:x" fails only the first command that contains x.
			if part, once := strings.CutPrefix(f, "once:"); once {
				if strings.Contains(line, part) && !spent[part] {
					spent[part] = true
					return errors.New("exit status 1")
				}
				continue
			}
			if strings.Contains(line, f) {
				return errors.New("exit status 1")
			}
		}
		return nil
	}
	output := func(ctx context.Context, name string, args ...string) (string, error) {
		return previous + "\n", run(ctx, name, args...)
	}
	err := deploy(context.Background(), testDeploy, build, "20270102-030405", skipBackup, run, output, func(string, ...any) {})
	return commands, err
}

func TestDeployUsesTheBinaryReturnedByTheBuild(t *testing.T) {
	for _, cross := range []bool{false, true} {
		binary := filepath.Join(t.TempDir(), "bin", binaryName("site", "linux", "amd64", cross))
		commands, err := recordBuild(t, binary, false, "")
		if err != nil {
			t.Fatal(err)
		}
		i := index(commands, "scp ")
		if i < 0 || !strings.Contains(commands[i], " "+binary+" ") {
			t.Fatalf("expected upload of %q, got %v", binary, commands)
		}
	}
}

// index returns the position of the first command containing part, or -1.
func index(commands []string, part string) int {
	for i, c := range commands {
		if strings.Contains(c, part) {
			return i
		}
	}
	return -1
}

func TestADeployBacksUpBeforeItMigrates(t *testing.T) {
	commands, err := recorded(t, false, "/srv/mysite/releases/20261231-000000")
	if err != nil {
		t.Fatal(err)
	}
	order := []string{"command -v curl", "mkdir -p /srv/mysite/releases/20270102-030405", "scp ", "chmod 0755", "/server backup", "/server migrate", "ln -sfn /srv/mysite/releases/20270102-030405", "systemctl restart mysite.service", "/readyz", "xargs -r rm -rf"}
	last := -1
	for _, step := range order {
		at := index(commands, step)
		if at <= last {
			t.Fatalf("%q is at %d, not after the step before it (%d):\n%s", step, at, last, strings.Join(commands, "\n"))
		}
		last = at
	}
	// The new binary runs as the site's own user with the site's settings.
	backup := commands[index(commands, "/server backup")]
	for _, want := range []string{"-p User=mysite", "EnvironmentFile=/etc/mysite/env", "/srv/mysite/releases/20270102-030405/server backup"} {
		if !strings.Contains(backup, want) {
			t.Errorf("the backup command lacks %q: %s", want, backup)
		}
	}
	// Root is used for exactly two things: running the binary as the
	// site's user, and restarting the service.
	for _, c := range commands {
		if strings.Contains(c, "sudo ") && !strings.Contains(c, "sudo systemd-run ") && !strings.Contains(c, "sudo systemctl restart mysite.service") {
			t.Errorf("an unexpected command runs as root: %s", c)
		}
	}
	// The socket is never restarted: it is what holds the port.
	if index(commands, ".socket") != -1 {
		t.Error("a deploy touched the socket unit")
	}
}

func TestAFailedBackupStopsTheDeployBeforeAnythingChanges(t *testing.T) {
	commands, err := recorded(t, false, "/srv/mysite/releases/20261231-000000", "/server backup")
	if err == nil || !strings.Contains(err.Error(), "backup failed") {
		t.Fatalf("err = %v", err)
	}
	for _, never := range []string{"/server migrate", "ln -sfn", "systemctl restart"} { // nothing after the backup
		if index(commands, never) != -1 {
			t.Errorf("after a failed backup the deploy still ran %q", never)
		}
	}
}

func TestSkippingTheBackupMustBeAskedFor(t *testing.T) {
	commands, err := recorded(t, true, "")
	if err != nil {
		t.Fatal(err)
	}
	if index(commands, "/server backup") != -1 {
		t.Error("the backup ran although it was skipped")
	}
	if index(commands, "/server migrate") == -1 {
		t.Error("the migration did not run")
	}
}

func TestAFailedMigrationLeavesTheOldReleaseRunning(t *testing.T) {
	commands, err := recorded(t, false, "/srv/mysite/releases/20261231-000000", "/server migrate")
	if err == nil {
		t.Fatal("no error")
	}
	if index(commands, "ln -sfn") != -1 || index(commands, "systemctl restart") != -1 {
		t.Error("the release was switched after a failed migration")
	}
}

func TestDeployStopsIfPreviousReleaseCannotBeRead(t *testing.T) {
	commands, err := recorded(t, false, "", "readlink")
	if err == nil || index(commands, "/server migrate") != -1 || index(commands, "ln -sfn") != -1 {
		t.Fatalf("failed to read current release: %v\n%s", err, strings.Join(commands, "\n"))
	}
}

func TestFailedRestartRestoresAndChecksPreviousRelease(t *testing.T) {
	const previous = "/srv/mysite/releases/20261231-000000"
	commands, err := recorded(t, false, previous, "once:systemctl restart")
	if err == nil || !strings.Contains(err.Error(), "previous release is running again") {
		t.Fatalf("restart failure: %v", err)
	}
	first := index(commands, "systemctl restart")
	back := index(commands, "ln -sfn "+previous)
	if first < 0 || back != first+1 || index(commands[back:], "systemctl restart") != 1 ||
		index(commands, "/readyz") != back+2 || index(commands, "xargs") != -1 {
		t.Fatalf("unexpected rollback sequence:\n%s", strings.Join(commands, "\n"))
	}
	commands, err = recorded(t, false, previous, "once:systemctl restart", "ln -sfn "+previous)
	if err == nil || !strings.Contains(err.Error(), "rollback failed") || strings.Count(strings.Join(commands, "\n"), "systemctl restart") != 1 {
		t.Fatalf("failed rollback switch: %v\n%s", err, strings.Join(commands, "\n"))
	}
	commands, err = recorded(t, false, previous, "systemctl restart")
	if err == nil || !strings.Contains(err.Error(), "SITE IS DOWN") || index(commands, "/readyz") != -1 {
		t.Fatalf("failed rollback restart: %v\n%s", err, strings.Join(commands, "\n"))
	}
	commands, err = recorded(t, false, "", "systemctl restart")
	if err == nil || strings.Count(strings.Join(commands, "\n"), "ln -sfn") != 1 {
		t.Fatalf("first deployment: %v\n%s", err, strings.Join(commands, "\n"))
	}
}

func TestAReleaseThatDoesNotComeUpIsRolledBack(t *testing.T) {
	commands, err := recorded(t, false, "/srv/mysite/releases/20261231-000000", "once:/readyz")
	if err == nil || !strings.Contains(err.Error(), "previous release is running again") {
		t.Fatalf("err = %v", err)
	}
	// If the previous release does not answer either, the deploy says so
	// plainly instead of claiming the site is back.
	if _, err := recorded(t, false, "/srv/mysite/releases/20261231-000000", "/readyz"); err == nil || !strings.Contains(err.Error(), "SITE IS DOWN") {
		t.Fatalf("with both releases failing: %v", err)
	}
	back := index(commands, "ln -sfn /srv/mysite/releases/20261231-000000")
	if back == -1 || back < index(commands, "/readyz") {
		t.Fatalf("the previous release was not made current again:\n%s", strings.Join(commands, "\n"))
	}
	restarts := 0
	for _, c := range commands {
		if strings.Contains(c, "systemctl restart") {
			restarts++
		}
	}
	if restarts != 2 {
		t.Errorf("%d restarts; want one for the new release and one for going back", restarts)
	}
	// Going back is checked too: the previous release must answer.
	if checks := strings.Count(strings.Join(commands, "\n"), "/readyz"); checks != 2 {
		t.Errorf("%d readiness checks; want one for the new release and one after going back", checks)
	}
	// With nothing to go back to, or something that is not a release of
	// this site, nothing is switched.
	for _, previous := range []string{"", "/etc; rm -rf /", "/srv/othersite/releases/20261231-000000"} {
		commands, err := recorded(t, false, previous, "/readyz")
		if err == nil {
			t.Fatal("no error")
		}
		if n := strings.Count(strings.Join(commands, "\n"), "ln -sfn"); n != 1 {
			t.Errorf("previous = %q: %d switches; want only the first", previous, n)
		}
	}
}

func TestDeploySettingsAreChecked(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, "deploy"), 0o755)
	write := func(s string) { os.WriteFile(filepath.Join(dir, "deploy", "deploy.env"), []byte(s), 0o600) }
	none := func(string) string { return "" }

	write("DEPLOY_HOST=deploy@server.example.com\nDEPLOY_SITE=mysite\nDEPLOY_DOMAIN=example.com\nDEPLOY_PORT=8101\n")
	c, err := loadDeployConfig(dir, none)
	if err != nil || c != testDeploy {
		t.Fatalf("config = %+v, %v", c, err)
	}
	// The real environment wins over the file.
	c, _ = loadDeployConfig(dir, func(k string) string {
		if k == "DEPLOY_PORT" {
			return "8102"
		}
		return ""
	})
	if c.Port != 8102 {
		t.Errorf("port = %d", c.Port)
	}
	// Values that could carry a second command, or that are simply wrong.
	for name, body := range map[string]string{
		"site with a command": "DEPLOY_HOST=a@b.c\nDEPLOY_SITE=\"x; rm -rf /\"\nDEPLOY_DOMAIN=example.com\nDEPLOY_PORT=8101\n",
		"host with an option": "DEPLOY_HOST=\"-oProxyCommand=evil a@b\"\nDEPLOY_SITE=mysite\nDEPLOY_DOMAIN=example.com\nDEPLOY_PORT=8101\n",
		"domain with a path":  "DEPLOY_HOST=a@b.c\nDEPLOY_SITE=mysite\nDEPLOY_DOMAIN=example.com/x\nDEPLOY_PORT=8101\n",
		"a low port":          "DEPLOY_HOST=a@b.c\nDEPLOY_SITE=mysite\nDEPLOY_DOMAIN=example.com\nDEPLOY_PORT=80\n",
		"a login like a flag": "DEPLOY_HOST=-oProxyCommand@b.c\nDEPLOY_SITE=mysite\nDEPLOY_DOMAIN=example.com\nDEPLOY_PORT=8101\n",
		"nothing":             "",
	} {
		write(body)
		if _, err := loadDeployConfig(dir, none); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestDeployFilesAreFilledIn(t *testing.T) {
	fill := deployTokens(testDeploy)
	got := fill.Replace("server_name {{DOMAIN}}; proxy_pass http://127.0.0.1:{{PORT}}; # {{SITE}}")
	if got != "server_name example.com; proxy_pass http://127.0.0.1:8101; # mysite" {
		t.Errorf("filled = %q", got)
	}
}
