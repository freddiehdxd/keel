package apiweb

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The copy button's script follows the same written rules as ui's scripts.
// It handles a secret, so it gets one rule more: it may not send anything
// anywhere, and the only place it may put the field's value is the
// clipboard.
func TestScriptObeysTheRules(t *testing.T) {
	data, err := fs.ReadFile(Assets, ScriptName)
	if err != nil {
		t.Fatalf("%s is not among the assets: %v", ScriptName, err)
	}
	src := string(data)
	forbidden := map[string]*regexp.Regexp{
		"eval":                     regexp.MustCompile(`\beval\s*\(`),
		"the Function constructor": regexp.MustCompile(`\bnew\s+Function\b`),
		"innerHTML":                regexp.MustCompile(`\binnerHTML\b`),
		"outerHTML":                regexp.MustCompile(`\bouterHTML\b`),
		"insertAdjacentHTML":       regexp.MustCompile(`\binsertAdjacentHTML\b`),
		"document.write":           regexp.MustCompile(`\bdocument\.write`),
		"a string timer":           regexp.MustCompile("\\bset(Timeout|Interval)\\s*\\(\\s*['\"`]"),
		"a network request":        regexp.MustCompile(`\b(fetch\s*\(|XMLHttpRequest|WebSocket|EventSource|sendBeacon)`),
		"a dynamic import":         regexp.MustCompile(`\bimport\s*\(`),
		"a new element":            regexp.MustCompile(`\bcreateElement\b`),
		"a style attribute string": regexp.MustCompile(`setAttribute\s*\(\s*['"]style`),
		"cookies":                  regexp.MustCompile(`\bdocument\.cookie\b`),
		"browser storage":          regexp.MustCompile(`\b(localStorage|sessionStorage|indexedDB|caches)\b`),
		"an address of its own":    regexp.MustCompile(`['"` + "`" + `](https?:)?//`),
		"the page's address":       regexp.MustCompile(`\b(location|history)\b`),
		"the console":              regexp.MustCompile(`\bconsole\.`),
	}
	for what, re := range forbidden {
		if loc := re.FindStringIndex(src); loc != nil {
			t.Errorf("the script uses %s near %q", what, src[loc[0]:min(len(src), loc[0]+40)])
		}
	}
	if !strings.Contains(src, "'use strict'") {
		t.Error("the script is not in strict mode")
	}
	// The field's value is read in exactly one place: handed to the
	// clipboard.
	uses := regexp.MustCompile(`field\.value`).FindAllStringIndex(src, -1)
	if len(uses) != 1 || !strings.Contains(src, "navigator.clipboard.writeText(field.value)") {
		t.Errorf("the field's value is read in %d places; it may only be given to the clipboard", len(uses))
	}
}
