package devkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// Detect direct imports in the application's own Go code. Package graphs
// alone are misleading: admin uses storage internally, for instance.
var featureImports = map[string]string{
	"admin": "admin", "api": "api", "apiweb": "api", "legal": "cookies",
	"storageweb": "uploads", "payments": "payments", "paymentsweb": "payments",
}

func siteFeatures(dir string) (map[string]bool, error) {
	with := map[string]bool{}
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path == dir {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return err
			}
			if omitFeatureDir(d.Name()) || d.Name() == "testdata" || filepath.ToSlash(rel) == "public/uploads" || filepath.ToSlash(rel) == "deploy/out" {
				return filepath.SkipDir
			}
			if _, err := os.Stat(filepath.Join(path, "go.mod")); err == nil {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, "_templ.go") {
			return nil
		}
		file, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
		if err != nil {
			return err
		}
		for _, spec := range file.Imports {
			imp, err := strconv.Unquote(spec.Path.Value)
			if err != nil {
				return err
			}
			if pkg, ok := strings.CutPrefix(imp, KeelModule+"/"); ok {
				pkg, _, _ = strings.Cut(pkg, "/")
				if name := featureImports[pkg]; name != "" {
					with[name] = true
				}
			}
		}
		return nil
	})
	return with, err
}

func (r *runner) cmdFeatures(ctx context.Context, command string, args []string) error {
	const usage = "usage: go run ./cmd/dev features | add|remove [--dry-run] <admin,api,cookies,payments,uploads|all>"
	var names []string
	dry := false
	for _, arg := range args {
		switch arg {
		case "--dry-run":
			dry = true
		case "-h", "--help":
			r.say("%s", usage)
			return nil
		default:
			names = append(names, arg)
		}
	}
	if command == "features" && len(args) > 0 {
		return errors.New(usage)
	}
	selected, err := parsePieces(strings.Join(names, ","))
	if err != nil {
		return err
	}
	if command != "features" && len(selected) == 0 {
		return errors.New(usage)
	}
	before, err := siteFeatures(r.dir)
	if err != nil {
		return err
	}
	if command == "features" {
		for _, name := range starterPieces {
			status := "disabled"
			if before[name] {
				status = "enabled"
			}
			r.say("%-9s %-8s %s", name, status, pieceAbout[name])
		}
		return nil
	}
	after := maps.Clone(before)
	for name := range selected {
		if command == "add" {
			after[name] = true
		} else {
			delete(after, name)
		}
	}
	if maps.Equal(before, after) {
		r.say("no changes: this site already has %s", piecesText(before))
		return nil
	}
	r.say("%s -> %s", piecesText(before), piecesText(after))
	return r.changeFeatures(ctx, before, after, dry)
}

// Use the actual module path, including when the owner has renamed the site.
func renderFeatureFile(name string, src []byte, with map[string]bool, module string) ([]byte, error) {
	if owner := pieceFiles[name]; owner != "" && !with[owner] {
		return nil, nil
	}
	if strings.HasSuffix(name, ".go") {
		src = bytes.ReplaceAll(src, []byte("\""+KeelModule+"-starter/"), []byte("\""+module+"/"))
	}
	return stripPieces(name, src, with)
}

