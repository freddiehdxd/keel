package devkit

import (
	"bytes"
	"context"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestTheStarterIsExportedWithoutLocalFiles(t *testing.T) {
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "new-site")
	files := map[string]string{
		"go.mod": "module github.com/freddiehdxd/keel-starter\n\ngo 1.27.0\n\nrequire (\n\tgithub.com/a-h/templ v0.3.1118\n\tgithub.com/freddiehdxd/keel v0.0.0\n)\n\n" +
			"// The example site lives inside the Keel repo.\n// This line is removed on export.\nreplace github.com/freddiehdxd/keel => ../\n",
		"go.sum":                     "old sums\n",
		".env":                       "DATABASE_URL=secret\n",
		".env.example":               "DATABASE_URL=\n",
		".gitignore":                 ".env\n",
		"cmd/server/main.go":         "package main\n",
		".keel/mail/1.eml":           "a captured email\n",
		"bin/site.exe":               "binary\n",
		"deploy/deploy.env":          "DEPLOY_HOST=me@server\n",
		"deploy/deploy.env.example":  "DEPLOY_HOST=\n",
		"deploy/out/site.conf":       "rendered\n",
		"assets/static/css/site.css": "built css\n",
		"assets/css/site.css":        "source css\n",
		".github/workflows/ci.yml":   "name: CI\n",
		"blank/README.md":            "the blank starter's readme\n",
		"blank/internal/site/a.go":   "package site\n",
	}
	for name, body := range files {
		path := filepath.Join(src, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	if err := exportStarter(src, dest, "v0.1.0", nil, false, nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go.mod", ".env.example", ".gitignore", "cmd/server/main.go", "deploy/deploy.env.example", "assets/css/site.css", ".github/workflows/ci.yml"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s was not exported", want)
		}
	}
	for _, never := range []string{".env", ".keel", "bin", "deploy/deploy.env", "deploy/out", "assets/static/css/site.css", "go.sum", "blank", "internal/site/a.go"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(never))); err == nil {
			t.Errorf("%s was exported; it belongs to one machine", never)
		}
	}
	mod, _ := os.ReadFile(filepath.Join(dest, "go.mod"))
	if !strings.Contains(string(mod), "\tgithub.com/freddiehdxd/keel v0.1.0\n") || strings.Contains(string(mod), "replace") || strings.Contains(string(mod), "removed on export") {
		t.Errorf("go.mod after the export:\n%s", mod)
	}
	// With a list of tracked files, anything else in the folder stays behind.
	os.WriteFile(filepath.Join(src, "private.key"), []byte("secret\n"), 0o600)
	second := filepath.Join(t.TempDir(), "second")
	if err := exportStarter(src, second, "v0.1.0", map[string]bool{"go.mod": true, "cmd/server/main.go": true}, false, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(second, "private.key")); err == nil {
		t.Error("a file git does not track was exported")
	}
	if _, err := os.Stat(filepath.Join(second, "cmd", "server", "main.go")); err != nil {
		t.Error("a tracked file was not exported")
	}
	// A folder that already holds something is left alone.
	if err := exportStarter(src, dest, "v0.1.0", nil, false, nil); err == nil {
		t.Error("exported over a folder that is not empty")
	}
}

func TestStarterRefusesToOmitAnUntrackedMigration(t *testing.T) {
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "site")
	if err := os.Mkdir(filepath.Join(src, "migrations"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "migrations", "0004_more.sql"), []byte("select 1;"), 0644); err != nil {
		t.Fatal(err)
	}
	err := exportStarter(src, dest, starterVersion, map[string]bool{"go.mod": true}, false, nil)
	if err == nil || !strings.Contains(err.Error(), "0004_more.sql") {
		t.Fatalf("untracked migration: %v", err)
	}
	if _, err := os.Stat(dest); !os.IsNotExist(err) {
		t.Fatal("a partial starter was left behind")
	}
}

