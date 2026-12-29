package devkit

import (
	"bytes"
	"context"
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
)

// The original demo predates the blank starter. Only change fragments we
// recognize exactly. Each section includes context on both sides so that
// insertion and removal have the same, unambiguous anchor.
//
//go:embed featuredata/demo.txt
var demoFeatures string

func demoChanges(dir, module string, before, after map[string]bool) ([]featureEdit, error) {
	if !after["admin"] || !after["uploads"] {
		return nil, errors.New("the demo workspace depends on admin for its dashboard and on uploads for member files, videos and activity. Adapt those features in keel/features first")
	}
	layout := "classic"
	if _, err := os.Stat(filepath.Join(dir, "internal", "site", "dashboard.templ")); err == nil {
		layout = "dashboard"
	}
	byName := map[string][]string{}
	for _, section := range strings.Split(strings.TrimPrefix(demoFeatures, "-- "), "\n-- ") {
		name, src, ok := strings.Cut(section, " --\n")
		name, variant, _ := strings.Cut(name, " ")
		if variant != "" && variant != layout {
			continue
		}
		if !ok || !fs.ValidPath(name) {
			return nil, errors.New("invalid demo feature template")
		}
		byName[name] = append(byName[name], strings.TrimSuffix(src, "\n"))
	}
	var changes []featureEdit
	for _, name := range slices.Sorted(maps.Keys(byName)) {
		original, err := readSiteFile(dir, name)
		if err != nil {
			return nil, err
		}
		if original == nil && (name == "README.md" || name == ".env.example") {
			continue
		}
		crlf := bytes.Contains(original, []byte("\r\n"))
		data := strings.ReplaceAll(string(original), "\r\n", "\n")
		for _, src := range byName[name] {
			t, err := template.New(name).Delims("[[%", "%]]").Parse(src)
			if err != nil {
				return nil, err
			}
			var old, next strings.Builder
			if err := t.Execute(&old, before); err != nil {
				return nil, err
			}
			if err := t.Execute(&next, after); err != nil {
				return nil, err
			}
			if old.String() == next.String() {
				continue
			}
			expand := func(s string) string { return strings.ReplaceAll(s, KeelModule+"-starter/", module+"/") }
			from, to := expand(old.String()), expand(next.String())
			if (from == "" && original != nil) || (to == "" && data != from) || (from != "" && strings.Count(data, from) != 1) {
				// Sites often replace the starter guide entirely. Never
				// rewrite unrecognized prose or let it block code changes.
				if name == "README.md" {
					continue
				}
				return nil, fmt.Errorf("%s: demo feature code has been edited or is missing. Refusing to overwrite custom code. Define this site's changes under keel/features", name)
			}
			data = strings.Replace(data, from, to, 1)
		}
		if crlf {
			data = strings.ReplaceAll(data, "\n", "\r\n")
		}
		if data == string(original) {
			continue
		}
		var result []byte
		if data != "" {
			result = []byte(data)
		}
		changes = append(changes, featureEdit{name, original, result})
	}
	return changes, nil
}

// Rebuild only changed templates with the site's own templ version. Check
// the old output first so an edited generated file cannot be overwritten.
func generatedChanges(ctx context.Context, dir string, changes []featureEdit) ([]featureEdit, error) {
	var pages []featureEdit
	for _, c := range changes {
		if strings.HasSuffix(c.name, ".templ") && c.before != nil && c.after != nil {
			pages = append(pages, c)
		}
	}
	if len(pages) == 0 {
		return changes, nil
	}
	version, err := ModuleVersion(ctx, dir, TemplModule)
	if err != nil {
		return nil, err
	}
	temp, err := os.MkdirTemp("", "keel-templ-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(temp)
	for _, pre := range []bool{true, false} {
		for _, p := range pages {
			data := p.after
			if pre {
				data = p.before
			}
			path := filepath.Join(temp, p.name)
			if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
				return nil, err
			}
			if err := os.WriteFile(path, data, 0644); err != nil {
				return nil, err
			}
		}
		cmd := exec.CommandContext(ctx, "go", "run", TemplModule+"/cmd/templ@"+version, "generate")
		cmd.Dir = temp
		cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=")
		if out, err := cmd.CombinedOutput(); err != nil {
			return nil, fmt.Errorf("templ generate: %w: %s", err, out)
		}
		for _, p := range pages {
			name := strings.TrimSuffix(p.name, ".templ") + "_templ.go"
			local, err := readSiteFile(dir, name)
			if err != nil {
				return nil, err
			}
			generated, err := os.ReadFile(filepath.Join(temp, name))
			if err != nil {
				return nil, err
			}
			if pre {
				if !bytes.Equal(bytes.ReplaceAll(local, []byte("\r\n"), []byte("\n")), generated) {
					return nil, fmt.Errorf("%s differs from its template. Review local edits and run generate", name)
				}
			} else {
				changes = append(changes, featureEdit{name, local, generated})
			}
		}
	}
	return changes, nil
}
