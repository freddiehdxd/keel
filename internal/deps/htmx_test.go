package deps

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// The Content Security Policy forbids eval. Three htmx features need it:
// hx-on handlers, "js:" values and hx-trigger filters in square brackets.
// Templates must not use them; behaviour that needs script goes in a web
// component in its own file.
var evalFeatures = []struct {
	name    string
	pattern *regexp.Regexp
}{
	{"an hx-on handler", regexp.MustCompile(`(?i)\b(data-)?hx-on[:\-\w]*\s*=`)},
	{`a "js:" value`, regexp.MustCompile(`(?i)\b(data-)?hx-[a-z-]+\s*=\s*["']\s*(js|javascript):`)},
	{"an hx-trigger filter in square brackets", regexp.MustCompile(`(?i)\b(data-)?hx-trigger\s*=\s*("[^"]*\[|'[^']*\[)`)},
}

func TestEvalFeaturePatterns(t *testing.T) {
	bad := []string{
		`<button hx-on:click="alert(1)">`, `<form hx-on::after-request="this.reset()">`, `<div data-hx-on-click="x()">`,
		`<div hx-vals="js:{a: 1}">`, `<div hx-confirm='javascript:ask()'>`,
		`<input hx-trigger="keyup[ctrlKey]">`, `<input hx-trigger='click[shiftKey], load'>`,
	}
	for _, line := range bad {
		found := false
		for _, f := range evalFeatures {
			if f.pattern.MatchString(line) {
				found = true
			}
		}
		if !found {
			t.Errorf("not detected: %s", line)
		}
	}
	good := []string{
		`<button hx-get="/x" hx-target="#y" hx-swap="innerHTML">`, `<input hx-trigger="keyup changed delay:300ms">`,
		`<div hx-vals='{"a": 1}'>`, `<a href="/phonon">`, `<div class="[&>p]:mt-2" hx-get="/x">`,
	}
	for _, line := range good {
		for _, f := range evalFeatures {
			if f.pattern.MatchString(line) {
				t.Errorf("false alarm (%s): %s", f.name, line)
			}
		}
	}
}

func TestTemplatesUseNoEvalFeatures(t *testing.T) {
	root := repoRoot(t)
	checked := 0
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if path != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "bin" || d.Name() == "vendor") {
				return filepath.SkipDir
			}
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".templ") {
			return nil
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		checked++
		for n, line := range strings.Split(string(data), "\n") {
			for _, f := range evalFeatures {
				if f.pattern.MatchString(line) {
					rel, _ := filepath.Rel(root, path)
					t.Errorf("%s:%d uses %s, which needs eval and is blocked by the Content Security Policy", filepath.ToSlash(rel), n+1, f.name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if checked == 0 {
		t.Fatal("no templates were found; the check did not run")
	}
}
