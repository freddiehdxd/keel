package ui

import (
	"strings"
	"testing"
)

func TestNavbar(t *testing.T) {
	p := NavbarProps{
		Brand: "Keel <Starter>", BrandHref: "/",
		Links: []NavItem{{Label: "Home", Href: "/", Current: true}, {Label: "About", Href: "/about"}},
		End:   text(`<a href="/login">Log in</a>`),
	}
	out := html(t, Navbar(p), "")
	has(t, "navbar", out, "<header", `<nav`, "Keel &lt;Starter&gt;", `<a href="/about"`, `aria-current="page"`, `<a href="/login">Log in</a>`,
		// The small-screen menu is a details element: it opens without scripts.
		"<details", "<summary", `aria-label="Menu"`)
	// Each link appears twice: in the bar and in the small-screen menu.
	if strings.Count(out, `href="/about"`) != 2 || strings.Count(out, `aria-current="page"`) != 2 {
		t.Errorf("links:\n%s", out)
	}
	if strings.Contains(out, "<keel-") {
		t.Errorf("the navigation depends on a script:\n%s", out)
	}
	// With no links there is no small-screen menu to open.
	out = html(t, Navbar(NavbarProps{Brand: "Keel"}), "")
	if strings.Contains(out, "<details") || !strings.Contains(out, `href="/"`) {
		t.Errorf("bare navbar:\n%s", out)
	}
}

func TestFooterAndPageHeader(t *testing.T) {
	out := html(t, Footer(FooterProps{
		Columns: []FooterColumn{{Title: "Product", Links: []NavItem{{Label: "Pricing", Href: "/pricing"}}}},
		Note:    "© 2026 Example <Ltd>",
	}), "")
	has(t, "footer", out, "<footer", "Product", `<a href="/pricing"`, "© 2026 Example &lt;Ltd&gt;")
	out = html(t, PageHeader("Videos", "Everything you have uploaded."), `<a href="/upload">Upload</a>`)
	has(t, "page header", out, "<h1", "Videos", "Everything you have uploaded.", `<a href="/upload">Upload</a>`)
	if out := html(t, PageHeader("Videos", ""), ""); strings.Contains(out, "<p") {
		t.Errorf("an empty lead still rendered a paragraph:\n%s", out)
	}
}

func TestShell(t *testing.T) {
	out := html(t, Shell(ShellProps{Navbar: NavbarProps{Brand: "Keel"}, Footer: FooterProps{Note: "Small print"}}), "<h1>Page</h1>")
	has(t, "shell", out, `<a href="#main"`, "Skip to content", "<header", `<main id="main"`, "<h1>Page</h1>", "<footer", "Small print")
	if strings.Index(out, `href="#main"`) > strings.Index(out, "<header") {
		t.Error("the skip link is not the first thing on the page")
	}
	if strings.Index(out, "<main") > strings.Index(out, "<footer") || strings.Index(out, "<header") > strings.Index(out, "<main") {
		t.Error("the landmarks are out of order")
	}
}
