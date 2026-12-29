// Command server is the site. One binary holds the code, the templates, the
// static files and the migrations.
//
//	server            serve the site (the default)
//	server migrate    apply database migrations, then exit
//	server check      check the settings and the database, then exit
//
// Settings come from environment variables only; see .env.example.
package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/assets"
	"github.com/freddiehdxd/keel-starter/internal/site"
)

func main() {
	os.Exit(run(os.Args[1:]))
}

// run is main with an exit code, so deferred cleanup runs before exit.
func run(args []string) int {
	command := "serve"
	if len(args) > 0 {
		command = args[0]
	}

	// Read every setting up front and report all problems together.
	l := config.NewLoader()
	env := l.Env()
	dbCfg := db.LoadConfig(l)
	webCfg := web.LoadConfig(l)
	siteCfg := web.LoadSiteConfig(l)
	reloadFile := l.String("KEEL_RELOAD_FILE", config.Optional())
	if err := l.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	// A binary built with dev-only code refuses to run outside development.
	if err := devmode.Check(env); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	log := web.NewLogger(env, os.Stderr)

	ctx := context.Background()
	pool, err := db.Open(ctx, dbCfg)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer pool.Close()

	switch command {
	case "migrate":
		applied, err := db.Migrate(ctx, pool, site.Migrations()...)
		for _, m := range applied {
			log.Info("migration applied", "source", m.Source, "file", m.File())
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "migrate:", err)
			return 1
		}
		if len(applied) == 0 {
			log.Info("database is up to date")
		}
		return 0

	case "check":
		checkCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		pending, err := db.Pending(checkCtx, pool, site.Migrations()...)
		if err != nil {
			fmt.Fprintln(os.Stderr, "check:", err)
			return 1
		}
		fmt.Printf("settings and database are fine; %d migration(s) waiting\n", len(pending))
		return 0

	case "seed":
		if seed == nil {
			fmt.Fprintln(os.Stderr, "seed is only available in development builds")
			return 2
		}
		if err := seed(ctx, pool); err != nil {
			fmt.Fprintln(os.Stderr, "seed:", err)
			return 1
		}
		log.Info("development data loaded")
		return 0

	case "serve":
		// Never serve against a database that is behind the code.
		pending, err := db.Pending(ctx, pool, site.Migrations()...)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if len(pending) > 0 {
			names := make([]string, len(pending))
			for i, m := range pending {
				names[i] = m.Source + "/" + m.File()
			}
			fmt.Fprintf(os.Stderr, "the database is behind the code: %d migration(s) waiting (%s). Run the migrate command first.\n",
				len(pending), strings.Join(names, ", "))
			return 1
		}

		staticFiles, err := siteAssets(env)
		if err == nil {
			err = site.CheckAssets(staticFiles)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		app := &site.App{Pool: pool, Assets: staticFiles, Site: siteCfg, Env: env, Log: log, ReloadFile: reloadFile}
		if err := web.Run(ctx, webCfg, app.Routes(), log); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(os.Stderr, "unknown command %q; use serve, migrate or check\n", command)
	return 2
}

// siteAssets returns Keel's static files overlaid with the site's. In
// development the site's files are read from disk on every request, so a
// rebuilt stylesheet shows without recompiling; otherwise they come from the
// binary.
func siteAssets(env config.Env) (*web.Assets, error) {
	if devmode.Enabled(env) {
		return web.NewLiveAssets(ui.Assets, fs.FS(os.DirFS("assets/static")))
	}
	return web.NewAssets(ui.Assets, assets.Static)
}
