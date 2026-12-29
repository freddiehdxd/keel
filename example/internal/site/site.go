// Package site is this site's own code: its settings, routes, handlers and
// pages. Anything that should be the same on every site belongs in Keel
// instead.
package site

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/ui/kitchensink"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/assets"
	"github.com/freddiehdxd/keel-starter/migrations"
)

// Name is the site's name, shown on the account screens and in emails.
const Name = "Keel Starter"

// Stylesheet is the asset name of the site's built CSS.
const Stylesheet = "css/site.css"

// Migrations lists every migration source this site uses, Keel's packages
// first and the site's own last. Each source has its own numbering.
func Migrations() []db.Source {
	return []db.Source{
		auth.Migrations,
		{Name: "site", FS: migrations.FS},
	}
}

// Config is every setting the site reads. Each part is loaded by the package
// that uses it.
type Config struct {
	Env        config.Env
	DB         db.Config
	Web        web.Config
	Site       web.SiteConfig
	Redis      kredis.Config
	MailFrom   string
	SMTP       *mail.Config // nil in development, where mail is captured
	Turnstile  cloudflare.TurnstileConfig
	Google     *auth.GoogleConfig
	ReloadFile string
}

// LoadConfig reads the site's settings. The caller checks l.Err() once, so
// every problem is reported together.
func LoadConfig(l *config.Loader) Config {
	cfg := Config{
		Env:        l.Env(),
		DB:         db.LoadConfig(l),
		Web:        web.LoadConfig(l),
		Site:       web.LoadSiteConfig(l),
		Redis:      kredis.LoadConfig(l),
		ReloadFile: l.String("KEEL_RELOAD_FILE", config.Optional()),
	}
	cfg.Turnstile = cloudflare.LoadTurnstileConfig(l, cfg.Env)
	cfg.Google = auth.LoadGoogleConfig(l)
	if devmode.Enabled(cfg.Env) {
		// In development nothing is sent; only the sender's name is needed.
		cfg.MailFrom = mail.LoadFrom(l)
	} else {
		smtp := mail.LoadConfig(l)
		cfg.MailFrom, cfg.SMTP = smtp.From, &smtp
	}
	return cfg
}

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
	// Redis holds sessions and rate limits.
	Redis *kredis.Client
	// Assets resolves and serves static files.
	Assets *web.Assets
	// Site is the site's public address, from SITE_URL.
	Site web.SiteConfig
	// Env is the mode the site runs in.
	Env config.Env
	// Log is the site's logger.
	Log *slog.Logger
	// Auth runs the account flows.
	Auth *auth.Service
	// Limiter limits requests by client.
	Limiter *ratelimit.Limiter
	// Turnstile is the bot check on the forms that send email.
	Turnstile *cloudflare.Turnstile
	// Capture holds the mail a development build would have sent. Nil
	// outside development.
	Capture *mail.Capture
	// Queue sends mail in the background.
	Queue *mail.Queue
	// ReloadFile is the file the dev runner touches to reload browsers. It is
	// only used in development.
	ReloadFile string
}

// mailDir is where captured mail is kept in development, relative to the
// site's folder.
var mailDir = filepath.Join(".keel", "mail")

