package devkit

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// repoRoot returns the Keel repository root (the parent of this package).
func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Dir(wd)
}

func sameDir(t *testing.T, a, b string) bool {
	t.Helper()
	ra, err := filepath.EvalSymlinks(a)
	if err != nil {
		t.Fatal(err)
	}
	rb, err := filepath.EvalSymlinks(b)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ra, rb)
	}
	return ra == rb
}

func TestModuleDirWorkspace(t *testing.T) {
	root := repoRoot(t)
	t.Setenv("GOWORK", filepath.Join(root, "go.work"))
	got, err := ModuleDir(context.Background(), filepath.Join(root, "example"), KeelModule)
	if err != nil {
		t.Fatal(err)
	}
	if !sameDir(t, got, root) {
		t.Fatalf("ModuleDir = %q, want %q", got, root)
	}
}

func TestModuleDirReplace(t *testing.T) {
	root := repoRoot(t)
	t.Setenv("GOWORK", "off")
	got, err := ModuleDir(context.Background(), filepath.Join(root, "example"), KeelModule)
	if err != nil {
		t.Fatal(err)
	}
	if !sameDir(t, got, root) {
		t.Fatalf("ModuleDir = %q, want %q", got, root)
	}
}

func TestModuleDirUnknownModule(t *testing.T) {
	root := repoRoot(t)
	if _, err := ModuleDir(context.Background(), filepath.Join(root, "example"), "example.com/not/required"); err == nil {
		t.Fatal("expected an error for a module that is not in the build list")
	}
}

// fakeKeel creates a directory shaped like a module cache entry, including a
// space and an @ in the path, holding one templ file and the token CSS.
func fakeKeel(t *testing.T, class string) string {
	t.Helper()
	keel := filepath.Join(t.TempDir(), "dir with space", "github.com", "freddiehdxd", "keel@v0.1.0")
	if err := os.MkdirAll(filepath.Join(keel, "ui", "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	templ := `package ui

templ Probe() {
	<div class="` + class + `">probe</div>
}
`
	write := func(rel, body string) {
		p := filepath.Join(keel, filepath.FromSlash(rel))
		if err := os.WriteFile(p, []byte(body), 0o444); err != nil {
			t.Fatal(err)
		}
	}
	write("ui/probe.templ", templ)
	write("ui/css/keel.css", ":root { --keel-probe: 1; }\n")
	// A second Keel package with markup of its own.
	if err := os.MkdirAll(filepath.Join(keel, "authweb"), 0o755); err != nil {
		t.Fatal(err)
	}
	write("authweb/screens.templ", "package authweb\n\ntempl S() {\n\t<div class=\"m-[42.42px]\">s</div>\n}\n")
	return keel
}

func TestWriteKeelCSSForwardSlashes(t *testing.T) {
	keel := fakeKeel(t, "p-4")
	site := t.TempDir()
	if err := WriteKeelCSS(site, keel); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(filepath.Join(site, ".keel", "keel.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(out)
	if strings.Contains(css, `\`) {
		t.Fatalf("generated CSS contains a backslash:\n%s", css)
	}
	want := `@source "` + filepath.ToSlash(keel) + `/ui";`
	if !strings.Contains(css, want) {
		t.Fatalf("generated CSS lacks %s:\n%s", want, css)
	}
	if !strings.Contains(css, "--keel-probe: 1") {
		t.Fatalf("generated CSS lacks Keel's token CSS:\n%s", css)
	}
}

func TestWriteKeelCSSLeavesUnchangedFileAlone(t *testing.T) {
	keel := fakeKeel(t, "p-4")
	site := t.TempDir()
	if err := WriteKeelCSS(site, keel); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(site, ".keel", "keel.css")
	before, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := WriteKeelCSS(site, keel); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	if !after.ModTime().Equal(before.ModTime()) {
		t.Fatal("unchanged file was rewritten")
	}
}

func TestCSSString(t *testing.T) {
	cases := map[string]string{
		`C:/a b/keel@v1/ui`: `"C:/a b/keel@v1/ui"`,
		`/tmp/we"ird`:       `"/tmp/we\"ird"`,
		`/tmp/back\slash`:   `"/tmp/back\\slash"`,
	}
	for in, want := range cases {
		if got := cssString(in); got != want {
			t.Errorf("cssString(%q) = %s, want %s", in, got, want)
		}
	}
}

// TestTailwindFindsClassesInModuleCacheShapedPath is the proof that a class
// used only inside Keel ends up in a site's CSS. It runs the real Tailwind
// binary, so it needs the network the first time.
func TestTailwindFindsClassesInModuleCacheShapedPath(t *testing.T) {
	if testing.Short() {
		t.Skip("runs the real Tailwind binary")
	}
	ctx := context.Background()
	keel := fakeKeel(t, "p-[13.37px]")
	site := filepath.Join(t.TempDir(), "my site")
	if err := os.MkdirAll(filepath.Join(site, "assets", "css"), 0o755); err != nil {
		t.Fatal(err)
	}
	entry := "@import \"tailwindcss\";\n@import \"../../.keel/keel.css\";\n"
	if err := os.WriteFile(filepath.Join(site, "assets", "css", "site.css"), []byte(entry), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := WriteKeelCSS(site, keel); err != nil {
		t.Fatal(err)
	}
	if err := BuildCSS(ctx, site, "assets/css/site.css", "assets/dist/site.css", false); err != nil {
		t.Fatal(err)
	}
	out, err := os.ReadFile(filepath.Join(site, "assets", "dist", "site.css"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(out), "13.37px") {
		t.Fatalf("built CSS does not contain the class used only inside Keel (%d bytes)", len(out))
	}
	if !strings.Contains(string(out), "42.42px") {
		t.Fatal("built CSS does not contain a class used only inside Keel's authweb package")
	}
	if !strings.Contains(string(out), "--keel-probe") {
		t.Fatal("built CSS does not contain Keel's token CSS")
	}
}
