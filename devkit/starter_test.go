package devkit

import (
	"context"
	"io"
	"os"
	"path/filepath"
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
	}
	for name, body := range files {
		path := filepath.Join(src, filepath.FromSlash(name))
		os.MkdirAll(filepath.Dir(path), 0o755)
		os.WriteFile(path, []byte(body), 0o644)
	}
	if err := exportStarter(src, dest, "v0.1.0", nil); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"go.mod", ".env.example", ".gitignore", "cmd/server/main.go", "deploy/deploy.env.example", "assets/css/site.css", ".github/workflows/ci.yml"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(want))); err != nil {
			t.Errorf("%s was not exported", want)
		}
	}
	for _, never := range []string{".env", ".keel", "bin", "deploy/deploy.env", "deploy/out", "assets/static/css/site.css", "go.sum"} {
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
	if err := exportStarter(src, second, "v0.1.0", map[string]bool{"go.mod": true, "cmd/server/main.go": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(second, "private.key")); err == nil {
		t.Error("a file git does not track was exported")
	}
	if _, err := os.Stat(filepath.Join(second, "cmd", "server", "main.go")); err != nil {
		t.Error("a tracked file was not exported")
	}
	// A folder that already holds something is left alone.
	if err := exportStarter(src, dest, "v0.1.0", nil); err == nil {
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
	err := exportStarter(src, dest, starterVersion, map[string]bool{"go.mod": true})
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
}

func TestStarterVersionMatchesReleaseNotesAndGuide(t *testing.T) {
	for path, want := range map[string]string{
		"README.md":      "starter --version " + starterVersion + " ",
		"example/go.mod": KeelModule + " " + starterVersion + "\n",
		"CHANGELOG.md":   "## " + starterVersion + " ",
	} {
		data, err := os.ReadFile(filepath.Join("..", path))
		if err != nil {
			t.Fatal(err)
		}
		body := strings.ReplaceAll(string(data), "\r\n", "\n")
		if path == "CHANGELOG.md" {
			// Only the newest release counts, not a historical entry.
			_, heading, _ := strings.Cut(body, "\n## ")
			heading, _, _ = strings.Cut(heading, "\n")
			body = "## " + heading + " "
		}
		if !strings.Contains(body, want) {
			t.Errorf("%s doesn't match starter version %s", path, starterVersion)
		}
	}
}
