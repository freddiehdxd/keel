package site

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/web"
)

// render writes a templ component as an HTML response.
func (a *App) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		a.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// home serves the home page.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	a.render(w, r, homePage(a.page("Keel starter", "A site built on Keel: Go, templ, Tailwind and htmx, with no Node.")))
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
		http.Error(w, "The greeting could not be loaded. Try again.", http.StatusInternalServerError)
		return
	}
	d.PostgresVersion, _, _ = strings.Cut(d.PostgresVersion, " ")
	d.At = time.Now()
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, r, greetingFragment(d))
}

// Seed loads development data: three greetings, once. Running it again
// changes nothing.
func Seed(ctx context.Context, pool *pgxpool.Pool) error {
	_, err := pool.Exec(ctx, `
		insert into greetings (body)
		select g from unnest($1::text[]) as g
		where not exists (select 1 from greetings)`,
		[]string{"Hello from Keel", "Server-rendered, no Node", "htmx asked, Go answered"})
	return err
}
