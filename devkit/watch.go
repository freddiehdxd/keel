package devkit

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// change says what a changed file requires. Values combine.
type change uint8

const (
	// changeGenerate: templ code must be regenerated (which then restarts).
	changeGenerate change = 1 << iota
	// changeCSS: the stylesheet must be rebuilt.
	changeCSS
	// changeRestart: the server must be rebuilt and restarted.
	changeRestart
	// changeReload: the browser should reload; nothing needs rebuilding.
	changeReload
)

// classify decides what a changed file requires. rel is the file's path
// relative to its watch root with forward slashes; cssOutput is the built
// stylesheet, which the runner writes itself and must not react to.
func classify(rel, cssOutput string) change {
	base := path.Base(rel)
	switch {
	case rel == cssOutput:
		return 0
	case strings.HasSuffix(base, "_templ.go"):
		// Written by the generator; the generate step restarts the server.
		return 0
	case base == ".env", base == "go.mod", base == "go.sum", base == "go.work":
		return changeRestart
	}
	var c change
	switch path.Ext(base) {
	case ".templ":
		// Templates hold Tailwind classes too.
		c = changeGenerate | changeCSS
	case ".go":
		// Go files can hold Tailwind class names too (component helpers).
		c = changeRestart | changeCSS
	case ".sql":
		c = changeRestart
	case ".css":
		c = changeCSS
	case ".js", ".html":
		// Tailwind scans these for class names.
		c = changeCSS
	}
	if strings.HasPrefix(rel, "assets/static/") {
		// A site's static files are read from disk in development.
		c |= changeReload
	}
	if strings.HasPrefix(rel, "ui/assets/") {
		// Keel's own static files are embedded, so they need a rebuild.
		c |= changeRestart
	}
	return c
}

// withRecovery adds a server start to what a change requires when no server
// is running, so that fixing whatever stopped it (a CSS error, for example)
// brings the site back without touching a Go file.
func withRecovery(todo change, serverRunning bool) change {
	if todo != 0 && !serverRunning {
		todo |= changeRestart
	}
	return todo
}

// watcher reports files that changed since it was last asked.
type watcher struct {
	roots  []string
	settle time.Duration
	before map[string]fileState
}

// newWatcher records the current state of roots. settle is how long files
// must stay unchanged before a batch of changes is reported.
func newWatcher(roots []string, settle time.Duration) (*watcher, error) {
	before, err := snapshot(roots)
	if err != nil {
		return nil, err
	}
	return &watcher{roots: roots, settle: settle, before: before}, nil
}

// changes returns the files that changed since the previous call. The new
// baseline is the state it just looked at, not the state after the caller has
// acted, so a file saved while the caller is rebuilding is reported by the
// next call instead of being lost.
func (w *watcher) changes() ([]string, error) {
	after, err := snapshot(w.roots)
	if err != nil {
		return nil, err
	}
	changed := diff(w.before, after)
	if len(changed) == 0 {
		return nil, nil
	}
	// Wait until the files stop changing, then report once.
	for w.settle > 0 {
		time.Sleep(w.settle)
		again, err := snapshot(w.roots)
		if err != nil {
			break
		}
		more := diff(after, again)
		after = again
		if len(more) == 0 {
			break
		}
		changed = append(changed, more...)
	}
	w.before = after
	return changed, nil
}

// fileState is what the watcher remembers about a file.
type fileState struct {
	mod  time.Time
	size int64
}

// snapshot records every watched file under roots. Hidden directories (which
// covers .git and .keel), bin, vendor and node_modules are skipped. Roots may
// overlap; each file is recorded once.
func snapshot(roots []string) (map[string]fileState, error) {
	out := map[string]fileState{}
	for _, root := range roots {
		err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				if os.IsNotExist(err) {
					return nil // removed while walking
				}
				return err
			}
			if d.IsDir() {
				if p != root && skipDir(d.Name()) {
					return filepath.SkipDir
				}
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return nil // removed while walking
			}
			out[p] = fileState{mod: info.ModTime(), size: info.Size()}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// diff returns the paths that were added, removed or modified between two
// snapshots.
func diff(before, after map[string]fileState) []string {
	var changed []string
	for p, a := range after {
		if b, ok := before[p]; !ok || !b.mod.Equal(a.mod) || b.size != a.size {
			changed = append(changed, p)
		}
	}
	for p := range before {
		if _, ok := after[p]; !ok {
			changed = append(changed, p)
		}
	}
	return changed
}

// insideDir reports whether p is inside dir (and is not dir itself).
func insideDir(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	if err != nil {
		return false
	}
	if runtime.GOOS == "windows" {
		rel = strings.ToLower(rel)
	}
	return rel != "." && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}
