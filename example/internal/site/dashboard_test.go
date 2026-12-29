package site_test

import (
	"net/url"
	"strings"
	"testing"
)

func TestDashboardProjects(t *testing.T) {
	app, h := newApp(t)
	owner, uid := login(t, app, "project-owner@example.com")
	visitor, _ := login(t, app, "visitor@example.com")
	get := func(cookie, path string) string {
		t.Helper()
		resp := send(h, "GET", path, cookie, "", nil)
		if resp.Code != 200 || resp.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d, cache %q", path, resp.Code, resp.Header().Get("Cache-Control"))
		}
		return resp.Body.String()
	}
	for _, path := range []string{"/projects", "/activity"} {
		if resp := send(h, "GET", path, "", "", nil); resp.Code != 303 || !strings.HasPrefix(resp.Header().Get("Location"), "/login?next=") {
			t.Errorf("%s is not protected", path)
		}
	}
	if body := get(owner, "/members?data=sample&days=7"); !strings.Contains(body, "Atlas mobile app") || !strings.Contains(body, "Last 7 days") {
		t.Error("missing sample preview")
	}
	if body := get(owner, "/members"); strings.Contains(body, "Atlas mobile app") || !strings.Contains(body, "Start your first project") {
		t.Error("preview leaked into live data")
	}
	if body := get(owner, "/es/projects?new=1"); !strings.Contains(body, `action="/es/projects"`) {
		t.Error("project form lost the language")
	}
	for _, tc := range []struct {
		form   string
		status int
	}{
		{"name=+&status=active", 422}, {"name=Brand&status=invalid", 400},
		{"name=" + strings.Repeat("a", 101) + "&status=planned", 422},
	} {
		if resp := form(h, "/projects", owner, tc.form); resp.Code != tc.status {
			t.Fatalf("bad input got %d, want %d", resp.Code, tc.status)
		}
	}
	save := func(cookie, id, name, status string, want int) {
		t.Helper()
		resp := form(h, "/projects", cookie, url.Values{"id": {id}, "name": {name}, "status": {status}}.Encode())
		if resp.Code != want || want == 303 && resp.Header().Get("Location") != "/members" {
			t.Fatalf("project save: %d -> %s", resp.Code, resp.Header().Get("Location"))
		}
	}
	save(owner, "", "<Private project>", "planned", 303)
	var id string
	if err := app.Pool.QueryRow(t.Context(), `select id::text from projects where owner_id=$1`, uid).Scan(&id); err != nil {
		t.Fatal(err)
	}
	edit := "/projects?edit=" + id
	if body := get(owner, edit); !strings.Contains(body, "&lt;Private project&gt;") {
		t.Error("project name was not escaped")
	}
	if resp := send(h, "GET", edit, visitor, "", nil); resp.Code != 404 {
		t.Fatalf("another user reading edit form: %d", resp.Code)
	}
	save(visitor, id, "Someone else", "completed", 404)
	save(owner, id, "Release plan", "active", 303)
	for _, path := range []string{"/projects", "/activity", "/members"} {
		if !strings.Contains(get(owner, path), "Release plan") {
			t.Errorf("project missing on %s", path)
		}
		if body := get(visitor, path); strings.Contains(body, "Release plan") || strings.Contains(body, id) {
			t.Errorf("another member can see a project on %s", path)
		}
	}
	if _, err := app.Pool.Exec(t.Context(), `update project_events set occurred_at=now()-interval '8 days' where project_id=$1 and action='created'`, id); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ path, series string }{
		{"/members?days=7", `data-days="[0,0,0,0,0,1,0,0,0,0,0,0,0,1]"`},
		{"/members?days=90", "Last 90 days"}, {"/members?days=-1", "Last 30 days"},
	} {
		if body := get(owner, tc.path); !strings.Contains(body, tc.series) {
			t.Errorf("%s lacks %s", tc.path, tc.series)
		}
	}
}

func TestAdminOverviewReports(t *testing.T) {
	app, h := newApp(t)
	cookie := adminLogin(t, app, "reports@example.com")
	// Multiple days of activity still count as one distinct account.
	_, err := app.Pool.Exec(t.Context(), `insert into keel.security_events (type,user_id,created_at)
 select 'login',id,now()-d*interval '24 hours' from keel.users cross join unnest(array[1,2,8]) d
 where email='reports@example.com'`)
	if err != nil {
		t.Fatal(err)
	}
	page := func(path string) string {
		t.Helper()
		rec := send(h, "GET", path, cookie, "", nil)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s: %d, cache %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
		return rec.Body.String()
	}
	live := page("/admin?days=7")
	for _, want := range []string{`data-admin="true"`, `data-sample="false"`, "Last 7 days", "$0.00", "Sign-ups", "Active accounts", "Uploads", "Accounts &amp; billing", "Operations", `href="/admin/uploads?review=waiting"`, `href="/admin/jobs?status=failed"`, `href="/admin/email?status=failed"`, `href="/admin?days=90&amp;data=live"`, `data-days="[0,0,0,0,0,1,0,0,0,0,0,1,1,1]"`} {
		if !strings.Contains(live, want) {
			t.Errorf("live report missing %q", want)
		}
	}
	_, active, _ := strings.Cut(live, ">Active accounts</span>")
	active, _, _ = strings.Cut(active, "</button>")
	_, value, _ := strings.Cut(active, `class="reading">`)
	value, _, _ = strings.Cut(value, "</span>")
	if strings.TrimSpace(value) != "1" {
		t.Errorf("distinct accounts: %s", active)
	}
	sample := page("/admin?data=sample&days=90")
	if !strings.Contains(sample, `data-sample="true"`) || !strings.Contains(sample, `max="89"`) || !strings.Contains(sample, "Last 90 days") {
		t.Error("missing preview data or wrong range")
	}
	for _, body := range []string{sample, live} {
		if !strings.Contains(body, `class="live-label">Live`) {
			t.Error("missing live count indicator")
		}
	}
	if body := page("/admin?days=123"); !strings.Contains(body, "Last 30 days") || !strings.Contains(body, "$0.00") {
		t.Error("unexpected range or preview persisted")
	}
	if body := page("/members"); strings.Contains(body, `data-admin="true"`) || !strings.Contains(body, "Total activity") {
		t.Error("admin metrics leaked into member workspace")
	}
}
