package site

import "github.com/freddiehdxd/keel/ui"

// The site's own words, in each language it is offered in. Keel's screens
// (accounts, uploads, the cookie banner) bring their own. The navigation,
// the footer and the home page are translated here; the other sample pages
// are left in English to keep the example short. A page shows the English
// text wherever a translation is missing, so a site can be translated a
// page at a time.
func init() {
	ui.Register("en", map[string]string{
		"site.nav.home":       "Home",
		"site.nav.about":      "About",
		"site.nav.pricing":    "Pricing",
		"site.nav.files":      "Files",
		"site.nav.videos":     "Videos",
		"site.nav.login":      "Log in",
		"site.nav.signup":     "Create account",
		"site.nav.account":    "Your account",
		"site.nav.billing":    "Billing",
		"site.nav.tokens":     "Access tokens",
		"site.nav.admin":      "Admin",
		"site.nav.logout":     "Log out",
		"site.nav.terms":      "Terms",
		"site.nav.privacy":    "Privacy",
		"site.nav.refunds":    "Refunds",
		"site.menu.label":     "Account menu",
		"site.footer.site":    "Site",
		"site.footer.account": "Account",
		"site.footer.legal":   "Legal",
		"site.footer.note":    "Built on Keel: Go, templ, Tailwind and htmx. No Node.",
		"site.home.title":     "Go, templ, Tailwind and htmx. No Node.",
		"site.home.lead":      "This page was rendered on the server by a single Go binary. The button below asks the server for a piece of HTML, and htmx swaps it into the page.",
		"site.home.nothing":   "Nothing loaded yet.",
		"site.home.ask":       "Ask the server",
	})
	ui.Register("es", map[string]string{
		"site.nav.home":       "Inicio",
		"site.nav.about":      "Acerca de",
		"site.nav.pricing":    "Precios",
		"site.nav.files":      "Archivos",
		"site.nav.videos":     "Videos",
		"site.nav.login":      "Iniciar sesión",
		"site.nav.signup":     "Crear cuenta",
		"site.nav.account":    "Tu cuenta",
		"site.nav.billing":    "Facturación",
		"site.nav.tokens":     "Tokens de acceso",
		"site.nav.admin":      "Administración",
		"site.nav.logout":     "Cerrar sesión",
		"site.nav.terms":      "Términos",
		"site.nav.privacy":    "Privacidad",
		"site.nav.refunds":    "Reembolsos",
		"site.menu.label":     "Menú de la cuenta",
		"site.footer.site":    "Sitio",
		"site.footer.account": "Cuenta",
		"site.footer.legal":   "Legal",
		"site.footer.note":    "Hecho con Keel: Go, templ, Tailwind y htmx. Sin Node.",
		"site.home.title":     "Go, templ, Tailwind y htmx. Sin Node.",
		"site.home.lead":      "Esta página la generó en el servidor un único binario de Go. El botón de abajo le pide al servidor un fragmento de HTML, y htmx lo coloca en la página.",
		"site.home.nothing":   "Todavía no se ha cargado nada.",
		"site.home.ask":       "Preguntar al servidor",
	})
}
