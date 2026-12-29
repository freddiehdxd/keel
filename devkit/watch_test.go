package devkit

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestClassify(t *testing.T) {
	const out = "assets/static/css/site.css"
	cases := []struct {
		path string
		want change
	}{
		{"internal/site/home.templ", changeGenerate | changeCSS},
		{"internal/site/home_templ.go", 0},
		{"internal/site/handlers.go", changeRestart},
		{"migrations/0002_more.sql", changeRestart},
		{".env", changeRestart},
		{"go.mod", changeRestart},
		{"go.sum", changeRestart},
		{"assets/css/site.css", changeCSS},
		{"assets/css/theme.css", changeCSS},
		{out, 0},
		{"assets/static/logo.svg", changeReload},
		{"assets/static/js/widget.js", changeCSS | changeReload},
		{"README.md", 0},
		{"notes.txt", 0},
	}
	for _, c := range cases {
		if got := classify(c.path, out); got != c.want {
			t.Errorf("classify(%q) = %b, want %b", c.path, got, c.want)
		}
	}
}

func touch(t *testing.T, root, rel, body string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestSnapshotSkipsBuildAndHiddenDirs(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "main.go", "x")
	touch(t, root, ".env", "A=1")
	touch(t, root, "internal/a.templ", "x")
	touch(t, root, ".git/config", "x")
	touch(t, root, ".keel/keel.css", "x")
	touch(t, root, "bin/site.exe", "x")
	touch(t, root, "node_modules/x/index.js", "x")

	snap, err := snapshot([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for p := range snap {
		rel, _ := filepath.Rel(root, p)
		got = append(got, filepath.ToSlash(rel))
	}
	sort.Strings(got)
	if strings.Join(got, ",") != ".env,internal/a.templ,main.go" {
		t.Fatalf("snapshot = %v", got)
	}
}

func TestSnapshotDoesNotVisitNestedRootTwice(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "ui/base.templ", "x")
	touch(t, root, "example/main.go", "x")
	snap, err := snapshot([]string{filepath.Join(root, "example"), root})
	if err != nil {
		t.Fatal(err)
	}
	if len(snap) != 2 {
		t.Fatalf("snapshot has %d entries, want 2: %v", len(snap), snap)
	}
}

func TestDiffFindsChangedAddedAndRemovedFiles(t *testing.T) {
	root := t.TempDir()
	touch(t, root, "keep.go", "x")
	touch(t, root, "change.go", "x")
	touch(t, root, "remove.go", "x")
	before, err := snapshot([]string{root})
	if err != nil {
		t.Fatal(err)
	}

	// Make sure the modification time moves even on coarse file systems.
	later := time.Now().Add(2 * time.Second)
	touch(t, root, "change.go", "changed!")
	if err := os.Chtimes(filepath.Join(root, "change.go"), later, later); err != nil {
		t.Fatal(err)
	}
	touch(t, root, "add.go", "x")
	if err := os.Remove(filepath.Join(root, "remove.go")); err != nil {
		t.Fatal(err)
	}
	after, err := snapshot([]string{root})
	if err != nil {
		t.Fatal(err)
	}

	var got []string
	for _, p := range diff(before, after) {
		got = append(got, filepath.Base(p))
	}
	sort.Strings(got)
	if strings.Join(got, ",") != "add.go,change.go,remove.go" {
		t.Fatalf("diff = %v", got)
	}
	if len(diff(after, after)) != 0 {
		t.Fatal("diff of identical snapshots is not empty")
	}
}

func TestChildEnvProcessEnvironmentWins(t *testing.T) {
	t.Setenv("KEEL_DEVKIT_TEST_SET", "from-process")
	env := childEnv(map[string]string{
		"KEEL_DEVKIT_TEST_SET":   "from-dotenv",
		"KEEL_DEVKIT_TEST_UNSET": "from-dotenv",
	}, map[string]string{"KEEL_ENV": "development"})
	find := func(key string) string {
		val := ""
		for _, kv := range env {
			if k, v, _ := strings.Cut(kv, "="); k == key {
				val = v // the last one wins, as it does for a real process
			}
		}
		return val
	}
	if got := find("KEEL_DEVKIT_TEST_SET"); got != "from-process" {
		t.Errorf("a .env value overrode the real environment: %q", got)
	}
	if got := find("KEEL_DEVKIT_TEST_UNSET"); got != "from-dotenv" {
		t.Errorf(".env value missing: %q", got)
	}
	if got := find("KEEL_ENV"); got != "development" {
		t.Errorf("forced value missing: %q", got)
	}
}

func TestLoadEnvFile(t *testing.T) {
	dir := t.TempDir()
	got, err := loadEnvFile(dir)
	if err != nil || len(got) != 0 {
		t.Fatalf("a missing .env should be empty, got %v, %v", got, err)
	}
	touch(t, dir, ".env", "PORT=9000\nDATABASE_URL=\"postgres://u:p#w@h/db\"\n")
	got, err = loadEnvFile(dir)
	if err != nil {
		t.Fatal(err)
	}
	if got["PORT"] != "9000" || got["DATABASE_URL"] != "postgres://u:p#w@h/db" {
		t.Fatalf("got %v", got)
	}
}

func TestBinaryName(t *testing.T) {
	cases := []struct {
		name, goos, goarch string
		cross              bool
		want               string
	}{
		{"site", "windows", "amd64", false, "site.exe"},
		{"site", "linux", "amd64", false, "site"},
		{"site", "linux", "amd64", true, "site-linux-amd64"},
		{"site", "windows", "arm64", true, "site-windows-arm64.exe"},
	}
	for _, c := range cases {
		if got := binaryName(c.name, c.goos, c.goarch, c.cross); got != c.want {
			t.Errorf("binaryName(%v) = %q, want %q", c, got, c.want)
		}
	}
}

func TestInsideDir(t *testing.T) {
	root := t.TempDir()
	if !insideDir(filepath.Join(root, "pkg", "mod", "x@v1"), filepath.Join(root, "pkg", "mod")) {
		t.Error("a path under the module cache was not recognised")
	}
	if insideDir(filepath.Join(root, "pkg", "module"), filepath.Join(root, "pkg", "mod")) {
		t.Error("a sibling with the same prefix was treated as inside")
	}
	if insideDir(root, filepath.Join(root, "pkg")) {
		t.Error("a parent was treated as inside its child")
	}
}
