package site

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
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

// home serves the home page.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "Keel starter", "A site built on Keel: Go, templ, Tailwind and htmx, with no Node.")
	// Structured data tells search engines what the site is and who runs it.
	p.JSONLD = []any{
		seo.WebSite(Name, a.SEO.Abs("/")),
		seo.Organization(Name, a.SEO.Abs("/"), ""),
	}
	a.show(w, r, p, homePage())
}

// aboutPublished is when the about page was written. A real site reads such
// dates from its content.
var aboutPublished = time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

// about serves the sample content page. It carries every tag a search engine
// or a link preview reads: description, canonical address, Open Graph,
// Twitter card and structured data.
func (a *App) about(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "About · "+Name, "What Keel is, why it has no Node in it, and what every site built on it starts with.")
	p.Type = "article"
	p.Published, p.Modified = aboutPublished, aboutPublished
	p.JSONLD = []any{
		seo.Article(seo.ArticleData{Headline: "About " + Name, URL: p.Canonical, Published: aboutPublished, Modified: aboutPublished}),
		seo.BreadcrumbList(seo.Crumb{Name: "Home", URL: a.SEO.Abs("/")}, seo.Crumb{Name: "About", URL: p.Canonical}),
	}
	a.show(w, r, p, aboutPage())
}

// sitemap lists the pages search engines should know about. A real site
// adds its content here, read from the database.
func (a *App) sitemap(context.Context) ([]seo.Entry, error) {
	return []seo.Entry{
		{Path: "/"},
		{Path: "/about", LastMod: aboutPublished},
	}, nil
}

// members serves a page only logged-in visitors can see.
func (a *App) members(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "Members area · "+Name, "")
	p.NoIndex = true
	a.show(w, r, p, membersPage(auth.CurrentUser(r.Context())))
}

// greetingData is what the greeting fragment shows.
type greetingData struct {
	// Body is a greeting from the database, or a default.
	Body string
	// PostgresVersion is the server's major version, read with the same query.
	PostgresVersion string
	// At is when the fragment was rendered.
	At time.Time
}

// greeting serves the fragment the home page's button loads with htmx. It
// reads from Postgres to show the whole chain working: browser, htmx, Go,
// database, templ.
func (a *App) greeting(w http.ResponseWriter, r *http.Request) {
	web.VaryHTMX(w)
	if !web.IsHTMX(r) {
		// Someone opened the fragment's URL directly; send them to the page.
		http.Redirect(w, r, "/", http.StatusSeeOther)
		return
	}
	var d greetingData
	err := a.Pool.QueryRow(r.Context(), `
		select coalesce((select body from greetings order by random() limit 1), $1),
		       current_setting('server_version')`,
		"Hello from Keel").Scan(&d.Body, &d.PostgresVersion)
	if err != nil {
		a.Log.Error("greeting query failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	d.PostgresVersion, _, _ = strings.Cut(d.PostgresVersion, " ")
	d.At = time.Now()
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, r, greetingFragment(d))
}

// The development account the seed creates. It exists only where the seed
// command is run, which is never on a server.
const (
	DevEmail    = "dev@example.com"
	DevPassword = "keel dev password"
)

// Seed loads development data: three greetings and one admin account
// (DevEmail with DevPassword). Running it again changes nothing.
func Seed(ctx context.Context, pool *pgxpool.Pool, accounts *auth.Service) error {
	_, err := pool.Exec(ctx, `
		insert into greetings (body)
		select g from unnest($1::text[]) as g
		where not exists (select 1 from greetings)`,
		[]string{"Hello from Keel", "Server-rendered, no Node", "htmx asked, Go answered"})
	if err != nil {
		return err
	}
	_, err = accounts.CreateVerifiedUser(ctx, DevEmail, DevPassword, auth.RoleAdmin)
	return err
}
