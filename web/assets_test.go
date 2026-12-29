package web

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"testing/fstest"
)

func mapFS(m map[string]string) fstest.MapFS {
	fsys := fstest.MapFS{}
	for name, body := range m {
		fsys[name] = &fstest.MapFile{Data: []byte(body)}
	}
	return fsys
}

func get(t *testing.T, a *Assets, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest("GET", path, nil))
	return rec
}

var hashedCSS = regexp.MustCompile(`^/static/css/site\.[0-9a-f]{12}\.css$`)

func TestHashedPathRoundTrips(t *testing.T) {
	a, err := NewAssets(mapFS(map[string]string{"css/site.css": "body{color:red}", "vendor/htmx.min.js": "var htmx"}))
	if err != nil {
		t.Fatal(err)
	}
	p := a.Path("css/site.css")
	if !hashedCSS.MatchString(p) {
		t.Fatalf("Path = %q", p)
	}
	rec := get(t, a, p)
	if rec.Code != 200 || rec.Body.String() != "body{color:red}" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("Cache-Control = %q", got)
	}
	if got := rec.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/css") {
		t.Errorf("Content-Type = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q", got)
	}

	js := get(t, a, a.Path("vendor/htmx.min.js"))
	if got := js.Header().Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Errorf("JavaScript Content-Type = %q (Windows registry values must not leak in)", got)
	}
	if !regexp.MustCompile(`^/static/vendor/htmx\.min\.[0-9a-f]{12}\.js$`).MatchString(a.Path("vendor/htmx.min.js")) {
		t.Errorf("Path = %q", a.Path("vendor/htmx.min.js"))
	}
}

func TestDifferentContentGetsDifferentURL(t *testing.T) {
	a1, _ := NewAssets(mapFS(map[string]string{"css/site.css": "one"}))
	a2, _ := NewAssets(mapFS(map[string]string{"css/site.css": "two"}))
	if a1.Path("css/site.css") == a2.Path("css/site.css") {
		t.Fatal("changed content kept the same URL, so browsers would keep the stale file")
	}
}

func TestStaleOrForgedHashIs404(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"css/site.css": "x"}))
	if rec := get(t, a, "/static/css/site.000000000000.css"); rec.Code != 404 {
		t.Fatalf("a wrong hash returned %d; it would be cached forever under the wrong URL", rec.Code)
	}
}

func TestUnhashedPathIsServedWithoutLongCache(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"fonts/a.woff2": "font"}))
	rec := get(t, a, "/static/fonts/a.woff2")
	if rec.Code != 200 || rec.Body.String() != "font" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache for a URL without a hash", got)
	}
	etag := rec.Header().Get("ETag")
	if etag == "" {
		t.Fatal("no ETag on an unhashed asset")
	}
	req := httptest.NewRequest("GET", "/static/fonts/a.woff2", nil)
	req.Header.Set("If-None-Match", etag)
	again := httptest.NewRecorder()
	a.Handler().ServeHTTP(again, req)
	if again.Code != http.StatusNotModified {
		t.Errorf("revalidation returned %d, want 304", again.Code)
	}
}

func TestAssetsRejectTraversalAndUnknown(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"css/site.css": "x"}))
	for _, p := range []string{
		"/static/../secret.txt", "/static/css/../../secret", "/static/%2e%2e/secret", "/static/css/..%2f..%2fsecret",
		"/static/missing.css", "/static/", "/static/css", "/other/css/site.css", `/static/css\..\site.css`,
	} {
		if rec := get(t, a, p); rec.Code != 404 {
			t.Errorf("%s returned %d, want 404", p, rec.Code)
		}
	}
}

func TestAssetsOnlyAllowReads(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"css/site.css": "x"}))
	rec := httptest.NewRecorder()
	a.Handler().ServeHTTP(rec, httptest.NewRequest("POST", a.Path("css/site.css"), nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST returned %d", rec.Code)
	}
	head := httptest.NewRecorder()
	a.Handler().ServeHTTP(head, httptest.NewRequest("HEAD", a.Path("css/site.css"), nil))
	if head.Code != 200 || head.Body.Len() != 0 {
		t.Fatalf("HEAD returned %d with %d bytes", head.Code, head.Body.Len())
	}
}

func TestLaterLayerOverridesEarlier(t *testing.T) {
	keel := mapFS(map[string]string{"logo.svg": "keel", "vendor/htmx.min.js": "htmx"})
	site := mapFS(map[string]string{"logo.svg": "site"})
	a, err := NewAssets(keel, site)
	if err != nil {
		t.Fatal(err)
	}
	if rec := get(t, a, a.Path("logo.svg")); rec.Body.String() != "site" {
		t.Fatalf("logo = %q, want the site's", rec.Body.String())
	}
	if rec := get(t, a, a.Path("vendor/htmx.min.js")); rec.Body.String() != "htmx" {
		t.Fatalf("htmx = %q", rec.Body.String())
	}
}

func TestUnknownNameGivesPlainPath(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"css/site.css": "x"}))
	if got := a.Path("css/missing.css"); got != "/static/css/missing.css" {
		t.Fatalf("Path(missing) = %q", got)
	}
	if got := a.Path("/css/site.css"); !hashedCSS.MatchString(got) {
		t.Fatalf("a leading slash should be tolerated, got %q", got)
	}
}

func TestLiveAssetsPickUpChanges(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "css", "site.css")
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, err := NewLiveAssets(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	p1 := a.Path("css/site.css")
	if rec := get(t, a, p1); rec.Code != 200 || rec.Body.String() != "first" {
		t.Fatalf("%d %q", rec.Code, rec.Body.String())
	}
	if err := os.WriteFile(file, []byte("second"), 0o644); err != nil {
		t.Fatal(err)
	}
	p2 := a.Path("css/site.css")
	if p1 == p2 {
		t.Fatal("live assets did not notice the changed file")
	}
	if rec := get(t, a, p2); rec.Body.String() != "second" {
		t.Fatalf("body = %q", rec.Body.String())
	}
	// A file created after startup is found too.
	if err := os.WriteFile(filepath.Join(dir, "new.js"), []byte("n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if rec := get(t, a, a.Path("new.js")); rec.Code != 200 {
		t.Fatalf("new file: %d", rec.Code)
	}
}

func TestDotfilesAreNotServed(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{".gitkeep": "", "css/.hidden": "secret", "css/site.css": "x"}))
	for _, p := range []string{"/static/.gitkeep", "/static/css/.hidden"} {
		if rec := get(t, a, p); rec.Code != 404 {
			t.Errorf("%s returned %d", p, rec.Code)
		}
	}
}

func TestHas(t *testing.T) {
	a, _ := NewAssets(mapFS(map[string]string{"css/site.css": "x", ".hidden": "y"}))
	if !a.Has("css/site.css") || !a.Has("/css/site.css") {
		t.Error("Has(css/site.css) is false")
	}
	for _, name := range []string{"css/missing.css", ".hidden", "../x", ""} {
		if a.Has(name) {
			t.Errorf("Has(%q) is true", name)
		}
	}
}
