package ui

import "github.com/a-h/templ"

// NavbarProps describes the bar at the top of every page.
type NavbarProps struct {
	// Brand is the site's name, shown at the left.
	Brand string
	// BrandHref is where the name leads. Empty means "/".
	BrandHref string
	// Links are the site's main pages. On a narrow screen they fold into a
	// menu that opens without scripts.
	Links []NavItem
	// End is what sits at the right: a user menu, or the log in and sign up
	// buttons, and the theme switch. It is the site's to fill.
	End templ.Component
}

// brandHref returns where the brand leads.
func (p NavbarProps) brandHref() string {
	if p.BrandHref == "" {
		return "/"
	}
	return p.BrandHref
}

// FooterColumn is one titled list of links in the footer.
type FooterColumn struct {
	// Title is the column's heading.
	Title string
	// Links are its links.
	Links []NavItem
}

// FooterProps describes the foot of every page.
type FooterProps struct {
	// Columns are the lists of links.
	Columns []FooterColumn
	// Note is the line of small print, such as a copyright notice.
	Note string
}

// ShellProps describes the frame around a page's content.
type ShellProps struct {
	// Navbar is the bar at the top.
	Navbar NavbarProps
	// Footer is the foot of the page.
	Footer FooterProps
}