// New connects everything the site needs and returns the App. Call Close
// when the server has stopped.
func New(ctx context.Context, cfg Config, pool *pgxpool.Pool, log *slog.Logger) (*App, error) {
	a := &App{Pool: pool, Site: cfg.Site, Env: cfg.Env, Log: log, ReloadFile: cfg.ReloadFile}

	var err error
	if a.Redis, err = kredis.Open(ctx, cfg.Redis); err != nil {
		return nil, err
	}
	a.Limiter = ratelimit.New(a.Redis)
	a.Turnstile = cloudflare.NewTurnstile(cfg.Turnstile, cfg.Site.URL.Hostname(), nil)

	// Mail: captured to disk in development, sent by SMTP everywhere else.
	// Either way it goes through a queue, so a request never waits for it.
	var sender mail.Sender
	if devmode.Enabled(cfg.Env) {
		if a.Capture, err = mail.NewCapture(mailDir, cfg.MailFrom); err != nil {
			return nil, err
		}
		sender = a.Capture
	} else if sender, err = mail.NewSMTP(*cfg.SMTP); err != nil {
		return nil, err
	}
	a.Queue = mail.NewQueue(sender, log)

	a.Auth = auth.New(pool, a.Redis, a.Limiter, authweb.NewNotifier(a.Queue, cfg.Site, Name, log), log, auth.Options{
		// Plain-HTTP cookies exist only in a development build on loopback.
		Insecure: devmode.Enabled(cfg.Env),
	})
	a.Auth.EnableGoogle(cfg.Google, cfg.Site.Abs(authweb.GoogleCallbackPath))

	// In development the site's files are read from disk on every request,
	// so a rebuilt stylesheet shows without recompiling; otherwise they come
	// from the binary.
	if devmode.Enabled(cfg.Env) {
		a.Assets, err = web.NewLiveAssets(ui.Assets, fs.FS(os.DirFS("assets/static")))
	} else {
		a.Assets, err = web.NewAssets(ui.Assets, assets.Static)
	}
	if err != nil {
		return nil, err
	}
	return a, CheckAssets(a.Assets)
}

// Close sends any mail still queued, for up to ten seconds, and closes
// Redis. Call it after the HTTP server has stopped.
func (a *App) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if a.Queue != nil {
		if err := a.Queue.Close(ctx); err != nil {
			a.Log.Error("mail queue did not drain", "error", err.Error())
		}
	}
	if a.Redis != nil {
		_ = a.Redis.Close()
	}
}

// Routes returns the site's HTTP handler.
func (a *App) Routes() http.Handler {
	policy := web.SecurityOptions{Env: a.Env}
	if a.Turnstile.Enabled() {
		policy.FrameSources = []string{cloudflare.TurnstileOrigin}
	}

	r := chi.NewRouter()
	// Order matters: the request ID and the visitor's address come first so
	// the log line has them; panic recovery sits inside logging so a panic is
	// logged as a 500; the security headers, the cross-site check and the
	// host check run before any handler.
	r.Use(
		web.RequestID,
		web.ClientIP,
		web.LogRequests(a.Log),
		web.Recover(a.Log),
		web.SecureHeaders(policy),
		web.CSRF,
		web.RequireHost(a.Site, a.Env, "/healthz", "/readyz"),
	)

	health := web.NewHealth(a.Log)
	health.Add("database", func(ctx context.Context) error { return a.Pool.Ping(ctx) })
	health.Add("redis", func(ctx context.Context) error { return a.Redis.Ping(ctx).Err() })
	r.Get("/healthz", health.Live)
	r.Get("/readyz", health.Ready)
	r.Handle(web.StaticPrefix+"*", a.Assets.Handler())

	// Everything below knows who is logged in. Static files and health
	// checks above do not need to, and so never touch the session store.
	r.Group(func(r chi.Router) {
		r.Use(a.Auth.LoadUser)

		r.Get("/", a.home)
		r.Get("/fragments/greeting", a.greeting)
		r.With(a.Auth.RequireLogin(authweb.LoginPath)).Get("/members", a.members)

		accounts := authweb.Config{
			Auth:      a.Auth,
			Turnstile: a.Turnstile,
			Limiter:   a.Limiter,
			SiteName:  Name,
			Page:      a.page,
			Log:       a.Log,
		}
		authweb.Mount(r, accounts)

		// Development only. In a production build these calls do nothing:
		// the code behind them is not compiled in.
		kitchensink.Mount(r, a.Env, a.page)
		devmode.MountMail(r, a.Env, a.Capture, a.Assets.Path(Stylesheet))
		devmode.Mount(r, a.Env, a.ReloadFile)
	})
	return r
}

// page returns the layout settings shared by every page.
func (a *App) page(r *http.Request, title string) ui.Page {
	return ui.Page{
		Meta:       seo.Meta{Title: title},
		Stylesheet: Stylesheet,
		Assets:     a.Assets,
		Dev:        devmode.Enabled(a.Env),
	}
}
