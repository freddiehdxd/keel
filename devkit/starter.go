package devkit

import (
	"bytes"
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
//
// "starter --blank" exports the blank starter instead: one page, no demo
// site, and only the pieces named with --with (see pieces.go). It is made of
// the files the example shares with it (blankShared) and, laid over them,
// the folder example/blank, which holds what the blank starter has in place
// of the demo: its own internal/site, theme, README and an empty migrations
// folder. That folder is compiled and tested with the example, with every
// piece in it, so it cannot fall behind Keel.

// starterSkip lists what the export leaves out: local settings, build
// output, and files only one machine should have.
var starterSkip = []string{".env", ".env.local", ".keel", "bin", "deploy/out", "deploy/deploy.env", "assets/static/css/site.css"}

// blankDir is the folder inside the example that holds what the blank
// starter has in place of the demo site. Its files are exported at the same
// paths without the folder's name; the ordinary export leaves it out.
const blankDir = "blank"

// blankShared lists what the blank starter takes from the example as it
// is: files, and folders with everything in them. Anything else in the
// example belongs to the demo site and stays behind, so a file added to
// the demo later does not reach the blank starter by accident.
var blankShared = []string{
	".claude", ".gitattributes", ".github", ".gitignore", "LICENSE", "compose.yaml", "go.mod",
	"assets/embed.go", "assets/static/favicon.svg", "assets/static/fonts", "assets/static/logo.svg",
	"cmd/dev", "cmd/server/main.go", "cmd/server/seed_dev.go", "cmd/server/seed_off.go",
	"deploy",
}

// sharedWithBlank reports whether the blank starter takes the example's
// file rel as it is.
func sharedWithBlank(rel string) bool {
	for _, s := range blankShared {
		if rel == s || strings.HasPrefix(rel, s+"/") {
			return true
		}
	}
	return false
}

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
	blank := fs.Bool("blank", false, "export the blank starter: one page, no demo site")
	pieces := fs.String("with", "", "with --blank, the pieces to include, separated by commas: "+strings.Join(starterPieces, ", ")+", or all")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 || !keelVersion.MatchString(*version) {
		return errors.New(starterUsage())
	}
	if *pieces != "" && !*blank {
		return errors.New("--with chooses the pieces of the blank starter; use it with --blank. The starter with the demo site has every piece")
	}
	with, err := parsePieces(*pieces)
	if err != nil {
		return err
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
	if err := exportStarter(src, dest, *version, tracked, *blank, with); err != nil {
		return err
	}
	what := "the starter"
	if *blank {
		what = "the blank starter with " + piecesText(with)
	}
	r.say("exported %s to %s, requiring Keel %s", what, dest, *version)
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

// starterUsage is what "starter" prints when it is called wrongly.
func starterUsage() string {
	var b strings.Builder
	b.WriteString("usage: go run ./cmd/dev starter [--blank [--with piece,piece]] [--version vX.Y.Z] <folder>\n")
	b.WriteString("The folder must be new or empty. Use --tidy=false for a local preview before tagging.\n")
	b.WriteString("--blank leaves the demo site out: accounts, mail, jobs and the rest of the core, one page,\n")
	b.WriteString("and the pieces named with --with (or --with all):\n")
	for _, p := range starterPieces {
		fmt.Fprintf(&b, "  %-9s %s\n", p, pieceAbout[p])
	}
	return strings.TrimRight(b.String(), "\n")
}

// exportStarter copies the example site to dest: the files in only (nil
// means every file), less what starterSkip names. With blank it exports the
// blank starter instead: only the files blankShared names, with the files
// of the blank folder laid over them, and of the optional pieces only
// those in with. The starter with the demo site always has every piece.
func exportStarter(src, dest, version string, only map[string]bool, blank bool, with map[string]bool) error {
	if !blank {
		with = allPieces()
	}
	// Everything is checked before the first file is written, so a refused
	// export leaves nothing behind.
	migrations := "migrations"
	if blank {
		migrations = blankDir + "/migrations"
		if _, err := os.Stat(filepath.Join(src, blankDir, "internal", "site")); err != nil {
			return fmt.Errorf("the blank starter's own files are missing from %s", filepath.Join(src, blankDir))
		}
		for _, name := range blankShared {
			// .claude holds what agents are told about the site; a checkout
			// without it still exports.
			if _, err := os.Stat(filepath.Join(src, filepath.FromSlash(name))); err != nil && name != ".claude" {
				return fmt.Errorf("the blank starter takes %s from the example, which no longer has it. Update blankShared in devkit/starter.go", name)
			}
		}
	}
	// Keep the Git allowlist. An untracked SQL file would be embedded
	// locally but silently absent from the exported site's schema.
	if only != nil {
		found, err := fs.Glob(os.DirFS(src), migrations+"/*.sql")
		if err != nil {
			return err
		}
		for _, name := range found {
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
	// copyTree copies the files under root that keep allows. tracked turns a
	// path relative to root into the name git knows the file by.
	copyTree := func(root string, tracked func(rel string) string, keep func(rel string) bool, edit func(rel string, data []byte) ([]byte, error)) error {
		return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			rel, err := filepath.Rel(root, path)
			if err != nil {
				return err
			}
			rel = filepath.ToSlash(rel)
			if skip[rel] || (root == src && rel == blankDir) {
				if d.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
			if d.IsDir() {
				return nil // made when a file in it is written
			}
			if !d.Type().IsRegular() {
				return nil // links and devices have no place in a template
			}
			if only != nil && !only[tracked(rel)] {
				return nil // not tracked by git: it belongs to this machine
			}
			if !keep(rel) {
				return nil
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			if data, err = edit(rel, data); err != nil {
				return err
			}
			target := filepath.Join(dest, filepath.FromSlash(rel))
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			return os.WriteFile(target, data, 0o644)
		})
	}
	everything := func(string) bool { return true }
	// pieces takes the piece markers out of a file, with the code of the
	// pieces that were not asked for.
	pieces := func(rel string, data []byte) ([]byte, error) {
		switch {
		case strings.HasSuffix(rel, ".go"), strings.HasSuffix(rel, ".md"), strings.HasSuffix(rel, ".env.example"):
			return stripPieces(rel, data, with)
		case strings.HasSuffix(rel, ".templ") && hasPieceMarker(data):
			return nil, fmt.Errorf("%s marks part of a template for a piece, which would leave its generated code out of date. Give the piece a template file of its own and list it in pieceFiles", rel)
		}
		return data, nil
	}
	goMod := func(rel string, data []byte) ([]byte, error) {
		if rel == "go.mod" {
			return starterGoMod(data, version)
		}
		return pieces(rel, data)
	}
	if !blank {
		if err := copyTree(src, func(rel string) string { return rel }, everything, goMod); err != nil {
			return err
		}
	} else {
		if err := copyTree(src, func(rel string) string { return rel }, sharedWithBlank, goMod); err != nil {
			return err
		}
		// templ records each template's path, from the module's root, in the
		// code it generates. In the export the blank folder's files sit at
		// the root, so its name comes off; "generate" there then changes
		// nothing.
		stamp, moved := []byte("FileName: `"+blankDir+"/"), []byte("FileName: `")
		overlay := func(rel string, data []byte) ([]byte, error) {
			if strings.HasSuffix(rel, "_templ.go") {
				data = bytes.ReplaceAll(data, stamp, moved)
			}
			return pieces(rel, data)
		}
		// A file that belongs to one piece goes with it.
		chosen := func(rel string) bool {
			piece, owned := pieceFiles[rel]
			return !owned || with[piece]
		}
		if err := copyTree(filepath.Join(src, blankDir), func(rel string) string { return blankDir + "/" + rel }, chosen, overlay); err != nil {
			return err
		}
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
