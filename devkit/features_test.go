package devkit

import (
	"bytes"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFeatureSnapshot(t *testing.T) {
	data, err := blankSnapshot("..")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(data, blankFeatures) {
		t.Fatal("run go run ./cmd/dev generate in the repository root to refresh the feature snapshot")
	}
	// A blank export must be recoverable without a checkout of Keel, including
	// generated files whose paths change when they leave the blank folder.
	for _, list := range []string{"", "admin,uploads", "all"} {
		dir := exportRealBlank(t, list)
		want, _ := parsePieces(list)
		got, err := siteFeatures(dir)
		if err != nil || !maps.Equal(got, want) {
			t.Fatalf("features %q: %v %v", list, got, err)
		}
		for name, src := range featureTemplates() {
			data, err := renderFeatureFile(name, src, want, KeelModule+"-starter")
			if err != nil {
				t.Fatal(err)
			}
			local, err := readSiteFile(dir, name)
			if err != nil {
				t.Fatal(err)
			}
			if !sameFileData(data, local) {
				t.Errorf("%s in export %q differs from the snapshot", name, list)
			}
		}
	}
}

func TestFeatureCommands(t *testing.T) {
	dir := exportRealBlank(t, "admin")
	keel, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("GOWORK", "off")
	t.Setenv("GOFLAGS", "")
	cmd := exec.Command("go", "mod", "edit", "-replace="+KeelModule+"="+keel)
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%s %v", out, err)
	}
	var out bytes.Buffer
	r := runner{dir: dir, stdout: &out, stderr: &out}
	run := func(op string, args ...string) {
		t.Helper()
		out.Reset()
		if err := r.cmdFeatures(t.Context(), op, args); err != nil {
			t.Fatalf("%s %v: %v\n%s", op, args, err, out.String())
		}
	}
	name := "internal/site/site.go"
	read := func() []byte {
		b, err := readSiteFile(dir, name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	original := bytes.ReplaceAll(read(), []byte("Keel Starter"), []byte("My custom site"))
	if err := writeFeatureFile(dir, name, original); err != nil {
		t.Fatal(err)
	}
	run("features")
	if !strings.Contains(out.String(), "payments  disabled") || !strings.Contains(out.String(), "admin     enabled") {
		t.Fatal(out.String())
	}
	if err := r.cmdFeatures(t.Context(), "remove", []string{"core"}); err == nil {
		t.Fatal("accepted an unknown feature")
	}
	run("add", "payments,uploads", "--dry-run")
	if !bytes.Equal(read(), original) || exists(dir, "internal/site/refunds.templ") || exists(dir, "go.sum") {
		t.Fatal("dry run wrote files")
	}
	run("add", "uploads", "payments")
	if !bytes.Contains(read(), []byte("My custom site")) || !exists(dir, "internal/site/refunds.templ") {
		t.Fatal("customizations or new files missing")
	}
	run("add", "payments")
	if !strings.Contains(out.String(), "no changes") {
		t.Fatal(out.String())
	}
	// An app may have added its own handlers using a starter field.
	if err := writeFeatureFile(dir, "internal/site/custom.go", []byte("package site\nfunc (a *App) custom(){ _ = a.Pay }\n")); err != nil {
		t.Fatal(err)
	}
	added := read()
	if err := r.cmdFeatures(t.Context(), "remove", []string{"payments"}); err == nil || !strings.Contains(out.String(), "a.Pay") {
		t.Fatalf("custom dependency: %v %s", err, out.String())
	}
	if !bytes.Equal(added, read()) || !exists(dir, "internal/site/refunds.templ") {
		t.Fatal("failed check changed the project")
	}
	if err := os.Remove(filepath.Join(dir, "internal/site/custom.go")); err != nil {
		t.Fatal(err)
	}
	run("remove", "payments,uploads")
	if !bytes.Equal(read(), original) || exists(dir, "internal/site/refunds.templ") {
		t.Fatal("did not restore the customized original")
	}
	for _, name := range []string{"go.mod", "go.sum"} {
		data, err := readSiteFile(dir, name)
		if err != nil || bytes.Contains(data, []byte("stripe-go")) {
			t.Errorf("%s: Stripe still required, err %v", name, err)
		}
	}
	cmd = exec.Command("go", "list", "-deps", "./cmd/server")
	cmd.Dir = dir
	deps, err := cmd.CombinedOutput()
	if err != nil || !bytes.Contains(deps, []byte(KeelModule+"/admin\n")) || bytes.Contains(deps, []byte(KeelModule+"/payments")) || bytes.Contains(deps, []byte("stripe-go")) {
		t.Fatalf("unexpected admin-only dependencies: %v\n%s", err, deps)
	}
}

func TestDemoFeatureRoundTrip(t *testing.T) {
	if _, err := trackedFiles(t.Context(), "..", "example"); err != nil {
		t.Skip(err)
	}
	dir := filepath.Join(t.TempDir(), "demo")
	r := runner{dir: "..", stdout: io.Discard, stderr: io.Discard}
	if err := r.cmdStarter(t.Context(), []string{"--tidy=false", dir}); err != nil {
		t.Fatal(err)
	}
	all := allPieces()
	for mask := 0; mask < 7; mask++ {
		with := map[string]bool{"admin": true, "uploads": true}
		for i, f := range []string{"api", "cookies", "payments"} {
			if mask&(1<<i) != 0 {
				with[f] = true
			}
		}
		change := func(from, to map[string]bool) []featureEdit {
			t.Helper()
			changes, err := demoChanges(dir, KeelModule+"-starter", from, to)
			if err != nil {
				t.Fatalf("%v -> %v: %v", from, to, err)
			}
			if err := applyFeatures(dir, changes); err != nil {
				t.Fatal(err)
			}
			actual, err := siteFeatures(dir)
			if err != nil || !maps.Equal(to, actual) {
				t.Fatalf("got %v, want %v: %v", actual, to, err)
			}
			return changes
		}
		initial := change(all, with)
		site, err := readSiteFile(dir, "internal/site/site.go")
		if err != nil {
			t.Fatal(err)
		}
		for feature, route := range map[string]string{
			"api": `r.Route("/api/v1"`, "cookies": "legal.Mount(", "payments": "paymentsweb.Mount(",
		} {
			if bytes.Contains(site, []byte(route)) != with[feature] {
				t.Errorf("route %q does not match features %v", route, with)
			}
		}
		change(with, all)
		for _, c := range initial {
			data, err := readSiteFile(dir, c.name)
			if err != nil || !sameFileData(data, c.before) {
				t.Fatalf("round trip %v changed %s: %v", with, c.name, err)
			}
		}
	}
}

func TestProjectFeatureTemplate(t *testing.T) {
	dir := exportRealBlank(t, "")
	name := "internal/site/custom.go"
	custom := []byte("package site\n\n// keel:api begin\nconst apiEnabled = true\n// keel:api end\n")
	template := filepath.Join(dir, "keel", "features", name+".keel")
	if err := os.MkdirAll(filepath.Dir(template), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(template, custom, 0644); err != nil {
		t.Fatal(err)
	}
	if err := writeFeatureFile(dir, name, []byte("package site\n")); err != nil {
		t.Fatal(err)
	}
	r := runner{dir: dir, stdout: io.Discard, stderr: io.Discard}
	edits, err := r.planFeatures(t.Context(), map[string]bool{}, map[string]bool{"api": true})
	if err != nil {
		t.Fatal(err)
	}
	if len(edits) != 1 {
		t.Fatalf("expected one customized change, got %d", len(edits))
	}
	for _, c := range edits {
		if c.name == name && bytes.Contains(c.after, []byte("const apiEnabled = true")) {
			return
		}
	}
	t.Fatal("site-specific template was ignored")
}

func TestFeatureConflictsAndRollback(t *testing.T) {
	if _, err := readSiteFile(t.TempDir(), "../outside"); err == nil {
		t.Fatal("accepted a path outside the site")
	}
	if _, err := mergeFeature(t.Context(), "refunds.templ", []byte("custom"), []byte("stock"), nil); err == nil {
		t.Fatal("overwrote custom file")
	}
	dir := t.TempDir()
	if err := writeFeatureFile(dir, "existing", []byte("edited")); err != nil {
		t.Fatal(err)
	}
	err := applyFeatures(dir, []featureEdit{{"new", nil, []byte("new")}, {"existing", []byte("old"), nil}})
	if err == nil || exists(dir, "new") {
		t.Fatal("missed a concurrent edit or failed to roll back")
	}
	data, _ := readSiteFile(dir, "existing")
	if string(data) != "edited" {
		t.Fatal("clobbered a concurrent edit")
	}
}
