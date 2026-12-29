package site

import "github.com/freddiehdxd/keel/ui"

// The site's own words, in each language it is offered in. Keel's screens
// (accounts, uploads, the cookie banner) bring their own. To add a language,
// register its words here under the same keys and add it to i18n.New in
// site.go. A page shows the English text wherever a translation is missing,
// so a site can be translated a page at a time.
func init() {
	ui.Register("en", map[string]string{
		"site.nav.home":       "Home",
		"site.nav.login":      "Log in",
		"site.nav.signup":     "Create account",
		"site.nav.account":    "Your account",
		"site.nav.billing":    "Billing",       // keel:payments
		"site.nav.tokens":     "Access tokens", // keel:api
		"site.nav.admin":      "Admin",         // keel:admin
		"site.nav.logout":     "Log out",
		"site.nav.terms":      "Terms",
		"site.nav.privacy":    "Privacy",
		"site.nav.refunds":    "Refunds", // keel:payments
		"site.menu.label":     "Account menu",
		"site.footer.site":    "Site",
		"site.footer.account": "Account",
		"site.footer.legal":   "Legal",
		"site.footer.note":    "Built on Keel: Go, templ, Tailwind and htmx. No Node.",
		"site.home.title":     "Your site starts here",
		"site.home.lead":      "Accounts, email, background jobs and the rest are connected. The pages are yours to write.",
	})
}