func TestTheRealExampleCanBeExported(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "site")
	tracked, err := trackedFiles(context.Background(), "..", "example")
	if err != nil {
		t.Skip("git is not available here: ", err)
	}
	if tracked[".env"] || !tracked["go.mod"] {
		t.Fatalf("the list of tracked files is wrong: .env %v, go.mod %v", tracked[".env"], tracked["go.mod"])
	}
	r := runner{dir: "..", stdout: io.Discard, stderr: io.Discard}
	if err := r.cmdStarter(t.Context(), []string{"--tidy=false", dest}); err != nil {
		t.Fatal(err)
	}
	mod, err := os.ReadFile(filepath.Join(dest, "go.mod"))
	if err != nil || !strings.Contains(string(mod), KeelModule+" "+starterVersion+"\n") || strings.Contains(string(mod), "=> ../") {
		t.Fatalf("the example's go.mod was not rewritten: %v\n%s", err, mod)
	}
	for _, want := range []string{"README.md", "LICENSE", "cmd/server/main.go", "deploy/nginx/site.conf", "deploy/systemd/site.service", ".env.example", ".github/workflows/ci.yml", "migrations/0003_video_files.sql",
		".claude/skills/keel/SKILL.md",
		"migrations/0004_projects.sql", "internal/site/dashboard.go", "internal/site/dashboard.templ",
		"internal/site/dashboard_templ.go", "assets/css/dashboard.css", "assets/static/dashboard.js",
	} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(want))); err != nil {
			t.Errorf("the export lacks %s", want)
		}
	}
	if _, err := os.Stat(filepath.Join(dest, ".env")); err == nil {
		t.Error("the developer's .env was exported")
	}
	if _, err := os.Stat(filepath.Join(dest, blankDir)); err == nil {
		t.Error("the blank starter's folder was exported with the demo site")
	}
}

// writeTree writes files, named with forward slashes, under root.
func writeTree(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, body := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

// exists reports whether root has the file or folder name.
func exists(root, name string) bool {
	_, err := os.Stat(filepath.Join(root, filepath.FromSlash(name)))
	return err == nil
}

// blankExample is a small example site with a blank folder: every file the
// blank starter shares, some of the demo's, and the blank starter's own.
func blankExample() map[string]string {
	files := map[string]string{
		"go.mod": "module github.com/freddiehdxd/keel-starter\n\ngo 1.27.0\n\nrequire (\n\tgithub.com/freddiehdxd/keel v0.0.0\n)\n\n" +
			"// Removed on export.\nreplace github.com/freddiehdxd/keel => ../\n",
		"go.sum": "old sums\n",
		// The demo site.
		"README.md":                     "the demo's readme\n",
		".env.example":                  "FFMPEG_PATH=\n",
		"internal/site/site.go":         "package site // the demo\n",
		"internal/site/videos.go":       "package site\n",
		"migrations/0001_greetings.sql": "create table greetings ();\n",
		"migrations/embed.go":           "package migrations // *.sql\n",
		"assets/css/dashboard.css":      ".chart {}\n",
		"assets/static/dashboard.js":    "chart()\n",
		"cmd/server/e2e_test.go":        "package main\n",
		"assets/static/css/site.css":    "built css\n",
		".env":                          "DATABASE_URL=secret\n",
		"deploy/deploy.env":             "DEPLOY_HOST=me@server\n",
		// The blank starter's own files.
		"blank/README.md":                   "the blank readme\n",
		"blank/.env.example":                "PORT=8080\n",
		"blank/.env":                        "DATABASE_URL=secret\n",
		"blank/internal/site/site.go":       "package site // blank\n",
		"blank/internal/site/home.templ":    "package site\n",
		"blank/internal/site/home_templ.go": "package site\n\nvar where = templ.Error{FileName: `blank/internal/site/home.templ`, Line: 1}\n",
		"blank/migrations/embed.go":         "package migrations // *\n",
		"blank/assets/css/site.css":         "@import \"./theme.css\";\n",
	}
	// What both starters share.
	folders := map[string]bool{".claude": true, ".github": true, "assets/static/fonts": true, "cmd/dev": true, "deploy": true}
	for _, name := range blankShared {
		switch {
		case name == "go.mod":
		case folders[name]:
			files[name+"/inside.txt"] = "shared " + name + "\n"
		default:
			files[name] = "shared " + name + "\n"
		}
	}
	return files
}

func TestTheBlankStarterIsTheSharedFilesUnderItsOwn(t *testing.T) {
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "new-site")
	writeTree(t, src, blankExample())
	if err := exportStarter(src, dest, "v0.1.0", nil, true, allPieces()); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"go.mod", "LICENSE", "compose.yaml", ".gitignore", ".gitattributes", ".github/inside.txt", ".claude/inside.txt",
		"cmd/server/main.go", "cmd/dev/inside.txt", "deploy/inside.txt", "assets/embed.go", "assets/static/fonts/inside.txt",
		"README.md", ".env.example", "internal/site/site.go", "internal/site/home.templ", "internal/site/home_templ.go",
		"migrations/embed.go", "assets/css/site.css",
	} {
		if !exists(dest, want) {
			t.Errorf("the blank export lacks %s", want)
		}
	}
	for _, never := range []string{
		"blank", "internal/site/videos.go", "migrations/0001_greetings.sql", "assets/css/dashboard.css",
		"assets/static/dashboard.js", "cmd/server/e2e_test.go", ".env", "deploy/deploy.env", "assets/static/css/site.css", "go.sum",
	} {
		if exists(dest, never) {
			t.Errorf("the blank export has %s", never)
		}
	}
	// Where the demo and the blank starter both have a file, the blank one wins.
	for name, want := range map[string]string{
		"README.md":             "the blank readme\n",
		".env.example":          "PORT=8080\n",
		"internal/site/site.go": "package site // blank\n",
		"migrations/embed.go":   "package migrations // *\n",
		"assets/css/site.css":   "@import \"./theme.css\";\n",
	} {
		if got, _ := os.ReadFile(filepath.Join(dest, filepath.FromSlash(name))); string(got) != want {
			t.Errorf("%s in the blank export is %q, want %q", name, got, want)
		}
	}
	// The generated code names its template where it now is.
	if got, _ := os.ReadFile(filepath.Join(dest, "internal", "site", "home_templ.go")); !strings.Contains(string(got), "FileName: `internal/site/home.templ`") {
		t.Errorf("the generated code still points into the blank folder:\n%s", got)
	}
	mod, _ := os.ReadFile(filepath.Join(dest, "go.mod"))
	if !strings.Contains(string(mod), "github.com/freddiehdxd/keel v0.1.0\n") || strings.Contains(string(mod), "replace") {
		t.Errorf("go.mod after the blank export:\n%s", mod)
	}

	// With a list of tracked files, the rest of the blank folder stays behind.
	second := filepath.Join(t.TempDir(), "second")
	tracked := map[string]bool{"go.mod": true, "LICENSE": true, "blank/internal/site/site.go": true, "internal/site/site.go": true}
	if err := exportStarter(src, second, "v0.1.0", tracked, true, allPieces()); err != nil {
		t.Fatal(err)
	}
	if !exists(second, "internal/site/site.go") || !exists(second, "LICENSE") || exists(second, "README.md") || exists(second, "compose.yaml") {
		t.Error("the blank export did not follow the list of tracked files")
	}
}

