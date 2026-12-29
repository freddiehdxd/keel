// Package site is this site's own code: its routes, handlers and pages.
// Anything that should be the same on every site belongs in Keel instead.
package site

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/migrations"
)

// Migrations lists every migration source this site uses, Keel's packages
// first and the site's own last. Each source has its own numbering.
func Migrations() []db.Source {
	return []db.Source{
		{Name: "site", FS: migrations.FS},
	}
}

// Stylesheet is the asset name of the site's built CSS.
const Stylesheet = "css/site.css"

// CheckAssets returns an error if a file the site cannot work without is
// missing. The stylesheet is built by the dev runner and is not committed, so
// a binary compiled with a plain "go build" on a fresh clone would not have
// it; the server refuses to start in that case instead of serving an
// unstyled site.
func CheckAssets(a *web.Assets) error {
	if !a.Has(Stylesheet) {
		return errors.New("the stylesheet " + Stylesheet + " is missing: build with \"go run ./cmd/dev build\" (or start with \"go run ./cmd/dev run\"), which compiles the CSS first")
	}
	return nil
}

// App holds what the handlers need.
type App struct {
	// Pool is the database connection pool.
	Pool *pgxpool.Pool
	// Assets resolves and serves static files.
	Assets *web.Assets
	// Site is the site's public address, from SITE_URL.
	Site web.SiteConfig
	// Env is the mode the site runs in.
	Env config.Env
	// Log is the site's logger.
	Log *slog.Logger
	// ReloadFile is the file the dev runner touches to reload browsers. It is
	// only used in development.
	ReloadFile string
}

// Routes returns the site's HTTP handler.
func (a *App) Routes() http.Handler {
	r := chi.NewRouter()
	// Order matters: the request ID and the visitor's address come first so
	// the log line has them; panic recovery sits inside logging so a panic is
	// logged as a 500; the security headers, the cross-site check and the
	// host check run before any handler.
	r.Use(
		web.RequestID,
		web.ClientIP,
		web.LogRequests(a.Log),
		web.Recover(a.Log, nil),
		web.SecureHeaders(web.SecurityOptions{Env: a.Env}),
		web.CSRF,
		web.RequireHost(a.Site, a.Env, "/healthz", "/readyz"),
	)

	health := web.NewHealth(a.Log)
	health.Add("database", func(ctx context.Context) error { return a.Pool.Ping(ctx) })
	r.Get("/healthz", health.Live)
	r.Get("/readyz", health.Ready)

	r.Handle(web.StaticPrefix+"*", a.Assets.Handler())

	r.Get("/", a.home)
	r.Get("/fragments/greeting", a.greeting)

	// Adds the live-reload stream in development. In a production build this
	// call does nothing: the code behind it is not compiled in.
	devmode.Mount(r, a.Env, a.ReloadFile)
	return r
}

// page returns the layout settings shared by every page.
func (a *App) page(title, description string) ui.Page {
	return ui.Page{
		Title:       title,
		Description: description,
		Stylesheet:  Stylesheet,
		Assets:      a.Assets,
		Dev:         devmode.Enabled(a.Env),
	}
}
