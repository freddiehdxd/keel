package deps

import (
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func releaseFile(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(repoRoot(t), name))
	if err != nil {
		t.Fatal(err)
	}
	return strings.ReplaceAll(string(data), "\r\n", "\n")
}

func TestStarterAndLibraryShipTheSameMITLicense(t *testing.T) {
	license := releaseFile(t, "LICENSE")
	if releaseFile(t, "example/LICENSE") != license {
		t.Error("the starter and library licenses differ")
	}
	for _, clause := range []string{"MIT License", "Copyright (c)", "Permission is hereby granted, free of charge",
		"all copies or substantial portions", "WITHOUT WARRANTY OF ANY KIND", "LIABILITY"} {
		if !strings.Contains(strings.Join(strings.Fields(license), " "), clause) {
			t.Errorf("missing MIT license clause %q", clause)
		}
	}
}

func TestPublicStarterNeedsNoGitHubCredentials(t *testing.T) {
	for _, path := range []string{"README.md", "example/README.md", "devkit/starter.go", "example/.github/workflows/ci.yml"} {
		body := releaseFile(t, path)
		for _, private := range []string{"GO" + "PRIVATE", "KEEL_" + "READ_TOKEN", "x-access-token:", "gh auth setup-git"} {
			if strings.Contains(body, private) {
				t.Errorf("%s still configures private access with %s", path, private)
			}
		}
	}
}

func TestSecurityPolicyCoversCurrentFeaturesAndPrivateReports(t *testing.T) {
	policy := releaseFile(t, "SECURITY.md")
	if strings.Contains(policy, "Not built yet: two-factor") || strings.Contains(policy, "This is a private project") {
		t.Error("security policy still contains pre-release instructions")
	}
	for _, want := range []string{"## Reporting a problem", "github.com/freddiehdxd/keel/security/advisories/new",
		"## Known limits", "storage/complete.go", "example/deploy", "auth/", "payments/", "api/"} {
		if !strings.Contains(policy, want) {
			t.Errorf("missing security policy reference %q", want)
		}
	}
}

func TestReleaseDocsOmitRetiredProvider(t *testing.T) {
	root := repoRoot(t)
	check := func(name string) {
		if strings.Contains(strings.ToLower(releaseFile(t, name)), "coin"+"plexo") {
			t.Errorf("retired provider in %s", name)
		}
	}
	for _, dir := range []string{".", "example", "example/deploy"} {
		entries, err := os.ReadDir(filepath.Join(root, dir))
		if err != nil {
			t.Fatal(err)
		}
		for _, e := range entries {
			if strings.HasSuffix(e.Name(), ".md") {
				check(filepath.Join(dir, e.Name()))
			}
		}
	}
	err := fs.WalkDir(os.DirFS(root), "docs", func(path string, d fs.DirEntry, err error) error {
		if err == nil && strings.HasSuffix(path, ".md") {
			check(path)
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestLinuxCIRequiresMediaAndBackupTools(t *testing.T) {
	for _, path := range []string{".github/workflows/ci.yml", "example/.github/workflows/ci.yml"} {
		body, _, _ := strings.Cut(releaseFile(t, path), "\n  windows:")
		setup, _, found := strings.Cut(body, "go run ./cmd/dev test")
		if !found || !strings.Contains(setup, "runs-on: ubuntu-") {
			t.Fatalf("%s lacks a Linux test job", path)
		}
		_, required, _ := strings.Cut(setup, "KEEL_TEST_REQUIRE: ")
		required, _, _ = strings.Cut(required, "\n")
		for _, service := range []string{"postgres", "redis", "ffmpeg", "pgdump"} {
			if !strings.Contains(","+required+",", ","+service+",") {
				t.Errorf("%s lets %s tests skip", path, service)
			}
		}
		for _, tool := range []string{"ffmpeg -version", "ffprobe -version", "pg_dump --version", "pg_restore --version"} {
			if !strings.Contains(setup, tool) {
				t.Errorf("%s does not check %s before testing", path, tool)
			}
		}
	}
}

func TestContributorAndIssueGuidance(t *testing.T) {
	guide := releaseFile(t, "CONTRIBUTING.md")
	for _, link := range []string{"SECURITY.md#reporting-a-problem", "LICENSE", "DEPENDENCIES.md", "CHANGELOG.md"} {
		if !strings.Contains(guide, "]("+link+")") {
			t.Errorf("contribution guide lacks link to %s", link)
		}
	}
	if !strings.Contains(guide, "go run ./cmd/dev test") || !strings.Contains(releaseFile(t, "README.md"), "](CONTRIBUTING.md)") {
		t.Error("contributors need a link from the README and test instructions")
	}
	const dir = ".github/ISSUE_TEMPLATE/"
	for _, file := range []string{"bug_report.md", "feature_request.md"} {
		body := releaseFile(t, dir+file)
		if !strings.HasPrefix(body, "---\nname: ") || !strings.Contains(body, "\nabout: ") || !strings.Contains(body, "SECURITY.md") {
			t.Errorf("incomplete issue template %s", file)
		}
	}
	if !strings.Contains(releaseFile(t, dir+"config.yml"), "SECURITY.md#reporting-a-problem") {
		t.Error("issue chooser lacks private reporting guidance")
	}
}
