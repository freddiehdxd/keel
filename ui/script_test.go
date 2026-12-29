package ui

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/web"
)

// Keel's own scripts are the only JavaScript Keel writes. These rules keep
// them from becoming a way around the Content Security Policy or a place
// where markup is built from strings.
func TestScriptsObeyTheRules(t *testing.T) {
	forbidden := map[string]*regexp.Regexp{
		"eval":                     regexp.MustCompile(`\beval\s*\(`),
		"new Function":             regexp.MustCompile(`\bFunction\s*\(`),
		"innerHTML":                regexp.MustCompile(`\binnerHTML\b`),
		"outerHTML":                regexp.MustCompile(`\bouterHTML\b`),
		"insertAdjacentHTML":       regexp.MustCompile(`\binsertAdjacentHTML\b`),
		"document.write":           regexp.MustCompile(`\bdocument\.write`),
		"a string timer":           regexp.MustCompile("\\bset(Timeout|Interval)\\s*\\(\\s*['\"`]"),
		"a network request":        regexp.MustCompile(`\b(fetch\s*\(|XMLHttpRequest|WebSocket|EventSource|sendBeacon)`),
		"a dynamic import":         regexp.MustCompile(`\bimport\s*\(`),
		"a script element":         regexp.MustCompile(`createElement\s*\(\s*['"]script`),
		"a style attribute string": regexp.MustCompile(`setAttribute\s*\(\s*['"]style`),
		"cookies":                  regexp.MustCompile(`\bdocument\.cookie\b`),
		"other storage":            regexp.MustCompile(`\b(sessionStorage|indexedDB|caches)\b`),
	}
	storage := regexp.MustCompile(`localStorage\.(\w+)\(([^,)]*)`)
	for _, name := range []string{"js/keel.js", "js/theme.js"} {
		data, err := fs.ReadFile(Assets, name)
		if err != nil {
			t.Fatalf("%s is not among Keel's assets: %v", name, err)
		}
		src := string(data)
		for what, re := range forbidden {
			if loc := re.FindStringIndex(src); loc != nil {
				t.Errorf("%s uses %s near %q", name, what, src[loc[0]:min(len(src), loc[0]+40)])
			}
		}
		for _, m := range storage.FindAllStringSubmatch(src, -1) {
			key := strings.TrimSpace(m[2])
			if key != "THEME_KEY" && key != "'keel-theme'" {
				t.Errorf("%s reads or writes storage key %s; only keel-theme is allowed", name, key)
			}
		}
		if !strings.Contains(src, "'use strict'") {
			t.Errorf("%s is not in strict mode", name)
		}
	}
}

func TestBaseLoadsTheScripts(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}, "")
	theme := regexp.MustCompile(`<script src="/static/js/theme\.[0-9a-f]{12}\.js"></script>`).FindStringIndex(html)
	if theme == nil {
		t.Fatalf("the theme script is missing, or deferred:\n%s", html)
	}
	// The theme is applied before anything is painted, so its script comes
	// before the stylesheet and is not deferred.
	if css := strings.Index(html, `rel="stylesheet"`); css < theme[0] {
		t.Error("the theme script comes after the stylesheet")
	}
	if !regexp.MustCompile(`<script src="/static/js/keel\.[0-9a-f]{12}\.js" defer></script>`).MatchString(html) {
		t.Errorf("the component script is missing or not deferred:\n%s", html)
	}
}

func TestBaseRendersTheToasterAndTheConfirmDialog(t *testing.T) {
	p := Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}
	html := render(t, p, "")
	for _, want := range []string{
		`<keel-toaster`, `aria-live="polite"`,
		`<template data-kind="notice">`, `<template data-kind="success">`, `<template data-kind="warning">`, `<template data-kind="error">`,
		`<keel-confirm>`, `role="alertdialog"`, `data-keel-confirm-text`, `data-keel-cancel`, `data-keel-accept`,
	} {
		if !strings.Contains(html, want) {
			t.Errorf("missing %s", want)
		}
	}
	// With no messages, the only toasts are the four inside templates.
	if got := strings.Count(html, "<keel-toast "); got != 4 {
		t.Errorf("%d toasts on a page with no messages, want the 4 templates", got)
	}

	p.Messages = []web.Message{
		{Kind: web.KindSuccess, Text: `Saved <b>"it"</b>`},
		{Kind: web.KindError, Text: "It failed."},
		{Kind: "shouting", Text: "Odd kind."},
	}
	html = render(t, p, "")
	if got := strings.Count(html, "<keel-toast "); got != 7 {
		t.Fatalf("%d toasts, want 4 templates and 3 messages", got)
	}
	if !strings.Contains(html, `Saved &lt;b&gt;&#34;it&#34;&lt;/b&gt;`) || strings.Contains(html, "<b>") {
		t.Errorf("message text is not escaped:\n%s", html)
	}
	live := html[strings.LastIndex(html, "</template>"):]
	if !regexp.MustCompile(`<keel-toast data-kind="error" role="alert"`).MatchString(live) {
		t.Errorf("an error toast does not interrupt:\n%s", live)
	}
	if !regexp.MustCompile(`<keel-toast data-kind="success" role="status"`).MatchString(live) {
		t.Errorf("a success toast is not announced politely:\n%s", live)
	}
	if !regexp.MustCompile(`<keel-toast data-kind="notice" role="status"[^>]*>(?s:.*)Odd kind\.`).MatchString(live) {
		t.Errorf("an unknown kind did not become a notice:\n%s", live)
	}
	noInlineCode(t, "base with messages", html)
}

// The confirm dialog has two accept buttons: the ordinary one, and a red one
// for destructive questions that stays hidden until one is asked.
func TestConfirmDialogHasADangerButton(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}, "")
	dialog := html[strings.Index(html, "<keel-confirm>"):]
	if got := strings.Count(dialog, "data-keel-accept"); got != 2 {
		t.Fatalf("%d accept buttons, want the ordinary one and the red one:\n%s", got, dialog)
	}
	red := regexp.MustCompile(`<button[^>]*data-keel-danger[^>]*>`).FindString(dialog)
	for _, want := range []string{"data-keel-accept", " hidden", "bg-danger", `type="button"`} {
		if !strings.Contains(red, want) {
			t.Errorf("the red button lacks %s: %s", want, red)
		}
	}
	// Cancel comes first, so it has the focus when the dialog opens.
	if strings.Index(dialog, "data-keel-cancel") > strings.Index(dialog, "data-keel-accept") {
		t.Errorf("Cancel is not the first button:\n%s", dialog)
	}
}

// The script cannot build text, so the message for a request that never
// reached the server travels on the toast region.
func TestToasterCarriesTheUnreachableMessage(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}, "")
	want := `data-keel-unreachable="Could not reach the server. Check your connection and try again."`
	if !strings.Contains(html, want) {
		t.Errorf("missing %s", want)
	}
}

// The dismiss button of a toast is a full-size target: an error toast stays
// until it is dismissed.
func TestToastDismissIsLargeEnoughToTap(t *testing.T) {
	html := render(t, Page{Meta: seo.Meta{Title: "t"}, Assets: testAssets(t)}, "")
	dismiss := regexp.MustCompile(`<button[^>]*data-keel-dismiss[^>]*>`).FindString(html)
	if !strings.Contains(dismiss, "size-11") {
		t.Errorf("the dismiss button is smaller than 44px: %s", dismiss)
	}
}
