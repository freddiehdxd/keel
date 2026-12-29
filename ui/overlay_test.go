package ui

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/a-h/templ"
)

// text returns a component that writes s.
func text(s string) templ.Component {
	return templ.ComponentFunc(func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, s)
		return err
	})
}

// has reports each of wants that out lacks.
func has(t *testing.T, name, out string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("%s: missing %s\n%s", name, want, out)
		}
	}
	noInlineCode(t, name, out)
}

// The markup of each interactive component is a contract with keel.js.
func TestModalMarkup(t *testing.T) {
	out := html(t, Modal(ModalProps{ID: "invite", Title: `Invite <a> person`, Footer: text("<button>Send</button>")}), "<p>Body</p>")
	has(t, "modal", out,
		"<keel-modal>", `<dialog id="invite"`, "keel-dialog", `aria-labelledby="invite-title"`,
		`id="invite-title"`, "Invite &lt;a&gt; person", "<p>Body</p>", "<button>Send</button>",
		`data-keel-close`, `aria-label="Close"`, `type="button"`)
	if strings.Contains(out, "data-keel-autoopen") || strings.Contains(out, "data-keel-remove") || strings.Contains(out, "<dialog open") {
		t.Errorf("a plain modal opens by itself:\n%s", out)
	}
	out = html(t, Modal(ModalProps{ID: "m", Title: "T", AutoOpen: true, Remove: true}), "x")
	has(t, "loaded modal", out, "data-keel-autoopen", "data-keel-remove")

	if a := OpenModal("invite"); a["data-keel-open"] != "invite" {
		t.Errorf("OpenModal: %v", a)
	}
	if a := CloseModal(); a["data-keel-close"] != true {
		t.Errorf("CloseModal: %v", a)
	}
	if a := Confirm("Delete it?"); a["data-keel-confirm"] != "Delete it?" {
		t.Errorf("Confirm: %v", a)
	}
}

func TestMenuMarkup(t *testing.T) {
	items := templ.Join(
		html2(MenuLink("/account"), "Account"),
		html2(MenuButton("/logout"), "Log out"),
	)
	out := html(t, Menu(MenuProps{ID: "user", Label: "Ana", AlignEnd: true}), render2(t, items))
	has(t, "menu", out,
		`<keel-menu`, `data-align="end"`,
		`popovertarget="user"`, `aria-expanded="false"`, `aria-haspopup="menu"`, "Ana",
		`id="user"`, ` popover`, `role="menu"`, "keel-popover",
		`<a href="/account"`, `role="menuitem"`, "Account",
		`<form method="post" action="/logout"`, `<button type="submit" role="menuitem"`, "Log out")
	if strings.Count(out, `role="menuitem"`) != 2 {
		t.Errorf("menu items:\n%s", out)
	}
	// Logging out, or anything else that changes something, is never a link.
	if strings.Contains(out, `href="/logout"`) {
		t.Errorf("a button item became a link:\n%s", out)
	}
	out = html(t, Menu(MenuProps{ID: "more", Label: "More actions", Trigger: text("<svg></svg>")}), "")
	has(t, "icon menu", out, `aria-label="More actions"`, "<svg></svg>")
	if strings.Contains(out, "data-align") {
		t.Errorf("a start-aligned menu says otherwise:\n%s", out)
	}
}

// html2 gives a component its text children.
func html2(c templ.Component, child string) templ.Component {
	return templ.ComponentFunc(func(ctx context.Context, w io.Writer) error {
		return c.Render(templ.WithChildren(ctx, text(child)), w)
	})
}

// render2 renders a component to a string.
func render2(t *testing.T, c templ.Component) string {
	t.Helper()
	var b strings.Builder
	if err := c.Render(context.Background(), &b); err != nil {
		t.Fatal(err)
	}
	return b.String()
}

func TestTabsMarkup(t *testing.T) {
	out := html(t, Tabs(TabsProps{Label: "Settings", Tabs: []Tab{
		{ID: "profile", Label: "Profile", Content: text("<p>P</p>")},
		{ID: "billing", Label: "Billing <b>", Content: text("<p>B</p>")},
	}}), "")
	has(t, "tabs", out,
		"<keel-tabs", `data-keel-tablist`, `aria-label="Settings"`,
		`<a href="#profile" data-keel-tab`, `<a href="#billing" data-keel-tab`,
		`<section id="profile" data-keel-panel`, `<section id="billing" data-keel-panel`,
		"data-keel-panel-title", "Billing &lt;b&gt;", "<p>P</p>", "<p>B</p>")
	// The server leaves every panel visible: without the script, the links
	// jump to them.
	if strings.Contains(out, " hidden") || strings.Contains(out, `role="tab"`) {
		t.Errorf("the server hid a panel or claimed the tab roles:\n%s", out)
	}
}

func TestNavTabsAndBreadcrumbs(t *testing.T) {
	items := []NavItem{{Label: "Overview", Href: "/a"}, {Label: "Members", Href: "/a/members", Current: true}}
	out := html(t, NavTabs("Team", items), "")
	has(t, "nav tabs", out, `<nav`, `aria-label="Team"`, `<a href="/a"`, `<a href="/a/members" aria-current="page"`)
	if strings.Count(out, "aria-current") != 1 {
		t.Errorf("current marking:\n%s", out)
	}
	out = html(t, Breadcrumbs(items), "")
	has(t, "breadcrumbs", out, `<nav`, `aria-label="Breadcrumb"`, "<ol", `<a href="/a"`, `aria-current="page"`, "Members")
	if strings.Contains(out, `href="/a/members"`) {
		t.Errorf("the current page is a link to itself:\n%s", out)
	}
}

func TestThemeSwitchMarkup(t *testing.T) {
	out := html(t, ThemeSwitch(), "")
	has(t, "theme switch", out, "<keel-theme", " hidden", `role="group"`,
		`data-keel-theme-value="system"`, `data-keel-theme-value="light"`, `data-keel-theme-value="dark"`)
	if strings.Count(out, `aria-pressed="false"`) != 3 || strings.Count(out, "aria-label=") != 4 || strings.Count(out, `type="button"`) != 3 {
		t.Errorf("theme switch buttons:\n%s", out)
	}
}

// A destructive question names its action on a red button.
func TestConfirmDangerNamesAndMarksTheAction(t *testing.T) {
	a := ConfirmDanger("Delete this project?", "Delete project")
	if a["data-keel-confirm"] != "Delete this project?" || a["data-keel-confirm-accept"] != "Delete project" || a["data-keel-confirm-danger"] != true {
		t.Errorf("ConfirmDanger: %v", a)
	}
	a = HXConfirmDanger("Remove Ana?", "Remove")
	if a["hx-confirm"] != "Remove Ana?" || a["data-keel-confirm-accept"] != "Remove" || a["data-keel-confirm-danger"] != true {
		t.Errorf("HXConfirmDanger: %v", a)
	}
	// The two ways of asking never mix: htmx would be asked twice.
	if _, both := a["data-keel-confirm"]; both {
		t.Errorf("HXConfirmDanger also marks a plain form: %v", a)
	}
}
