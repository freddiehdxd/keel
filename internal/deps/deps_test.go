// Package deps holds the tests that guard Keel's dependency tree. A small,
// auditable tree is the reason Keel exists, so these tests fail the build
// when it grows without a decision.
package deps

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/devkit"
	"github.com/freddiehdxd/keel/ui"
)

// approved lists the module path prefixes that may be direct dependencies.
// Adding to this list needs the owner's yes.
var approved = []string{
	"github.com/go-chi/chi/",
	"github.com/a-h/templ",
	"github.com/jackc/pgx/v5",
	"github.com/redis/go-redis/",
	"github.com/aws/aws-sdk-go-v2",
	"github.com/stripe/stripe-go/",
	"golang.org/x/crypto",
	"golang.org/x/oauth2",
	"golang.org/x/image",
}

// keelItself is allowed as a dependency of the example site only.
const keelItself = "github.com/freddiehdxd/keel"

func repoRoot(t *testing.T) string {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	return filepath.Join(wd, "..", "..")
}

// directRequirements returns the module paths a go.mod requires directly.
func directRequirements(t *testing.T, gomod string) []string {
	t.Helper()
	data, err := os.ReadFile(gomod)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	inBlock := false
	for _, line := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case line == "require (":
			inBlock = true
			continue
		case inBlock && line == ")":
			inBlock = false
			continue
		case strings.HasPrefix(line, "require ") && !strings.HasSuffix(line, "("):
			line = strings.TrimPrefix(line, "require ")
		case !inBlock:
			continue
		}
		if line == "" || strings.HasPrefix(line, "//") || strings.HasSuffix(line, "// indirect") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) >= 2 {
			out = append(out, fields[0])
		}
	}
	return out
}

func isApproved(module string) bool {
	for _, prefix := range approved {
		if module == strings.TrimSuffix(prefix, "/") || strings.HasPrefix(module, prefix) {
			return true
		}
	}
	return false
}

func TestOnlyApprovedDirectDependencies(t *testing.T) {
	root := repoRoot(t)
	for _, c := range []struct {
		gomod     string
		allowKeel bool
	}{
		{filepath.Join(root, "go.mod"), false},
		{filepath.Join(root, "example", "go.mod"), true},
	} {
		reqs := directRequirements(t, c.gomod)
		if len(reqs) == 0 {
			t.Errorf("%s: no direct requirements were found; the parser may be broken", c.gomod)
		}
		for _, module := range reqs {
			if c.allowKeel && module == keelItself {
				continue
			}
			if !isApproved(module) {
				t.Errorf("%s requires %s, which is not on the approved dependency list.\nAsk the owner before adding a dependency; if it is approved, add it to this test and to DEPENDENCIES.md.", c.gomod, module)
			}
		}
	}
}

func TestApprovalIsNotFooledByLookalikes(t *testing.T) {
	for _, module := range []string{
		"github.com/a-h/templ", "github.com/jackc/pgx/v5", "github.com/go-chi/chi/v5",
		"github.com/aws/aws-sdk-go-v2/service/s3", "github.com/stripe/stripe-go/v87", "golang.org/x/crypto",
	} {
		if !isApproved(module) {
			t.Errorf("%s should be approved", module)
		}
	}
	for _, module := range []string{
		"github.com/go-chi/chimera", "github.com/fsnotify/fsnotify", "github.com/joho/godotenv",
		"github.com/stretchr/testify", "golang.org/x/net", "github.com/jackc/pgx/v4",
	} {
		if isApproved(module) {
			t.Errorf("%s must not be approved", module)
		}
	}
}

// The dev runner downloads and runs tools, and config handles secrets. Both
// stay on the standard library so there is nothing else to audit in them.
func TestDevkitAndConfigAreStdlibOnly(t *testing.T) {
	root := repoRoot(t)
	cmd := exec.Command("go", "list", "-deps", "-f", "{{if not .Standard}}{{.ImportPath}}{{end}}", "./devkit", "./config")
	cmd.Dir = root
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("go list: %v\n%s", err, out)
	}
	allowed := map[string]bool{
		"github.com/freddiehdxd/keel/devkit": true,
		"github.com/freddiehdxd/keel/config": true,
	}
	seen := 0
	for _, pkg := range strings.Fields(string(out)) {
		seen++
		if !allowed[pkg] {
			t.Errorf("devkit or config imports %s; they may only import the standard library", pkg)
		}
	}
	if seen == 0 {
		t.Error("go list returned nothing; the check did not run")
	}
}

// DEPENDENCIES.md is what the owner audits, so it must name every direct
// dependency and the exact pinned tool versions.
func TestDependenciesDocIsCurrent(t *testing.T) {
	root := repoRoot(t)
	data, err := os.ReadFile(filepath.Join(root, "DEPENDENCIES.md"))
	if err != nil {
		t.Fatal(err)
	}
	doc := string(data)
	for _, gomod := range []string{filepath.Join(root, "go.mod"), filepath.Join(root, "example", "go.mod")} {
		for _, module := range directRequirements(t, gomod) {
			if !strings.Contains(doc, "`"+module+"`") {
				t.Errorf("DEPENDENCIES.md does not list %s (required by %s)", module, gomod)
			}
		}
	}
	for what, value := range map[string]string{
		"the Tailwind version":    devkit.TailwindVersion,
		"the govulncheck version": devkit.GovulncheckVersion,
		"the htmx version":        ui.HTMXVersion,
		"the htmx SHA-256":        ui.HTMXSHA256,
		"the htmx source URL":     ui.HTMXSource,
	} {
		if !strings.Contains(doc, value) {
			t.Errorf("DEPENDENCIES.md does not mention %s (%s)", what, value)
		}
	}
}
