package site

import (
	"context"
	"net/http"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/api"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
)

// render writes a templ component as an HTML response.
func (a *App) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		a.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// show writes a page of the site inside its layout.
func (a *App) show(w http.ResponseWriter, r *http.Request, p ui.Page, content templ.Component) {
	a.render(w, r, a.frame(r, p, content))
}

// home serves the home page. Every page of the site follows this shape:
// a.view gives the page its title and description, a.show puts a templ
// component inside the site's layout.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, Name, "A new site built on Keel.")
	// Structured data tells search engines what the site is and who runs it.
	p.JSONLD = []any{
		seo.WebSite(Name, a.SEO.Abs("/")),
		seo.Organization(Name, a.SEO.Abs("/"), ""),
	}
	a.show(w, r, p, homePage(devmode.Enabled(a.Env)))
}

// sitemap lists the pages search engines should know about. A real site
// adds its content here, read from the database.
func (a *App) sitemap(context.Context) ([]seo.Entry, error) {
	// Each page is listed once per language it is offered in.
	return a.Langs.Sitemap([]seo.Entry{
		{Path: "/"},
		{Path: "/terms", LastMod: legalUpdated},
		{Path: "/privacy", LastMod: legalUpdated},
		{Path: "/refunds", LastMod: legalUpdated}, // keel:payments
	}), nil
}

// The development account the seed creates. It exists only where the seed
// command is run, which is never on a server.
const (
	DevEmail    = "dev@example.com"
	DevPassword = "keel dev password"
)

// Seed loads development data: one admin account (DevEmail with
// DevPassword). Add the site's own sample rows here. Running it again
// changes nothing.
func Seed(ctx context.Context, _ *pgxpool.Pool, accounts *auth.Service) error {
	_, err := accounts.CreateVerifiedUser(ctx, DevEmail, DevPassword, auth.RoleAdmin)
	return err
}

// legalPage serves one of the legal pages.
func (a *App) legalPage(which string) http.HandlerFunc {
	pages := map[string]struct {
		title, description string
		content            templ.Component
	}{
		"terms":   {"Terms of service", "The agreement between you and us when you use this site.", termsPage()},
		"privacy": {"Privacy policy", "What this site knows about you, why, and what you can do about it.", privacyPage()},
		"refunds": {"Refund policy", "When you can get your money back, and how to ask.", refundsPage()}, // keel:payments
	}
	page := pages[which]
	return func(w http.ResponseWriter, r *http.Request) {
		a.show(w, r, a.view(w, r, page.title+" · "+Name, page.description), page.content)
	}
}

// keel:api begin

// apiMe answers GET /api/v1/me: whose token this is.
func (a *App) apiMe(w http.ResponseWriter, r *http.Request) {
	u := auth.CurrentUser(r.Context())
	api.JSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email})
}

// keel:api end
