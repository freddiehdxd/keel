package site_test

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/freddiehdxd/keel-starter/internal/site"
)

func TestHeaderFontPreload(t *testing.T) {
	app, h := newApp(t)
	cookie := adminLogin(t, app, "header@example.com")
	const font = `<link rel="preload" href="/static/fonts/inter-latin-wght-normal.woff2" as="font" type="font/woff2" crossorigin="anonymous"`
	for _, path := range []string{
		"/", "/about", "/pricing", "/privacy", "/terms", "/refunds",
		"/members", "/projects", "/activity", "/files", "/videos", "/account", "/billing", "/account/tokens",
		"/admin", "/admin/users", "/admin/security-events", "/admin/uploads", "/admin/videos",
		"/admin/payments", "/admin/subscriptions", "/admin/jobs", "/admin/email", "/admin/audit", "/admin/settings",
	} {
		rec := send(h, "GET", path, cookie, "", nil)
		head, _, _ := strings.Cut(rec.Body.String(), "</head>")
		if rec.Code != 200 || strings.Count(head, font) != 1 {
			t.Errorf("%s (status %d) should preload the header font once", path, rec.Code)
		}
	}
}

func TestAdminAndMemberNavigationIcons(t *testing.T) {
	app, h := newApp(t)
	cookie := adminLogin(t, app, "navigation@example.com")
	icon := regexp.MustCompile(`<a href="([^"]+)"[^>]*>\s*<svg class="glyph"[^>]*>\s*<path d="([^"]+)"`)
	paths := func(page string) map[string]string {
		t.Helper()
		body, _, _ := strings.Cut(send(h, "GET", page, cookie, "", nil).Body.String(), "</aside>")
		icons := map[string]string{}
		for _, match := range icon.FindAllStringSubmatch(body, -1) {
			icons[match[1]] = match[2]
		}
		return icons
	}
	admin, members := paths("/admin"), paths("/members")
	for route, equivalent := range map[string]string{
		"/admin": "/members", "/admin/users": "/account", "/admin/uploads": "/files",
		"/admin/videos": "/videos", "/admin/payments": "/billing",
	} {
		if admin[route] == "" || admin[route] != members[equivalent] {
			t.Errorf("%s should share its icon with %s", route, equivalent)
		}
	}
	seen := map[string]string{}
	for _, route := range []string{"/admin", "/admin/users", "/admin/uploads", "/admin/videos", "/admin/payments", "/admin/subscriptions", "/admin/security-events", "/admin/audit", "/admin/jobs", "/admin/email", "/admin/settings"} {
		path := admin[route]
		if path == "" {
			t.Errorf("missing icon for %s", route)
		} else if other := seen[path]; other != "" {
			t.Errorf("%s and %s use the same icon", route, other)
		}
		seen[path] = route
	}
}

func TestMemberWorkspace(t *testing.T) {
	app, h := newApp(t)
	owner, _ := login(t, app, "workspace@example.com")
	other, _ := login(t, app, "visitor@example.com")
	get := func(path, cookie string) string {
		t.Helper()
		rec := send(h, "GET", path, cookie, "", nil)
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s status %d, cache %q", path, rec.Code, rec.Header().Get("Cache-Control"))
		}
		return rec.Body.String()
	}
	account := get("/account", owner)
	for _, want := range []string{"Member since", "View website", `href="/account" aria-current="page"`, `href="/members"`, `href="/files#avatar-now"`, `data-account="sessions"`} {
		if !strings.Contains(account, want) {
			t.Errorf("account page missing %q", want)
		}
	}
	if strings.Contains(account, `href="/admin"`) {
		t.Error("ordinary member has admin navigation")
	}
	if !strings.Contains(get("/es/account", owner), `href="/es/members"`) {
		t.Error("workspace link lost its language")
	}

	data := append([]byte("%PDF-1.7\n"), bytes.Repeat([]byte("keel "), 400)...)
	id := upload(t, h, owner, site.KindFile, "Recent report.pdf", data)
	overview := get("/members", owner)
	if !strings.Contains(overview, "Recent report.pdf") || !strings.Contains(overview, "/files/"+id+"/download") || strings.Contains(overview, "/files/"+id+"/delete") {
		t.Error("overview should offer the recent file for download only")
	}
	if body := get("/members", other); strings.Contains(body, "Recent report.pdf") || strings.Contains(body, id) {
		t.Error("another member can see a private file")
	}
}
