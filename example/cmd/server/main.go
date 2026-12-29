// Command server is the site. One binary holds the code, the templates, the
// static files and the migrations.
//
//	server            serve the site (the default)
//	server migrate    apply database migrations, then exit
//	server check      check the settings, the database and Redis, then exit
//
// Settings come from environment variables only; see .env.example.
package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/web"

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
	cfg := site.LoadConfig(l)
	if err := l.Err(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	// A binary built with dev-only code refuses to run outside development.
	if err := devmode.Check(cfg.Env); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	log := web.NewLogger(cfg.Env, os.Stderr)

	ctx := context.Background()
	pool, err := db.Open(ctx, cfg.DB)
	if err != nil {
		fmt.Fprintln(os.Stderr, "database:", err)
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
		redis, err := kredis.Open(checkCtx, cfg.Redis)
		if err != nil {
			fmt.Fprintln(os.Stderr, "redis:", err)
			return 1
		}
		_ = redis.Close()
		fmt.Printf("settings, database and Redis are fine; %d migration(s) waiting\n", len(pending))
		return 0

	case "check-storage":
		// One small upload, download and delete against the configured
		// storage, and the question a browser asks before it may upload.
		driver, err := storage.Open(cfg.Storage)
		if err != nil {
			fmt.Fprintln(os.Stderr, "storage:", err)
			return 1
		}
		checkCtx, cancel := context.WithTimeout(ctx, 2*time.Minute)
		defer cancel()
		origin := cfg.Site.URL.Scheme + "://" + cfg.Site.URL.Host
		if err := storage.Check(checkCtx, driver, origin, nil, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("storage is fine")
		return 0

	case "seed":
		if seed == nil {
			fmt.Fprintln(os.Stderr, "seed is only available in development builds")
			return 2
		}
		app, err := site.New(ctx, cfg, pool, log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer app.Close()
		if err := seed(ctx, pool, app.Auth); err != nil {
			fmt.Fprintln(os.Stderr, "seed:", err)
			return 1
		}
		log.Info("development data loaded", "login", site.DevEmail)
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
		app, err := site.New(ctx, cfg, pool, log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// After the server stops accepting requests, let running jobs finish.
		defer app.Close()
		app.Start()
		if err := web.Run(ctx, cfg.Web, app.Routes(), log); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		return 0
	}

	fmt.Fprintf(os.Stderr, "unknown command %q; use serve, migrate, check or check-storage\n", command)
	return 2
}
