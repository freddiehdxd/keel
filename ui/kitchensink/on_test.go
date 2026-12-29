//go:build keeldev

package kitchensink

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// mux adapts http.ServeMux to Router.
type mux struct{ *http.ServeMux }

func (m mux) Method(method, pattern string, h http.Handler) { m.Handle(method+" "+pattern, h) }

// site returns a handler that serves the kitchen sink the way a site would:
// behind the error pages, the security headers, the cross-origin check and
// the flash middleware, with Keel's assets and a stylesheet made of Keel's
// tokens.
func site(t *testing.T, env config.Env) http.Handler {
	t.Helper()
	tokens, err := os.ReadFile(filepath.Join("..", "css", "keel.css"))
	if err != nil {
		t.Fatal(err)
	}
	css := string(tokens) + "\nbody{background-color:var(--keel-surface);color:var(--keel-ink)}\n[hidden]{display:none!important}\n.bg-surface{background-color:var(--keel-surface)}\n"
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte(css)}})
	if err != nil {
		t.Fatal(err)
	}
	page := func(_ *http.Request, title string) ui.Page {
		return ui.Page{Meta: seo.Meta{Title: title}, Assets: assets}
	}
	m := mux{http.NewServeMux()}
	m.Handle(web.StaticPrefix, assets.Handler())
	Mount(m, env, page)
	var h http.Handler = m
	h = web.Flash(false)(h)
	h = web.CSRF(h)
	h = web.SecureHeaders(web.SecurityOptions{Env: env})(h)
	return web.Errors(ui.ErrorPages(page))(h)
}