func TestTheBlankStarterIsRefusedBeforeAnythingIsWritten(t *testing.T) {
	// A shared file the example no longer has.
	src, dest := t.TempDir(), filepath.Join(t.TempDir(), "site")
	files := blankExample()
	delete(files, "cmd/server/main.go")
	writeTree(t, src, files)
	if err := exportStarter(src, dest, "v0.1.0", nil, true, allPieces()); err == nil || !strings.Contains(err.Error(), "cmd/server/main.go") {
		t.Fatalf("a missing shared file: %v", err)
	}
	if exists(dest, "") {
		t.Fatal("a partial blank starter was left behind")
	}
	// An example with no blank folder.
	src = t.TempDir()
	files = blankExample()
	for name := range files {
		if strings.HasPrefix(name, blankDir+"/") {
			delete(files, name)
		}
	}
	writeTree(t, src, files)
	if err := exportStarter(src, dest, "v0.1.0", nil, true, allPieces()); err == nil || exists(dest, "") {
		t.Fatalf("an example with no blank folder: %v", err)
	}
	// A migration of the blank starter that git does not track.
	src = t.TempDir()
	files = blankExample()
	files["blank/migrations/0001_first.sql"] = "select 1;\n"
	writeTree(t, src, files)
	err := exportStarter(src, dest, "v0.1.0", map[string]bool{"go.mod": true}, true, allPieces())
	if err == nil || !strings.Contains(err.Error(), "0001_first.sql") || exists(dest, "") {
		t.Fatalf("an untracked migration of the blank starter: %v", err)
	}
}

