// Package site is this site's own code: its routes, handlers and pages.
// Anything that should be the same on every site belongs in Keel instead.
package site

import (
	"context"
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

// App holds what the handlers need.
type App struct {
	// Pool is the database connection pool.
	Pool *pgxpool.Pool
	// Assets resolves and serves static files.
	Assets *web.Assets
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
	r.Use(web.RequestID, web.LogRequests(a.Log), web.Recover(a.Log, nil))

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
		Assets:      a.Assets,
		Dev:         devmode.Enabled(a.Env),
	}
}
