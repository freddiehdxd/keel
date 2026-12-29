package ui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/web"
)

func TestAlertWarningAndTitle(t *testing.T) {
	out := html(t, Alert(AlertWarning), "Careful.")
	if !strings.Contains(out, "bg-warning-surface") || !strings.Contains(out, `role="status"`) {
		t.Errorf("warning alert:\n%s", out)
	}
	out = html(t, AlertTitled(AlertError, `Payment <failed>`), "Try another card.")
	for _, want := range []string{`role="alert"`, "Payment &lt;failed&gt;", "Try another card.", "bg-danger-surface"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	noInlineCode(t, "titled alert", out)
}

func TestBadgeKinds(t *testing.T) {
	seen := map[string]bool{}
	for kind, want := range map[BadgeKind]string{
		BadgeNeutral: "text-ink-muted", BadgeSuccess: "text-success", BadgeWarning: "text-warning",
		BadgeDanger: "text-danger", BadgeNotice: "text-link", BadgeKind("odd"): "text-ink-muted",
	} {
		out := html(t, Badge(kind), "Paid")
		if !strings.Contains(out, want) || !strings.Contains(out, "Paid") {
			t.Errorf("badge %q:\n%s", kind, out)
		}
		seen[out] = true
		noInlineCode(t, "badge", out)
	}
	if len(seen) != 5 {
		t.Errorf("%d distinct badges, want 5", len(seen))
	}
}

func TestFlashes(t *testing.T) {
	if out := html(t, Flashes(nil), ""); strings.TrimSpace(out) != "" {
		t.Errorf("no messages rendered something: %q", out)
	}
	out := html(t, Flashes([]web.Message{
		{Kind: web.KindSuccess, Text: "Saved."},
		{Kind: web.KindError, Text: `Bad <input>`},
		{Kind: web.KindWarning, Text: "Careful."},
		{Kind: "odd", Text: "Hm."},
	}), "")
	for _, want := range []string{"bg-success-surface", "bg-danger-surface", "bg-warning-surface", "bg-notice-surface", "Bad &lt;input&gt;", `role="alert"`} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	if strings.Count(out, `role="status"`) != 3 || strings.Count(out, `role="alert"`) != 1 {
		t.Errorf("roles are wrong:\n%s", out)
	}
}

func TestEmptyState(t *testing.T) {
	out := html(t, EmptyState(EmptyProps{Title: "No videos yet", Body: "Upload one to see it here."}), `<a href="/upload">Upload</a>`)
	for _, want := range []string{"No videos yet", "Upload one to see it here.", `<a href="/upload">Upload</a>`, "<svg"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	noInlineCode(t, "empty state", out)
}

func TestIcons(t *testing.T) {
	names := []IconName{IconCheck, IconClose, IconChevronDown, IconChevronLeft, IconChevronRight, IconMenu, IconAlert, IconInfo,
		IconError, IconSuccess, IconExternal, IconSort, IconSortUp, IconSortDown, IconSearch, IconUser, IconSun, IconMoon, IconMonitor, IconInbox,
		IconUpload, IconFile, IconPause, IconPlay, IconRetry, IconTrash}
	if len(names) != len(iconPaths) {
		t.Fatalf("%d icons listed here, %d have a drawing", len(names), len(iconPaths))
	}
	seen := map[string]IconName{}
	for _, name := range names {
		out := html(t, Icon(name), "")
		if !strings.Contains(out, "<svg") || !strings.Contains(out, `aria-hidden="true"`) || !strings.Contains(out, `<path d="M`) {
			t.Errorf("icon %s:\n%s", name, out)
		}
		if other, dup := seen[iconPaths[name]]; dup {
			t.Errorf("%s and %s share a drawing", name, other)
		}
		seen[iconPaths[name]] = name
		noInlineCode(t, "icon", out)
	}
	if out := html(t, Icon("nope"), ""); strings.TrimSpace(out) != "" {
		t.Errorf("an unknown icon rendered %q", out)
	}
}

func TestErrorPageHasItsOwnWordsForEachStatus(t *testing.T) {
	titles := map[string]int{}
	for _, status := range []int{400, 403, 404, 405, 421, 429, 500, 503} {
		p := ErrorFor(t.Context(), status)
		if p.Status != status || p.Title == "" || p.Body == "" || strings.HasPrefix(p.Title, "ui.") || strings.HasPrefix(p.Body, "ui.") {
			t.Errorf("%d: %+v", status, p)
		}
		titles[p.Title]++
	}
	if len(titles) < 7 {
		t.Errorf("statuses share titles: %v", titles)
	}
	if p := ErrorFor(t.Context(), 418); p.Title == "" || p.Body == "" || strings.HasPrefix(p.Title, "ui.") {
		t.Errorf("an unlisted status has no words: %+v", p)
	}
	out := html(t, ErrorPage(ErrorProps{Status: 404, Title: "Page <not> found", Body: "Gone.", HomeHref: "/start", HomeLabel: "Home"}), "")
	for _, want := range []string{"404", "<h1", "Page &lt;not&gt; found", "Gone.", `href="/start"`, "Home"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %s:\n%s", want, out)
		}
	}
	noInlineCode(t, "error page", out)
}

// A site hands ui.ErrorPages to web.Errors; every refusal Keel makes is then
// a full, styled page, and a toast on an htmx request.
func TestErrorPagesEndToEnd(t *testing.T) {
	assets := testAssets(t)
	pages := ErrorPages(func(r *http.Request, title string) Page {
		return Page{Meta: seo.Meta{Title: title + " · Site"}, Assets: assets}
	})
	serve := func(status int, htmx bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/x", nil)
		if htmx {
			r.Header.Set("HX-Request", "true")
		}
		rec := httptest.NewRecorder()
		web.Errors(pages)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			web.Error(w, r, status)
		})).ServeHTTP(rec, r)
		return rec
	}
	rec := serve(404, false)
	body := rec.Body.String()
	want404 := ErrorFor(t.Context(), 404)
	if rec.Code != 404 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("%d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	for _, want := range []string{"<!doctype html>", "<title>" + want404.Title + " · Site</title>", want404.Body, `<meta name="robots" content="noindex">`, "<keel-toaster"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q in the 404 page", want)
		}
	}
	noInlineCode(t, "404 page", body)

	rec = serve(500, true)
	if rec.Code != 500 || strings.Contains(rec.Body.String(), "<html") {
		t.Fatalf("htmx request got %d and a page", rec.Code)
	}
	if trigger := rec.Header().Get("HX-Trigger"); !strings.Contains(trigger, ErrorFor(t.Context(), 500).Body) {
		t.Errorf("the toast does not carry the page's sentence: %s", trigger)
	}
}

func TestErrorPageWithoutAssetsFallsBackDirectly(t *testing.T) {
	pages := ErrorPages(func(*http.Request, string) Page { return Page{} })
	rec := httptest.NewRecorder()
	pages.Page(rec, httptest.NewRequest("GET", "/x", nil), 404)
	if rec.Code != 404 || rec.Body.String() != ErrorFor(t.Context(), 404).Body+"\n" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("got %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}

// A layout that fails while rendering the error page must not leave the
// visitor with nothing.
func TestErrorPagesSurviveABrokenLayout(t *testing.T) {
	pages := ErrorPages(func(*http.Request, string) Page { panic("broken layout") })
	rec := httptest.NewRecorder()
	web.Errors(pages)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		web.Error(w, r, 404)
	})).ServeHTTP(rec, httptest.NewRequest("GET", "/x", nil))
	// The fallback is plain text, still in the site's own words.
	if rec.Code != 404 || rec.Body.String() != ErrorFor(t.Context(), 404).Body+"\n" || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("got %d %q %q", rec.Code, rec.Header().Get("Content-Type"), rec.Body.String())
	}
}
