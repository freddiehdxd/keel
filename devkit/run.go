package devkit

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"time"
)

const (
	// pollInterval is how often the watcher looks for changed files.
	pollInterval = 400 * time.Millisecond
	// settleDelay lets an editor finish writing before a rebuild starts.
	settleDelay = 150 * time.Millisecond
	// stopGrace is how long a server gets to shut down before it is killed.
	stopGrace = 5 * time.Second
)

// devServer is the running development server process.
type devServer struct {
	cmd  *exec.Cmd
	bin  string
	done chan struct{}
}

// stop ends the server process and removes its binary. On Unix it asks
// politely first; Windows has no such signal for a console child, so the
// process is ended directly.
func (s *devServer) stop() {
	if s == nil || s.cmd == nil {
		return
	}
	if runtime.GOOS == "windows" || s.cmd.Process.Signal(os.Interrupt) != nil {
		_ = s.cmd.Process.Kill()
	}
	select {
	case <-s.done:
	case <-time.After(stopGrace):
		_ = s.cmd.Process.Kill()
		<-s.done
	}
	_ = os.Remove(s.bin)
}

// reloadFile is the file the dev server watches to tell browsers to reload.
func (r *runner) reloadFile() string { return filepath.Join(r.dir, ".keel", "reload") }

// bumpReload tells open browsers to reload without a server restart.
func (r *runner) bumpReload() {
	_ = os.MkdirAll(filepath.Dir(r.reloadFile()), 0o755)
	_ = os.WriteFile(r.reloadFile(), []byte(strconv.FormatInt(time.Now().UnixNano(), 10)), 0o644)
}

// devEnv is the environment of the development server. KEEL_ENV is forced to
// development: this command is the only thing that starts a dev build.
func (r *runner) devEnv() ([]string, error) {
	return r.siteEnv(map[string]string{
		"KEEL_ENV":         "development",
		"KEEL_RELOAD_FILE": r.reloadFile(),
	})
}

// buildDev compiles the server with dev-only code into a fresh file.
func (r *runner) buildDev(ctx context.Context, n int) (string, error) {
	bin := r.devBinary(n)
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		return "", err
	}
	if err := r.run(ctx, r.dir, os.Environ(), "go", "build", "-tags", "keeldev", "-o", bin, r.site.ServerPkg); err != nil {
		return "", err
	}
	return bin, nil
}

// startDev applies migrations with the new binary, then starts it.
func (r *runner) startDev(ctx context.Context, bin string) (*devServer, error) {
	env, err := r.devEnv()
	if err != nil {
		return nil, err
	}
	if err := r.run(ctx, r.dir, env, bin, "migrate"); err != nil {
		return nil, fmt.Errorf("migrations failed: %w", err)
	}
	cmd := exec.Command(bin)
	cmd.Dir = r.dir
	cmd.Env = env
	cmd.Stdout = r.stdout
	cmd.Stderr = r.stderr
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	s := &devServer{cmd: cmd, bin: bin, done: make(chan struct{})}
	go func() {
		_ = cmd.Wait()
		close(s.done)
	}()
	return s, nil
}