// Merge the difference between two exports into the local file. Git is
// used as a standalone three-way merge, with no index or repository access.
// Never merge a delete: a customized feature file belongs to the site.
func mergeFeature(ctx context.Context, name string, local, base, next []byte) ([]byte, error) {
	original := local
	crlf := bytes.Contains(local, []byte("\r\n"))
	if crlf {
		local = bytes.ReplaceAll(local, []byte("\r\n"), []byte("\n"))
	}
	switch {
	case sameFileData(local, next):
		return original, nil
	case base == nil && local != nil:
		return nil, fmt.Errorf("%s already exists, refusing to overwrite it", name)
	case local == nil && base != nil:
		return nil, fmt.Errorf("%s is missing, cannot apply the starter changes", name)
	case sameFileData(local, base):
	case next == nil:
		return nil, fmt.Errorf("%s has local edits, refusing to delete it", name)
	default:
		dir, err := os.MkdirTemp("", "keel-merge-")
		if err != nil {
			return nil, err
		}
		defer os.RemoveAll(dir)
		for key, data := range map[string][]byte{"site": local, "before": base, "after": next} {
			if err := os.WriteFile(filepath.Join(dir, key), data, 0600); err != nil {
				return nil, err
			}
		}
		cmd := exec.CommandContext(ctx, "git", "merge-file", "-p", "site", "before", "after")
		cmd.Dir = dir
		merged, err := cmd.Output()
		if err != nil {
			return nil, fmt.Errorf("%s: feature changes overlap local edits or the site has different wiring (%w). Check this file against the starter or provide a site-specific template", name, err)
		}
		next = merged
	}
	if crlf {
		next = bytes.ReplaceAll(next, []byte("\n"), []byte("\r\n"))
	}
	return next, nil
}

func (r *runner) planFeatures(ctx context.Context, before, after map[string]bool) ([]featureEdit, error) {
	cmd := exec.CommandContext(ctx, "go", "list", "-m", "-f", "{{.Path}}")
	cmd.Dir = r.dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=readonly")
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("reading the site's module path: %w", err)
	}
	module := strings.TrimSpace(string(out))
	home, err := readSiteFile(r.dir, "internal/site/home.templ")
	if err != nil {
		return nil, err
	}
	templates := make(map[string][]byte)
	if err := loadSiteTemplates(r.dir, templates); err != nil {
		return nil, err
	}
	// A custom site owns its full set of changes. Never mix in stock
	// routes, test cases or pages that it did not opt into.
	render := stripPieces
	if len(templates) == 0 {
		if bytes.Contains(home, []byte("templ membersPage(")) || bytes.Contains(home, []byte("@workspaceShell(")) {
			return demoChanges(r.dir, module, before, after)
		}
		templates = featureTemplates()
		render = func(name string, src []byte, with map[string]bool) ([]byte, error) {
			return renderFeatureFile(name, src, with, module)
		}
	}
	var changes []featureEdit
	var conflicts []error
	for _, name := range slices.Sorted(maps.Keys(templates)) {
		src := templates[name]
		base, err := render(name, src, before)
		if err != nil {
			return nil, err
		}
		next, err := render(name, src, after)
		if err != nil {
			return nil, err
		}
		if bytes.Equal(base, next) {
			continue
		}
		local, err := readSiteFile(r.dir, name)
		if err != nil {
			return nil, err
		}
		if local == nil && base != nil && (name == "README.md" || name == ".env.example" || strings.HasSuffix(name, "_test.go")) {
			continue
		}
		merged, err := mergeFeature(ctx, name, local, base, next)
		if err != nil {
			if name == "README.md" {
				r.say("keeping the customized README.md, review feature instructions there")
				continue
			}
			conflicts = append(conflicts, err)
			continue
		}

		if !sameFileData(merged, local) {
			changes = append(changes, featureEdit{name, local, merged})
		}
	}
	return changes, errors.Join(conflicts...)
}

// Sites that use different wiring can own the relevant templates. Using
// .keel suffixes keeps those sources out of Go and templ generation.
func loadSiteTemplates(dir string, templates map[string][]byte) error {
	root := filepath.Join(dir, "keel", "features")
	if _, err := os.Stat(root); errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !d.Type().IsRegular() || !strings.HasSuffix(path, ".keel") {
			return nil
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		name := strings.TrimSuffix(filepath.ToSlash(rel), ".keel")
		ext := filepath.Ext(name)
		if !fs.ValidPath(name) || strings.HasSuffix(name, "_templ.go") ||
			!(ext == ".go" || ext == ".templ" || ext == ".css" || ext == ".js" || name == "README.md" || name == ".env.example") {
			return fmt.Errorf("unsupported feature template %s", rel)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		templates[name] = bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n"))
		return nil
	})
}
