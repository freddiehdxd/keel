package storageweb

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The dropzone's script follows the same written rules as ui's scripts,
// with one difference: it may make network requests, in exactly two places.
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
		"a socket or beacon":       regexp.MustCompile(`\b(WebSocket|EventSource|sendBeacon)\b`),
		"a dynamic import":         regexp.MustCompile(`\bimport\s*\(`),
		"a script element":         regexp.MustCompile(`createElement\s*\(\s*['"]script`),
		"a style attribute string": regexp.MustCompile(`setAttribute\s*\(\s*['"]style`),
		"cookies":                  regexp.MustCompile(`\bdocument\.cookie\b`),
		"browser storage":          regexp.MustCompile(`\b(localStorage|sessionStorage|indexedDB|caches)\b`),
		"an address of its own":    regexp.MustCompile(`['"` + "`" + `](https?:)?//`),
	}
	for what, re := range forbidden {
		if loc := re.FindStringIndex(src); loc != nil {
			t.Errorf("the script uses %s near %q", what, src[loc[0]:min(len(src), loc[0]+40)])
		}
	}
	if !strings.Contains(src, "'use strict'") {
		t.Error("the script is not in strict mode")
	}
	// Requests are made in two named places and nowhere else.
	if n := len(regexp.MustCompile(`\bfetch\s*\(`).FindAllString(src, -1)); n != 1 {
		t.Errorf("fetch is called in %d places, want 1 (inside api)", n)
	}
	if n := len(regexp.MustCompile(`\bnew\s+XMLHttpRequest\b`).FindAllString(src, -1)); n != 1 {
		t.Errorf("XMLHttpRequest is created in %d places, want 1 (inside put)", n)
	}
	api := src[strings.Index(src, "async function api("):strings.Index(src, "function put(")]
	if !strings.Contains(api, "fetch(url") || !strings.Contains(api, "credentials: 'same-origin'") {
		t.Error("api does not fetch its url with same-origin credentials")
	}
	put := src[strings.Index(src, "function put("):strings.Index(src, "const wait")]
	if !strings.Contains(put, "new XMLHttpRequest") || !strings.Contains(put, "xhr.open('PUT', link)") {
		t.Error("put does not PUT to its link")
	}
	// A part's request must carry no cookies and no extra headers: the
	// storage service is another site, and the link is the whole permission.
	if strings.Contains(put, "withCredentials") || strings.Contains(put, "setRequestHeader") {
		t.Error("put sends credentials or extra headers to the storage service")
	}
}
