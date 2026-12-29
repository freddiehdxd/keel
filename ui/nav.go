package ui

import "github.com/a-h/templ"

// NavItem is one link in a navbar, a set of link tabs, a breadcrumb trail or
// a footer.
type NavItem struct {
	// Label is the link's text.
	Label string
	// Href is where it leads.
	Href string
	// Current marks the page the visitor is on.
	Current bool
}

// currentAttrs marks the link of the current page for screen readers and for
// styling.
func currentAttrs(item NavItem) templ.Attributes {
	if item.Current {
		return templ.Attributes{"aria-current": "page"}
	}
	return nil
}

// Tab is one panel of a Tabs component.
type Tab struct {
	// ID is the panel's id, which the tab's link points at. Required, and
	// unique on the page.
	ID string
	// Label is the tab's text.
	Label string
	// Content is the panel.
	Content templ.Component
}

// TabsProps describes a set of in-page tabs.
type TabsProps struct {
	// Label names the set for screen readers, such as "Settings".
	Label string
	// Tabs are the panels, in order. The first shows first, unless the
	// address names another one after "#".
	Tabs []Tab
}

const (
	tabClass = "-mb-px border-b-2 border-transparent px-1 pb-3 text-sm font-medium whitespace-nowrap text-ink-muted transition-colors hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-2 focus-visible:outline-focus " +
		"aria-selected:border-accent aria-selected:text-ink aria-[current=page]:border-accent aria-[current=page]:text-ink"
	tabListClass = "flex gap-6 overflow-x-auto border-b border-line"
	navLinkClass = "rounded-sm text-sm font-medium text-ink-muted transition-colors hover:text-ink " +
		"focus-visible:outline-2 focus-visible:outline-offset-4 focus-visible:outline-focus aria-[current=page]:text-ink"
)