// exportRealBlank exports the blank starter from this checkout with the
// pieces named, without fetching anything.
func exportRealBlank(t *testing.T, pieces string) string {
	t.Helper()
	if _, err := trackedFiles(context.Background(), "..", "example"); err != nil {
		t.Skip("git is not available here: ", err)
	}
	dest := filepath.Join(t.TempDir(), "site")
	r := runner{dir: "..", stdout: io.Discard, stderr: io.Discard}
	if err := r.cmdStarter(t.Context(), []string{"--blank", "--with", pieces, "--tidy=false", dest}); err != nil {
		t.Fatal(err)
	}
	return dest
}

func TestTheRealBlankStarterHasNoDemoSite(t *testing.T) {
	dest := exportRealBlank(t, "all")
	for _, want := range []string{
		"README.md", "LICENSE", ".env.example", ".gitignore", ".github/workflows/ci.yml", "compose.yaml", "go.mod",
		".claude/skills/keel/SKILL.md",
		"cmd/server/main.go", "cmd/server/seed_dev.go", "cmd/server/seed_off.go", "cmd/dev/main.go",
		"deploy/README.md", "deploy/nginx/site.conf", "deploy/systemd/site.service",
		"internal/site/site.go", "internal/site/handlers.go", "internal/site/messages.go", "internal/site/site_test.go",
		"internal/site/home.templ", "internal/site/home_templ.go", "internal/site/legal.templ", "internal/site/legal_templ.go",
		"internal/site/cookies.templ", "internal/site/cookies_templ.go", "internal/site/refunds.templ", "internal/site/refunds_templ.go",
		"migrations/embed.go", "assets/embed.go", "assets/css/site.css", "assets/css/theme.css",
		"assets/static/logo.svg", "assets/static/favicon.svg", "assets/static/fonts/inter-latin-wght-normal.woff2",
	} {
		if !exists(dest, want) {
			t.Errorf("the blank export lacks %s", want)
		}
	}
	for _, never := range []string{
		blankDir, ".env", "go.sum", "cmd/server/e2e_test.go",
		"internal/site/dashboard.go", "internal/site/videos.go", "internal/site/workspace.go",
		"assets/css/dashboard.css", "assets/static/dashboard.js", "assets/static/horizon.svg", "assets/static/icons",
	} {
		if exists(dest, never) {
			t.Errorf("the blank export has %s, which belongs to the demo site", never)
		}
	}
	if found, _ := filepath.Glob(filepath.Join(dest, "migrations", "*.sql")); len(found) > 0 {
		t.Errorf("the blank export has the demo's tables: %v", found)
	}
	readme, _ := os.ReadFile(filepath.Join(dest, "README.md"))
	if !strings.HasPrefix(string(readme), "# Keel blank starter") {
		t.Error("the blank export has the demo's README")
	}
	mod, err := os.ReadFile(filepath.Join(dest, "go.mod"))
	if err != nil || !strings.Contains(string(mod), KeelModule+" "+starterVersion+"\n") || strings.Contains(string(mod), "=> ../") {
		t.Fatalf("the blank export's go.mod was not rewritten: %v\n%s", err, mod)
	}
	// Nothing in the site's code is left over from the demo, and none of it
	// still says it lives in the blank folder.
	demo := regexp.MustCompile(`(?i)greeting|video|workspace|/members|/projects|dashboard\.(css|js)|` + "`" + blankDir + `/`)
	err = filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dest, path)
		rel = filepath.ToSlash(rel)
		if !strings.HasPrefix(rel, "internal/") && !strings.HasPrefix(rel, "assets/css/") && !strings.HasPrefix(rel, "migrations/") {
			return nil
		}
		if strings.HasSuffix(rel, "_test.go") {
			return nil // the tests name the demo's pages to check they are gone
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if found := demo.Find(data); found != nil {
			t.Errorf("%s mentions %q", rel, found)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

// The blank starter's settings file is the example's without the demo's
// settings. Every other setting is explained in both.
func TestTheBlankStarterExplainsTheSameSettings(t *testing.T) {
	setting := regexp.MustCompile(`(?m)^#? ?([A-Z][A-Z0-9_]+)=`)
	names := func(path string) map[string]bool {
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		out := map[string]bool{}
		for _, m := range setting.FindAllStringSubmatch(string(data), -1) {
			out[m[1]] = true
		}
		return out
	}
	example := names(filepath.Join("..", "example", ".env.example"))
	blank := names(filepath.Join("..", "example", blankDir, ".env.example"))
	demoOnly := map[string]bool{"FFMPEG_PATH": true, "FFPROBE_PATH": true, "STRIPE_PRICE_PRO_MONTHLY": true, "STRIPE_PRICE_PRO_YEARLY": true}
	for name := range example {
		if !blank[name] && !demoOnly[name] {
			t.Errorf("%s is explained in example/.env.example but not in example/%s/.env.example", name, blankDir)
		}
	}
	for name := range blank {
		if !example[name] || demoOnly[name] {
			t.Errorf("%s is in example/%s/.env.example but is not a setting the blank starter shares with the example", name, blankDir)
		}
	}
}

// keelImport finds the Keel packages a Go file imports.
var keelImport = regexp.MustCompile(`"` + regexp.QuoteMeta(KeelModule) + `/([a-z0-9/]+)"`)

// The packages only a piece brings. A site exported without the piece must
// not import them.
var piecePackages = map[string][]string{
	"admin":    {"admin", "settings"},
	"api":      {"api", "apiweb"},
	"cookies":  {},
	"payments": {"payments", "payments/stripe", "paymentsweb"},
	"uploads":  {"storageweb"},
}

// siteImports returns the Keel packages the exported site's own code
// imports, and fails if any exported file still carries a piece marker.
func siteImports(t *testing.T, dest string) map[string]bool {
	t.Helper()
	marker := regexp.MustCompile(`keel:(` + strings.Join(starterPieces, "|") + `)\b`)
	imports := map[string]bool{}
	err := filepath.WalkDir(dest, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, _ := filepath.Rel(dest, path)
		rel = filepath.ToSlash(rel)
		if strings.HasPrefix(rel, ".claude/") || strings.HasSuffix(rel, ".woff2") {
			return nil // the skill explains the markers; fonts are not text
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if found := marker.Find(data); found != nil {
			t.Errorf("%s still has the marker %q", rel, found)
		}
		if strings.HasSuffix(rel, ".go") && (strings.HasPrefix(rel, "internal/") || strings.HasPrefix(rel, "cmd/")) {
			for _, m := range keelImport.FindAllSubmatch(data, -1) {
				imports[string(m[1])] = true
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return imports
}

func TestTheRealBlankStarterHasOnlyThePiecesAskedFor(t *testing.T) {
	// With no pieces: the core, and nothing a piece brings.
	dest := exportRealBlank(t, "")
	imports := siteImports(t, dest)
	for _, core := range []string{"auth", "authweb", "jobs", "mail/outbox", "ops", "web", "ui", "i18n"} {
		if !imports[core] {
			t.Errorf("the export with no pieces does not import %s", core)
		}
	}
	for piece, packages := range piecePackages {
		for _, pkg := range packages {
			if imports[pkg] {
				t.Errorf("the export with no pieces imports %s, which belongs to %s", pkg, piece)
			}
		}
	}
	for file := range pieceFiles {
		if exists(dest, file) {
			t.Errorf("the export with no pieces has %s", file)
		}
	}
	for _, want := range []string{"internal/site/site.go", "internal/site/home_templ.go", "internal/site/legal.templ", "cmd/server/main.go", "README.md", ".env.example"} {
		if !exists(dest, want) {
			t.Errorf("the export with no pieces lacks %s", want)
		}
	}
	server, _ := os.ReadFile(filepath.Join(dest, "cmd", "server", "main.go"))
	if bytes.Contains(server, []byte(`case "make-admin"`)) || bytes.Contains(server, []byte(`case "check-storage"`)) || !bytes.Contains(server, []byte(`case "backup", "restore-check"`)) {
		t.Error("the server of the export with no pieces has the wrong commands")
	}
	settings, _ := os.ReadFile(filepath.Join(dest, ".env.example"))
	if bytes.Contains(settings, []byte("STRIPE_SECRET_KEY")) || bytes.Contains(settings, []byte("STORAGE_DRIVER")) || !bytes.Contains(settings, []byte("BACKUP_R2_BUCKET")) {
		t.Error("the settings file of the export with no pieces explains the wrong settings")
	}

	// With one piece: what that piece brings, and nothing of the others.
	for _, piece := range starterPieces {
		dest := exportRealBlank(t, piece)
		imports := siteImports(t, dest)
		for other, packages := range piecePackages {
			for _, pkg := range packages {
				if imports[pkg] != (other == piece) {
					t.Errorf("the export with %s: imports %s = %v", piece, pkg, imports[pkg])
				}
			}
		}
		for file, owner := range pieceFiles {
			if exists(dest, file) != (owner == piece) {
				t.Errorf("the export with %s: has %s = %v", piece, file, exists(dest, file))
			}
		}
	}

	// With every piece the server is the example's, as the demo has it.
	all := exportRealBlank(t, "all")
	siteImports(t, all)
	demo := filepath.Join(t.TempDir(), "demo")
	r := runner{dir: "..", stdout: io.Discard, stderr: io.Discard}
	if err := r.cmdStarter(t.Context(), []string{"--tidy=false", demo}); err != nil {
		t.Fatal(err)
	}
	siteImports(t, demo)
	a, _ := os.ReadFile(filepath.Join(all, "cmd", "server", "main.go"))
	b, _ := os.ReadFile(filepath.Join(demo, "cmd", "server", "main.go"))
	if len(a) == 0 || !bytes.Equal(a, b) || !bytes.Contains(a, []byte(`case "make-admin"`)) {
		t.Error("the server of the blank starter with every piece differs from the demo's")
	}
}

func TestThePiecesAreChosenWithTheBlankStarterOnly(t *testing.T) {
	r := runner{dir: "..", stdout: io.Discard, stderr: io.Discard}
	dest := filepath.Join(t.TempDir(), "site")
	if err := r.cmdStarter(t.Context(), []string{"--with", "admin", "--tidy=false", dest}); err == nil || !strings.Contains(err.Error(), "--blank") {
		t.Errorf("--with without --blank: %v", err)
	}
	if err := r.cmdStarter(t.Context(), []string{"--blank", "--with", "billing", "--tidy=false", dest}); err == nil || !strings.Contains(err.Error(), "billing") {
		t.Errorf("an unknown piece: %v", err)
	}
	if exists(dest, "") {
		t.Error("a refused export left a folder behind")
	}
	if usage := starterUsage(); !strings.Contains(usage, "--with") || !strings.Contains(usage, "uploads") {
		t.Errorf("the usage text does not explain the pieces:\n%s", usage)
	}
}

// buildExport vets an exported site against this checkout's Keel, with the
// example's checksums, so nothing is fetched.
func buildExport(t *testing.T, dest string, devBuildToo bool) {
	t.Helper()
	keel, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	sums, err := os.ReadFile(filepath.Join(keel, "example", "go.sum"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dest, "go.sum"), sums, 0o644); err != nil {
		t.Fatal(err)
	}
	steps := [][]string{
		{"mod", "edit", "-replace=" + KeelModule + "=" + keel},
		{"vet", "./..."},
	}
	if devBuildToo {
		steps = append(steps, []string{"vet", "-tags", "keeldev", "./..."})
	}
	env := append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	for _, args := range steps {
		cmd := exec.CommandContext(t.Context(), "go", args...)
		cmd.Dir, cmd.Env = dest, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go %s in the export: %v\n%s", strings.Join(args, " "), err, out)
		}
	}
}

// The exported blank starter must build whatever pieces it is given: its
// own site package against the files it shares with the example (the
// server command above all), with any one piece alone and with any one
// piece left out. The tests of that package run where it lives, in
// example/blank, with every piece.
func TestTheRealBlankStarterBuildsWithAnyPieces(t *testing.T) {
	if testing.Short() {
		t.Skip("builds a whole site a dozen times")
	}
	choices := map[string]bool{"": true, "all": true} // the value: vet the development build too
	for _, piece := range starterPieces {
		var others []string
		for _, other := range starterPieces {
			if other != piece {
				others = append(others, other)
			}
		}
		choices[piece] = false
		choices[strings.Join(others, ",")] = false
	}
	for pieces, devBuildToo := range choices {
		name := pieces
		if name == "" {
			name = "none"
		}
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			buildExport(t, exportRealBlank(t, pieces), devBuildToo)
		})
	}
}
