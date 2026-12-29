package devkit

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// The example site inside Keel's repository is the development copy of the
// starter. "starter" exports it as a site that stands on its own: the same
// files, with Keel required at a released version instead of taken from the
// folder next door. The starter repository is made from that export at
// every release, so the two cannot drift apart.

// starterSkip lists what the export leaves out: local settings, build
// output, and files only one machine should have.
var starterSkip = []string{".env", ".env.local", ".keel", "bin", "deploy/out", "deploy/deploy.env", "assets/static/css/site.css"}

// starterVersion is the release this checkout's example targets.
const starterVersion = "v0.1.1"

// keelVersion is what a released version of Keel looks like.
var keelVersion = regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$`)

// cmdStarter exports example/ as a standalone site.
func (r *runner) cmdStarter(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("starter", flag.ContinueOnError)
	fs.SetOutput(r.stderr)
	version := fs.String("version", starterVersion, "the Keel version the starter requires")
	tidy := fs.Bool("tidy", true, "run \"go mod tidy\" in the export, which fetches that version of Keel")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || !keelVersion.MatchString(*version) {
		return errors.New("usage: go run ./cmd/dev starter [--version vX.Y.Z] <folder>\nThe folder must be new or empty. Use --tidy=false for a local preview before tagging")
	}
	dest, err := filepath.Abs(fs.Arg(0))
	if err != nil {
		return err
	}
	src := filepath.Join(r.dir, "example")
	// Only files git tracks are exported, so a stray settings or key file
	// in the folder can never end up in the starter.
	tracked, err := trackedFiles(ctx, r.dir, "example")
	if err != nil {
		return err
	}
	if err := exportStarter(src, dest, *version, tracked); err != nil {
		return err
	}
	r.say("exported the starter to %s, requiring Keel %s", dest, *version)
	if !*tidy {
		return nil
	}
	// Resolve the selected release independently of the parent workspace.
	env := append(os.Environ(), "GOFLAGS=-mod=mod", "GOWORK=off")
	if err := r.run(ctx, dest, env, "go", "mod", "tidy"); err != nil {
		return fmt.Errorf("the export is in place, but \"go mod tidy\" failed there (is Keel %s available?): %w", *version, err)
	}
	return nil
}

// trackedFiles returns the files under dir that git tracks, relative to
// dir, with forward slashes.
func trackedFiles(ctx context.Context, repo, dir string) (map[string]bool, error) {
	cmd := exec.CommandContext(ctx, "git", "ls-files", "-z", "--", dir)
	cmd.Dir = repo
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("listing the files git tracks under %s (the export copies only those): %w", dir, err)
	}
	tracked := map[string]bool{}
	for _, name := range strings.Split(string(out), "\x00") {
		if rel, ok := strings.CutPrefix(name, dir+"/"); ok && rel != "" {
			tracked[rel] = true
		}
	}
	if len(tracked) == 0 {
		return nil, fmt.Errorf("git tracks no files under %s", dir)
	}
	return tracked, nil
}

// exportStarter copies the example site to dest: the files in only (nil
// means every file), less what starterSkip names.
func exportStarter(src, dest, version string, only map[string]bool) error {
	// Keep the Git allowlist. An untracked SQL file would be embedded
	// locally but silently absent from the exported site's schema.
	if only != nil {
		migrations, err := fs.Glob(os.DirFS(src), "migrations/*.sql")
		if err != nil {
			return err
		}
		for _, name := range migrations {
			if !only[name] {
				return fmt.Errorf("starter migration %s is untracked. Add it to Git before exporting", name)
			}
		}
	}
	if entries, err := os.ReadDir(dest); err == nil && len(entries) > 0 {
		return fmt.Errorf("%s is not empty; export into a new folder", dest)
	} else if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	skip := map[string]bool{}
	for _, s := range starterSkip {
		skip[s] = true
	}
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if skip[rel] {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if d.IsDir() {
			return nil // made when a file in it is written
		}
		if !d.Type().IsRegular() {
			return nil // links and devices have no place in a template
		}
		if only != nil && !only[rel] {
			return nil // not tracked by git: it belongs to this machine
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if rel == "go.mod" {
			if data, err = starterGoMod(data, version); err != nil {
				return err
			}
		}
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		return err
	}
	// go.sum is rebuilt by "go mod tidy" for the released Keel.
	_ = os.Remove(filepath.Join(dest, "go.sum"))
	return nil
}

// starterGoMod rewrites the example's go.mod for a site that stands on its
// own: the replace line that points at the folder next door goes, with the
// comment above it, and Keel is required at the released version.
func starterGoMod(data []byte, version string) ([]byte, error) {
	lines := strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n")
	var out []string
	replaced, required := false, false
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		switch {
		case strings.HasPrefix(trimmed, "replace "+KeelModule+" "):
			replaced = true
			// Drop the comment lines directly above the replace line.
			for len(out) > 0 && strings.HasPrefix(strings.TrimSpace(out[len(out)-1]), "//") {
				out = out[:len(out)-1]
			}
			continue
		case strings.HasPrefix(trimmed, KeelModule+" v"):
			indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
			out = append(out, indent+KeelModule+" "+version)
			required = true
			continue
		}
		out = append(out, line)
	}
	if !replaced || !required {
		return nil, errors.New("example/go.mod does not have the require and replace lines for Keel that the export rewrites")
	}
	return []byte(strings.TrimRight(strings.Join(out, "\n"), "\n") + "\n"), nil
}