// cmdRun is "dev run": build everything, start the server, then rebuild and
// reload as files change, until interrupted.
func (r *runner) cmdRun(ctx context.Context) error {
	if created, err := r.ensureEnvFile(); err != nil {
		return err
	} else if created {
		return fmt.Errorf("created .env from .env.example. Open it, set DATABASE_URL, then run this command again")
	}

	keel, keelWritable, err := r.keelDir(ctx)
	if err != nil {
		return err
	}
	roots := []string{r.dir}
	if keelWritable {
		roots = append(roots, keel)
		r.say("Keel is a working copy at %s; watching it too", keel)
	}

	// Clear binaries left by a run that was killed.
	_ = os.RemoveAll(filepath.Join(r.dir, ".keel", "bin"))

	var server *devServer
	defer func() { server.stop() }()
	builds := 0

	// restart rebuilds the server and swaps it in. A failed build leaves the
	// old server running.
	restart := func() {
		builds++
		bin, err := r.buildDev(ctx, builds)
		if err != nil {
			if ctx.Err() == nil {
				r.say("build failed; keeping the previous server. Fix the error and save again.")
			}
			return
		}
		server.stop()
		server = nil
		s, err := r.startDev(ctx, bin)
		if err != nil {
			if ctx.Err() == nil {
				fmt.Fprintln(r.stderr, "keel:", err)
				r.say("the server is not running. Fix the error and save again.")
			}
			_ = os.Remove(bin)
			return
		}
		server = s
	}

	r.say("generating templ code and CSS (Tailwind v%s)", TailwindVersion)
	if err := r.generate(ctx, false); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		fmt.Fprintln(r.stderr, "keel:", err)
		r.say("fix the error and save again")
	} else {
		restart()
	}

	before, err := snapshot(roots)
	if err != nil {
		return err
	}
	r.say("watching for changes. Press Ctrl+C to stop.")
	ticker := time.NewTicker(pollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			r.say("stopping")
			return nil
		case <-ticker.C:
		}
		after, err := snapshot(roots)
		if err != nil {
			continue
		}
		changed := diff(before, after)
		if len(changed) == 0 {
			continue
		}
		// Wait until the files stop changing, then act once.
		for {
			time.Sleep(settleDelay)
			again, err := snapshot(roots)
			if err != nil || len(diff(after, again)) == 0 {
				break
			}
			changed = append(changed, diff(after, again)...)
			after = again
		}

		var todo change
		var first string
		for _, p := range changed {
			c := classify(r.relToRoot(p, roots), r.site.CSSOutput)
			if c != 0 && first == "" {
				first = p
			}
			todo |= c
		}
		if todo != 0 {
			if rel, err := filepath.Rel(r.dir, first); err == nil {
				first = rel
			}
			r.say("changed: %s", filepath.ToSlash(first))
			r.act(ctx, todo, keel, keelWritable, restart)
		}
		// Take the baseline after acting, so files the runner itself wrote
		// (generated code, CSS) do not trigger another round.
		if before, err = snapshot(roots); err != nil {
			return err
		}
	}
}

// act does what a set of changes requires.
func (r *runner) act(ctx context.Context, todo change, keel string, keelWritable bool, restart func()) {
	if todo&changeGenerate != 0 {
		if err := r.generateTempl(ctx, keel, keelWritable); err != nil {
			fmt.Fprintln(r.stderr, "keel:", err)
			return
		}
		todo |= changeRestart
	}
	if todo&changeCSS != 0 {
		if err := r.css(ctx, keel, false); err != nil {
			fmt.Fprintln(r.stderr, "keel:", err)
		} else {
			todo |= changeReload
		}
	}
	if todo&changeRestart != 0 {
		// The browser reloads by itself when it sees the new server.
		restart()
		return
	}
	if todo&changeReload != 0 {
		r.bumpReload()
	}
}

// generateTempl regenerates templ code for the site and, when Keel is a
// working copy, for Keel.
func (r *runner) generateTempl(ctx context.Context, keel string, keelWritable bool) error {
	if keelWritable {
		if err := Generate(ctx, keel); err != nil {
			return err
		}
		if sameOrInside(r.dir, keel) {
			// The site is a module nested in the Keel repo (the example
			// site); Generate already handled it from its own root.
			return nil
		}
	}
	return Generate(ctx, r.dir)
}

// relToRoot returns p relative to the watch root that contains it, with
// forward slashes. The site root is tried first.
func (r *runner) relToRoot(p string, roots []string) string {
	for _, root := range roots {
		if sameOrInside(p, root) {
			if rel, err := filepath.Rel(root, p); err == nil {
				return filepath.ToSlash(rel)
			}
		}
	}
	return filepath.ToSlash(p)
}