// get fetches a path from the kitchen sink.
func get(t *testing.T, h http.Handler, method, path string, form url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if form != nil {
		r = httptest.NewRequest(method, path, strings.NewReader(form.Encode()))
		r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if htmx {
		r.Header.Set("HX-Request", "true")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

var inlineCode = regexp.MustCompile(`(?i)<style|\sstyle=|\son[a-z]+=|javascript:`)

// The page is a contract with the Content Security Policy: no inline style,
// script or handler anywhere on it.
func TestPageRendersEveryPartWithoutInlineCode(t *testing.T) {
	h := site(t, config.Development)
	rec := get(t, h, "GET", Path, nil, false)
	body := rec.Body.String()
	if rec.Code != 200 {
		t.Fatalf("status %d\n%.400s", rec.Code, body)
	}
	for _, s := range sections {
		if !strings.Contains(body, `<section id="`+s.ID+`"`) {
			t.Errorf("section %q is missing", s.ID)
		}
	}
	for _, want := range []string{
		"<keel-modal>", "<keel-menu", "<keel-tabs", "<keel-theme", "<keel-toaster", "<keel-confirm>",
		`id="sink-form"`, `id="sink-table"`, `id="sink-plain-form"`, `data-keel-confirm="Archive this project?"`, `hx-confirm="Remove Ana Okafor from the team?"`,
		`hx-post="/kitchen-sink/delete?name=Ana+Okafor"`, `hx-boost:inherited="true"`,
		`<meta name="robots" content="noindex">`,
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	if loc := inlineCode.FindStringIndex(body); loc != nil {
		t.Errorf("inline code near %q", body[max(0, loc[0]-60):min(len(body), loc[0]+60)])
	}
	if strings.Contains(body, "selftest") {
		t.Error("the ordinary page carries the self-test script")
	}
	// No htmx feature that needs eval.
	if regexp.MustCompile(`hx-on[:=-]|="js:|hx-trigger="[^"]*\[`).MatchString(body) {
		t.Error("the page uses an htmx feature that needs eval")
	}
	// Ids must be unique, or labels and menus point at the wrong thing.
	seen := map[string]bool{}
	for _, m := range regexp.MustCompile(`\sid="([^"]+)"`).FindAllStringSubmatch(body, -1) {
		if seen[m[1]] {
			t.Errorf("id %q is used twice", m[1])
		}
		seen[m[1]] = true
	}
}

func TestOutsideDevelopmentNothingIsMounted(t *testing.T) {
	for _, env := range []config.Env{config.Production, config.Test} {
		if rec := get(t, site(t, env), "GET", Path, nil, false); rec.Code != http.StatusNotFound {
			t.Errorf("%s: %d, want 404", env, rec.Code)
		}
	}
}

func TestTableSortsAndPages(t *testing.T) {
	h := site(t, config.Development)
	first := func(path string) string {
		body := get(t, h, "GET", path, nil, false).Body.String()
		m := regexp.MustCompile(`data-st-name>([^<]+)<`).FindStringSubmatch(body)
		if m == nil {
			t.Fatalf("%s: no rows", path)
		}
		return m[1]
	}
	for path, want := range map[string]string{
		Path:                         "Ana Okafor",
		Path + "?sort=-name":         "Wen Li",
		Path + "?sort=email&page=2":  "Goran Petrov",
		Path + "?sort=password":      "Ana Okafor",
		Path + "?page=999999":        "Sami Koskinen",
		Path + "?page=-1&sort=-name": "Wen Li",
	} {
		if got := first(path); got != want {
			t.Errorf("%s: first row %q, want %q", path, got, want)
		}
	}
	body := get(t, h, "GET", Path+"?sort=-name&page=2", nil, false).Body.String()
	for _, want := range []string{`aria-sort="descending"`, `href="/kitchen-sink?page=1&amp;sort=-name" rel="prev"`, `href="/kitchen-sink?page=2&amp;sort=name"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
}

func TestFormAnswers(t *testing.T) {
	h := site(t, config.Development)
	rec := get(t, h, "POST", Path+"/form", url.Values{"name": {""}, "email": {"nope"}}, true)
	body := rec.Body.String()
	if rec.Code != http.StatusUnprocessableEntity || !strings.HasPrefix(strings.TrimSpace(body), "<form") {
		t.Fatalf("invalid form: %d\n%.300s", rec.Code, body)
	}
	for _, want := range []string{"Enter a name.", "Choose a plan.", "Choose a team size.", `aria-invalid="true"`, `value="nope"`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	rec = get(t, h, "POST", Path+"/form", url.Values{"name": {"Ana <b>"}, "email": {"ana@example.com"}, "plan": {"pro"}, "size": {"solo"}}, true)
	if rec.Code != 200 || strings.Contains(rec.Body.String(), `aria-invalid="true"`) {
		t.Fatalf("valid form: %d\n%.300s", rec.Code, rec.Body.String())
	}
	if trigger := rec.Header().Get("HX-Trigger"); !strings.Contains(trigger, web.ToastEvent) || !strings.Contains(trigger, `Ana \u003cb\u003e was invited.`) {
		t.Errorf("no toast for a valid form: %q", trigger)
	}
}

func TestExampleRoutes(t *testing.T) {
	h := site(t, config.Development)
	if rec := get(t, h, "POST", Path+"/toast?kind=error", nil, true); rec.Code != 204 || !strings.Contains(rec.Header().Get("HX-Trigger"), `"k":"error"`) {
		t.Errorf("toast: %d %q", rec.Code, rec.Header().Get("HX-Trigger"))
	}
	// A plain form goes back to the page, and the message travels with it.
	if rec := get(t, h, "POST", Path+"/toast?kind=notice", nil, false); rec.Code != 303 || rec.Header().Get("Location") != Path+"#overlays" || !strings.Contains(rec.Header().Get("Set-Cookie"), "keel_flash=") {
		t.Errorf("plain toast: %d -> %q, cookie %q", rec.Code, rec.Header().Get("Location"), rec.Header().Get("Set-Cookie"))
	}
	if rec := get(t, h, "POST", Path+"/delete?name=Ana", nil, true); rec.Code != 200 || rec.Body.Len() != 0 || !strings.Contains(rec.Header().Get("HX-Trigger"), "Ana was removed.") {
		t.Errorf("delete: %d %q %q", rec.Code, rec.Body.String(), rec.Header().Get("HX-Trigger"))
	}
	if rec := get(t, h, "POST", Path+"/fail", nil, true); rec.Code != 500 || rec.Header().Get("HX-Reswap") != "none" {
		t.Errorf("fail: %d reswap %q", rec.Code, rec.Header().Get("HX-Reswap"))
	}
	rec := get(t, h, "GET", Path+"/modal", nil, true)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "data-keel-autoopen") || !strings.Contains(rec.Body.String(), "data-keel-remove") {
		t.Errorf("modal: %d %.200s", rec.Code, rec.Body.String())
	}
	for _, status := range errorStatuses {
		rec := get(t, h, "GET", Path+"/error?status="+statusText(status), nil, false)
		if rec.Code != status || !strings.Contains(rec.Body.String(), ui.ErrorFor(t.Context(), status).Title) {
			t.Errorf("error page %d: got %d", status, rec.Code)
		}
	}
	if rec := get(t, h, "GET", Path+"/error?status=200", nil, false); rec.Code != 404 {
		t.Errorf("an unlisted status: %d", rec.Code)
	}
	// The examples change nothing, but they are still POSTs: a request from
	// another site is refused like anywhere else.
	r := httptest.NewRequest("POST", Path+"/toast", nil)
	r.Header.Set("Sec-Fetch-Site", "cross-site")
	cross := httptest.NewRecorder()
	h.ServeHTTP(cross, r)
	if cross.Code != http.StatusForbidden {
		t.Errorf("cross-site POST: %d", cross.Code)
	}
}

// browser returns the path of an installed Chrome, Chromium or Edge, or "".
func browser() string {
	if p := os.Getenv("KEEL_TEST_BROWSER"); p != "" {
		return p
	}
	var candidates []string
	switch runtime.GOOS {
	case "windows":
		for _, root := range []string{os.Getenv("ProgramFiles"), os.Getenv("ProgramFiles(x86)"), os.Getenv("LocalAppData")} {
			if root != "" {
				candidates = append(candidates,
					filepath.Join(root, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(root, "Microsoft", "Edge", "Application", "msedge.exe"))
			}
		}
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	}
	for _, p := range candidates {
		if _, err := os.Stat(p); err == nil {
			return p
		}
	}
	for _, name := range []string{"google-chrome", "google-chrome-stable", "chromium", "chromium-browser", "microsoft-edge", "chrome"} {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// The components' behaviour lives in JavaScript, so it is tested where it
// runs: an installed Chrome or Edge, headless, loads the kitchen sink from a
// server with the real security headers and runs the self-test script, which
// posts what it found back to this test. The test needs no library: it
// starts the browser, waits for the report and stops the browser.
func TestComponentsInARealBrowser(t *testing.T) {
	bin := browser()
	if bin == "" {
		if keeltest.Required("browser") {
			t.Fatal("no Chrome, Chromium or Edge found, and KEEL_TEST_REQUIRE asks for a browser; set KEEL_TEST_BROWSER to its path")
		}
		t.Skip("no Chrome, Chromium or Edge found; set KEEL_TEST_BROWSER to its path to run this test")
	}

	report := make(chan []byte, 1)
	h := site(t, config.Development)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == Path+"/selftest/report" {
			body, _ := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			select {
			case report <- body:
			default:
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		h.ServeHTTP(w, r)
	}))
	defer srv.Close()

	// The browser's profile lives in a folder of its own. It is removed
	// with a few tries, because the browser's helper processes let go of
	// their files a moment after the browser is stopped.
	profile, err := os.MkdirTemp("", "keel-selftest-")
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		for i := 0; i < 20 && os.RemoveAll(profile) != nil; i++ {
			time.Sleep(100 * time.Millisecond)
		}
	}()

	args := []string{
		"--headless=new", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--disable-extensions",
		"--disable-background-networking", "--disable-sync", "--mute-audio", "--window-size=1280,900",
		"--user-data-dir=" + profile,
		srv.URL + Path + "/selftest",
	}
	if runtime.GOOS == "linux" {
		// CI containers run as root, where the browser's sandbox cannot
		// start. The only page loaded is this test's own.
		args = append([]string{"--no-sandbox"}, args...)
	}
	cmd := exec.Command(bin, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting %s: %v", bin, err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	defer func() {
		_ = cmd.Process.Kill()
		<-exited
	}()

	var body []byte
	select {
	case body = <-report:
	case err := <-exited:
		exited <- err
		t.Fatalf("%s exited before the self-test reported: %v\n%.2000s", filepath.Base(bin), err, stderr.String())
	case <-time.After(90 * time.Second):
		t.Fatalf("the self-test did not report within 90 seconds\n%.2000s", stderr.String())
	}

	var results []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(body, &results); err != nil {
		t.Fatalf("unreadable self-test report: %v\n%.1000s", err, body)
	}
	if len(results) < 83 {
		t.Errorf("only %d checks ran; the self-test stopped early", len(results))
	}
	for _, r := range results {
		if !r.OK {
			t.Errorf("FAILED: %s  %s", r.Name, r.Detail)
		}
	}
	t.Logf("%d checks ran in %s", len(results), filepath.Base(bin))
}

// control returns the tag of the form control with the given name.
func control(t *testing.T, body, name string) string {
	t.Helper()
	tag := regexp.MustCompile(`<(?:input|textarea|select)[^>]*\sname="` + regexp.QuoteMeta(name) + `"[^>]*>`).FindString(body)
	if tag == "" {
		t.Errorf("no control named %q", name)
	}
	return tag
}

// The page shows the states a component can be in, not only the usual ones,
// and its own examples follow the rules it describes.
func TestPageShowsTheLessUsualStates(t *testing.T) {
	body := get(t, site(t, config.Development), "GET", Path, nil, false).Body.String()
	for name, want := range map[string]string{
		"s-disabled":   " disabled",
		"about":        `maxlength="200"`,
		"email":        `autocomplete="email"`,
		"invite-email": `autocomplete="email"`,
	} {
		if tag := control(t, body, name); !strings.Contains(tag, want) {
			t.Errorf("%s lacks %s: %s", name, want, tag)
		}
	}
	for _, want := range []string{
		`id="st-slow"`, `id="st-drop"`, `hx-post="/kitchen-sink/drop"`,
		`data-keel-confirm-accept="Remove"`, `data-keel-confirm-danger`,
		`id="shape"`, "rounded-control", "rounded-card", "shadow-control", "shadow-card", "shadow-pop",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %s", want)
		}
	}
	// The list of sections is there twice: at the side on a wide window, and
	// as a row under the header on a narrow one.
	if got := strings.Count(body, `href="#colours"`); got != 2 {
		t.Errorf("%d links to the first section, want the side list and the row for narrow windows", got)
	}
}

// Every colour token is on the page, so a change to any of them can be seen.
func TestEveryColourTokenHasASwatch(t *testing.T) {
	css, err := os.ReadFile(filepath.Join("..", "css", "keel.css"))
	if err != nil {
		t.Fatal(err)
	}
	shown := map[string]bool{}
	for _, s := range swatches {
		shown[s.Name] = true
		if s.Class != "bg-"+s.Name {
			t.Errorf("swatch %q is drawn with %q", s.Name, s.Class)
		}
	}
	colours := regexp.MustCompile(`(?m)^\s*--keel-([a-z-]+):\s*light-dark\(`).FindAllStringSubmatch(string(css), -1)
	if len(colours) < 25 {
		t.Fatalf("only %d colour tokens found; the scan is broken", len(colours))
	}
	for _, m := range colours {
		if !shown[m[1]] {
			t.Errorf("the colour token %q has no swatch", m[1])
		}
	}
}

// The "no answer" example closes the connection without a response, which
// is what a lost connection looks like to the browser.
func TestDropExampleEndsWithoutAnAnswer(t *testing.T) {
	srv := httptest.NewServer(site(t, config.Development))
	defer srv.Close()
	res, err := http.Post(srv.URL+Path+"/drop", "text/plain", nil)
	if err == nil {
		res.Body.Close()
		t.Fatalf("the request was answered with %d", res.StatusCode)
	}
}
