package legal

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The banner's script follows the same written rules as Keel's other
// scripts, with two differences that are its whole job: it reads and writes
// one cookie, each in one named place, and it makes one request, to the
// address the server rendered.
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
		"an XMLHttpRequest":        regexp.MustCompile(`\bXMLHttpRequest\b`),
		"a dynamic import":         regexp.MustCompile(`\bimport\s*\(`),
		"a new element":            regexp.MustCompile(`\bcreateElement\b`),
		"a style attribute string": regexp.MustCompile(`setAttribute\s*\(\s*['"]style`),
		"an inline style":          regexp.MustCompile(`\.style\b`),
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

	// Cookies are touched in two named places and nowhere else.
	if n := len(regexp.MustCompile(`\bdocument\.cookie\b`).FindAllString(src, -1)); n != 2 {
		t.Errorf("document.cookie appears %d times, want 2 (once in readCookie, once in writeCookie)", n)
	}
	read := between(t, src, "function readCookie(", "function writeCookie(")
	if !strings.Contains(read, "document.cookie") || strings.Contains(read, "document.cookie =") {
		t.Error("readCookie does not only read")
	}
	write := between(t, src, "function writeCookie(", "class KeelConsent")
	for _, want := range []string{"document.cookie =", "Path=/", "SameSite=Lax", "Max-Age=", "Secure"} {
		if !strings.Contains(write, want) {
			t.Errorf("writeCookie does not write %q", want)
		}
	}
	if strings.Contains(write, "Domain") {
		t.Error("writeCookie sets a Domain, which would share the cookie with other subdomains")
	}

	// One request, to the site itself, with nothing in it.
	if n := len(regexp.MustCompile(`\bfetch\s*\(`).FindAllString(src, -1)); n != 1 {
		t.Fatalf("fetch is called in %d places, want 1 (inside keep)", n)
	}
	keep := between(t, src, "keep() {", "apply(")
	for _, want := range []string{"fetch(endpoint", "method: 'POST'", "credentials: 'same-origin'"} {
		if !strings.Contains(keep, want) {
			t.Errorf("keep does not have %q", want)
		}
	}
	if strings.Contains(keep, "body:") || strings.Contains(keep, "headers:") {
		t.Error("keep sends a body or headers; the cookie is all the site needs")
	}
	if !strings.Contains(keep, "local(endpoint)") {
		t.Error("keep does not check that its address is a path on this site")
	}
}

// between returns the part of src from one marker up to the next.
func between(t *testing.T, src, from, to string) string {
	t.Helper()
	i := strings.Index(src, from)
	if i < 0 {
		t.Fatalf("the script has no %q", from)
	}
	j := strings.Index(src[i:], to)
	if j < 0 {
		t.Fatalf("the script has no %q after %q", to, from)
	}
	return src[i : i+j]
}
