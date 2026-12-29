// Command server is the site. One binary holds the code, the templates, the
// static files and the migrations.
//
//	server                      serve the site (the default)
//	server migrate              apply database migrations, then exit
//	server check                check the settings, the database and Redis, then exit
//	server backup               make a database backup now (needs BACKUP_R2_BUCKET)
//	server restore-check        restore the newest backup into a scratch database and check it
//
// Two more commands exist on a site that has the piece they belong to, and
// are described where they are handled below: check-storage (file uploads)
// and make-admin <email> (the admin panel).
//
// Settings come from environment variables only; see .env.example.
package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/ops"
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

	// keel:uploads begin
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
	// keel:uploads end

	// keel:admin begin
	case "make-admin":
		// The first admin: the person signs up on the site, then this is
		// run on the server by someone who has access to it. Nothing in a
		// request can reach it.
		if len(args) != 2 {
			fmt.Fprintln(os.Stderr, "usage: server make-admin <email>")
			return 2
		}
		app, err := site.New(ctx, cfg, pool, log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer app.Close()
		user, err := app.Auth.GrantAdmin(auth.AsOperator(ctx, "make-admin command"), args[1])
		if errors.Is(err, auth.ErrUserNotFound) {
			fmt.Fprintln(os.Stderr, "there is no account with that email address; sign up on the site first, then run this again")
			return 1
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "make-admin:", err)
			return 1
		}
		fmt.Printf("%s is now an admin. The admin panel asks for two-step login; set it up on the account page.\n", user.Email)
		return 0
	// keel:admin end

	case "backup", "restore-check":
		// The backup's own table is created first, so that a backup can be
		// taken before the site's other migrations run: the deploy command
		// relies on that.
		if _, err := db.Migrate(ctx, pool, ops.Migrations); err != nil {
			fmt.Fprintln(os.Stderr, "backup:", err)
			return 1
		}
		app, err := site.New(ctx, cfg, pool, log)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		defer app.Close()
		if app.Backups == nil {
			fmt.Fprintln(os.Stderr, "backups are off: set BACKUP_R2_BUCKET (see .env.example)")
			return 1
		}
		if command == "backup" {
			b, err := app.Backups.Run(ctx)
			if err != nil {
				fmt.Fprintln(os.Stderr, "backup:", err)
				return 1
			}
			fmt.Printf("backup stored: %s (%d bytes)\n", b.Key, b.Size)
			return 0
		}
		report, err := app.Backups.RestoreCheck(ctx)
		if err != nil {
			fmt.Fprintln(os.Stderr, "restore-check:", err)
			return 1
		}
		fmt.Printf("the backup %s restores: %d migrations, %d tables, in %s\n", report.Backup.Key, report.Migrations, report.Tables, report.Took.Round(time.Second))
		return 0

	case "seed":
		if seed == nil {
			fmt.Fprintln(os.Stderr, "seed is only available in development builds")
			return 2
		}
		// CreateVerifiedUser only needs the database. The first seed runs
		// before the dev server has generated any page assets.
		accounts := auth.New(pool, nil, nil, nil, log, auth.Options{})
		if err := seed(ctx, pool, accounts); err != nil {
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
		// A database a newer release has migrated is fine to run on (that is
		// what going back to an earlier release needs), but worth saying.
		if ahead, err := db.Ahead(ctx, pool, site.Migrations()...); err == nil && len(ahead) > 0 {
			log.Warn("the database has migrations this release does not know; it was migrated by a newer release", "migrations", strings.Join(ahead, ", "))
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

	fmt.Fprintf(os.Stderr, "unknown command %q; the commands are listed at the top of cmd/server/main.go\n", command)
	return 2
}
