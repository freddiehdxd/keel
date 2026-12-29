package devkit

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"strings"
)

// A missing file is nil. An empty file is a non-nil, zero-length slice.
type featureEdit struct {
	name          string
	before, after []byte
}

func readSiteFile(dir, name string) ([]byte, error) {
	local, err := filepath.Localize(name)
	if err != nil || local == "." {
		return nil, fmt.Errorf("invalid site path %q", name)
	}
	dir = filepath.Clean(dir)
	path := filepath.Join(dir, local)
	for p := path; p != dir; p = filepath.Dir(p) {
		info, err := os.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if info.Mode()&os.ModeSymlink != 0 || p == path && !info.Mode().IsRegular() {
			return nil, fmt.Errorf("refusing to change %s through a link or special file", name)
		}
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

func omitFeatureDir(name string) bool {
	return strings.HasPrefix(name, ".") || name == "node_modules" || name == "bin" || name == "vendor"
}

// A sibling preserves the meaning of relative ../ replacements. Never copy
// credentials, build caches, uploads or a second copy of the working tree.
func copyFeatureSite(src, dest string) error {
	return filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == src {
			return nil
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dest, rel)
		if d.IsDir() {
			if omitFeatureDir(d.Name()) || filepath.ToSlash(rel) == "public/uploads" || filepath.ToSlash(rel) == "deploy/out" {
				return filepath.SkipDir
			}
			return os.Mkdir(target, 0755)
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".env") && d.Name() != ".env.example" || d.Name() == "deploy.env" || d.Name() == "go.work" || d.Name() == "go.work.sum" {
			return nil
		}
		in, err := os.Open(path)
		if err != nil {
			return err
		}
		defer in.Close()
		info, err := in.Stat()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, info.Mode().Perm()|0600)
		if err != nil {
			return err
		}
		_, err = io.Copy(out, in)
		return errors.Join(err, out.Close())
	})
}

func writeFeatureFile(dir, name string, data []byte) error {
	path := filepath.Join(dir, name)
	if data == nil {
		return os.Remove(path)
	}
	mode := fs.FileMode(0644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".keel-edit-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(data)
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if err = os.Chmod(f.Name(), mode); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func sameFileData(a, b []byte) bool { return (a == nil) == (b == nil) && bytes.Equal(a, b) }

// Check the original before each write. Roll back earlier writes if a
// later file changed during validation or could not be installed.
func applyFeatures(dir string, changes []featureEdit) (err error) {
	done := 0
	defer func() {
		if err == nil {
			return
		}
		for i := done - 1; i >= 0; i-- {
			c := changes[i]
			current, e := readSiteFile(dir, c.name)
			if e == nil && !sameFileData(current, c.after) {
				e = fmt.Errorf("%s changed during rollback", c.name)
			}
			if e == nil {
				e = writeFeatureFile(dir, c.name, c.before)
			}
			err = errors.Join(err, e)
		}
	}()
	for _, c := range changes {
		current, e := readSiteFile(dir, c.name)
		if e != nil {
			return e
		}
		if !sameFileData(current, c.before) {
			return fmt.Errorf("%s changed during validation, run the command again", c.name)
		}
		if e = writeFeatureFile(dir, c.name, c.after); e != nil {
			return e
		}
		done++
	}
	return nil
}

func (r *runner) changeFeatures(ctx context.Context, before, after map[string]bool, dry bool) error {
	dir, err := filepath.Abs(r.dir)
	if err != nil {
		return err
	}
	site := *r
	site.dir = dir
	changes, err := site.planFeatures(ctx, before, after)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return errors.New("no matching feature wiring found in this site")
	}
	for _, c := range changes {
		op := "update"
		if c.before == nil {
			op = "create"
		} else if c.after == nil {
			op = "delete"
		}
		r.say("%s %s", op, c.name)
	}
	if dry {
		r.say("dry run: no files written. Applying also runs go mod tidy and tests in a temporary copy.")
		return nil
	}
	changes, err = generatedChanges(ctx, dir, changes)
	if err != nil {
		return err
	}
	stage, err := os.MkdirTemp(filepath.Dir(dir), ".keel-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := copyFeatureSite(dir, stage); err != nil {
		return err
	}
	if err := applyFeatures(stage, changes); err != nil {
		return err
	}
	actual, err := siteFeatures(stage)
	if err != nil {
		return err
	}
	if !maps.Equal(actual, after) {
		return fmt.Errorf("the staged site still imports %s, expected %s. Check custom code that depends on the changed features", piecesText(actual), piecesText(after))
	}
	// Only these files may be updated by module resolution. Take their
	// originals before running any project code in the staging directory.
	for _, name := range []string{"go.mod", "go.sum"} {
		orig, err := readSiteFile(dir, name)
		if err != nil {
			return err
		}
		staged, err := readSiteFile(stage, name)
		if err != nil {
			return err
		}
		if !sameFileData(staged, orig) {
			return fmt.Errorf("%s changed during staging", name)
		}
		changes = append(changes, featureEdit{name: name, before: orig})
	}
	r.say("checking the temporary copy")
	env := append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if err := r.run(ctx, stage, env, "go", "mod", "tidy"); err != nil {
		return err
	}
	for i := len(changes) - 2; i < len(changes); i++ {
		c := &changes[i]
		c.after, err = readSiteFile(stage, c.name)
		if err != nil {
			return err
		}
	}
	// Run with the site's local test service URLs, never its live settings.
	dotenv, err := loadEnvFile(dir)
	if err != nil {
		return err
	}
	for key := range dotenv {
		if !strings.HasPrefix(key, "KEEL_TEST_") {
			delete(dotenv, key)
		}
	}
	testEnv := childEnv(dotenv, map[string]string{"KEEL_ENV": "test", "GOWORK": "off", "GOFLAGS": "-mod=readonly"})
	if err := r.vetAndTest(ctx, stage, testEnv, nil); err != nil {
		return fmt.Errorf("validation failed, original site unchanged: %w", err)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	var edited []featureEdit
	for _, c := range changes {
		if !sameFileData(c.before, c.after) {
			edited = append(edited, c)
		}
	}
	if err := applyFeatures(dir, edited); err != nil {
		return err
	}
	r.say("updated %d files. Review settings and run migrations for newly added features. No database changes were made by the feature command.", len(edited))
	return nil
}
