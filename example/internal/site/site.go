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
	"sync"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/admin"
	"github.com/freddiehdxd/keel/api"
	"github.com/freddiehdxd/keel/apiweb"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/i18n"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/legal"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/mail/outbox"
	"github.com/freddiehdxd/keel/media"
	"github.com/freddiehdxd/keel/ops"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/payments/stripe"
	"github.com/freddiehdxd/keel/paymentsweb"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/settings"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/storageweb"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/ui/kitchensink"
	"github.com/freddiehdxd/keel/web"

	"github.com/freddiehdxd/keel-starter/assets"
	"github.com/freddiehdxd/keel-starter/migrations"
)

// Name is the site's name, shown on the account screens and in emails.
const Name = "Keel Starter"

// Slug is the site's short name, used where a name must be plain: the
// folder its backups are kept under.
const Slug = "keel-starter"

// Locale is the site's language and region, as link previews want it.
const Locale = "en_GB"

// Stylesheet is the asset name of the site's built CSS.
const Stylesheet = "css/site.css"

// Migrations lists every migration source this site uses, Keel's packages
// first and the site's own last. Each source has its own numbering.
func Migrations() []db.Source {
	return []db.Source{
		auth.Migrations,
		storage.Migrations,
		jobs.Migrations,
		outbox.Migrations,
		settings.Migrations,
		admin.Migrations,
		api.Migrations,
		ops.Migrations,
		payments.Migrations,
		{Name: "site", FS: migrations.FS},
	}
}

// Config is every setting the site reads. Each part is loaded by the package
// that uses it.
type Config struct {
	Env       config.Env
	DB        db.Config
	Web       web.Config
	Site      web.SiteConfig
	Redis     kredis.Config
	MailFrom  string
	SMTP      *mail.Config // nil in development, where mail is captured
	Turnstile cloudflare.TurnstileConfig
	Google    *auth.GoogleConfig
	SEO       seo.Config
	Storage   storage.Config
	Media     media.Options
	// AuthKey encrypts the two-step login secrets.
	AuthKey auth.SecretKey
	// Alerts says where problems are reported.
	Alerts ops.AlertConfig
	// Backups is nil when backups are off.
	Backups *ops.BackupConfig
	// MetricsToken lets another machine read /metrics.
	MetricsToken config.Secret
	// Stripe is nil on a site that takes no card payments.
	Stripe *stripe.Config
	// StripePrices are Stripe's ids for the recurring prices, by the
	// site's own price id.
	StripePrices map[string]string
	ReloadFile   string
}

// devAuthKey stands in for AUTH_SECRET_KEY on a developer's machine, so
// two-step login can be tried without setting anything. It is public, and
// so it is only ever used by a development build.
var devAuthKey = auth.SecretKey("keel-dev-only-key-not-a-secret!!")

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
	cfg.SEO = seo.LoadConfig(l, cfg.Env)
	// The disk driver is for a developer's machine: a production build
	// reports STORAGE_DRIVER=disk as a problem instead of starting with it.
	cfg.Storage = storage.LoadConfig(l, devmode.Enabled(cfg.Env))
	cfg.Media = media.LoadOptions(l)
	cfg.AuthKey = auth.LoadSecretKey(l)
	if len(cfg.AuthKey) == 0 {
		if devmode.Enabled(cfg.Env) {
			cfg.AuthKey = devAuthKey
		} else {
			// The admin panel will not open on a password alone.
			l.Problem("AUTH_SECRET_KEY is not set: it is needed for two-step login, which the admin panel requires (make one with: openssl rand -base64 32)")
		}
	}
	cfg.Alerts = ops.LoadAlertConfig(l)
	cfg.Backups = ops.LoadBackupConfig(l)
	cfg.MetricsToken = ops.LoadMetricsToken(l)
	cfg.Stripe = stripe.LoadConfig(l)
	// A recurring price needs Stripe's id for it (price_...). Without one
	// the price is simply shown as not on sale.
	cfg.StripePrices = map[string]string{
		PriceProMonthly: l.String("STRIPE_PRICE_PRO_MONTHLY", config.Optional()),
		PriceProYearly:  l.String("STRIPE_PRICE_PRO_YEARLY", config.Optional()),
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
	// SEO holds what every page tells search engines and link previews:
	// the site's name and address, and whether it may be indexed at all.
	SEO seo.Site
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
	// Jobs is the background job queue.
	Jobs *jobs.Queue
	// Mail sends email through the job queue and keeps the mail log.
	Mail *outbox.Outbox
	// Files takes uploads and keeps the record of stored files.
	Files *storage.Service
	// Media says where ffmpeg is, for the video job.
	Media media.Options
	// VideoMax is the free video limit. Zero means 30 minutes. Pro doubles it.
	VideoMax time.Duration
	// Settings holds what an admin changes while the site runs.
	Settings *settings.Store
	// Langs is the languages the site is offered in.
	Langs *i18n.Bundle
	// Consents is the cookie banner and what each visitor answered.
	Consents *legal.Consents
	// Tokens are the personal access tokens of the JSON API.
	Tokens *api.Service
	// Admin is the admin panel.
	Admin *admin.Admin
	// Alerts reports problems to the site's owner.
	Alerts *ops.Alerter
	// Metrics counts requests and reads gauges for /metrics.
	Metrics *ops.Metrics
	// Backups makes and checks database backups; nil when they are off.
	Backups *ops.Backups
	// Pay is what the site sells and what each account is entitled to.
	Pay *payments.Service
	// metricsToken lets another machine read /metrics.
	metricsToken config.Secret
	// ReloadFile is the file the dev runner touches to reload browsers. It is
	// only used in development.
	ReloadFile string

	// stop ends the background workers; stopped is closed when they have
	// finished.
	stop    context.CancelFunc
	stopped chan struct{}
	once    sync.Once
}

// mailDir is where captured mail is kept in development, relative to the
// site's folder.
var mailDir = filepath.Join(".keel", "mail")

// Parts is what Build puts a site together from: the connections and
// outside services, already opened. New fills it in from the settings; a
// test fills it in with stand-ins.
type Parts struct {
	// Pool is the database, with Migrations applied.
	Pool *pgxpool.Pool
	// Redis holds sessions and rate limits.
	Redis *kredis.Client
	// Assets are the site's static files.
	Assets *web.Assets
	// Site is the site's public address.
	Site web.SiteConfig
	// Env is the mode the site runs in.
	Env config.Env
	// Log is the site's logger.
	Log *slog.Logger
	// Sender delivers email: SMTP, the development capture, or a stand-in.
	Sender mail.Sender
	// Driver is where uploaded files are kept.
	Driver storage.Driver
	// Turnstile is the bot check's settings.
	Turnstile cloudflare.TurnstileConfig
	// Google is the Google login's settings, or nil.
	Google *auth.GoogleConfig
	// Auth are the account settings.
	Auth auth.Options
	// Media says where ffmpeg is.
	Media media.Options
	// NoIndex keeps the site out of search engines.
	NoIndex bool
	// Alerts says where problems are reported. Its Sender is filled in by
	// Build with the direct sender, so an alert about the job queue does
	// not depend on the job queue.
	Alerts ops.AlertConfig
	// Backups is nil when backups are off; DatabaseURL is what pg_dump is
	// pointed at.
	Backups     *ops.BackupConfig
	DatabaseURL config.Secret
	// MetricsToken lets another machine read /metrics.
	MetricsToken config.Secret
	// Providers are the ways the site takes money: Stripe, when it is set
	// up. StripePrices are Stripe's ids for the recurring prices.
	Providers    []payments.Provider
	StripePrices map[string]string
}

// New opens everything the settings name and returns the App. Call Start to
// begin background work, and Close when the server has stopped.
func New(ctx context.Context, cfg Config, pool *pgxpool.Pool, log *slog.Logger) (*App, error) {
	p := Parts{
		Pool: pool, Site: cfg.Site, Env: cfg.Env, Log: log,
		Turnstile: cfg.Turnstile, Google: cfg.Google, Media: cfg.Media, NoIndex: cfg.SEO.NoIndex,
		Alerts: cfg.Alerts, Backups: cfg.Backups, DatabaseURL: cfg.DB.URL, MetricsToken: cfg.MetricsToken,
		// Plain-HTTP cookies exist only in a development build on loopback.
		Auth: auth.Options{Insecure: devmode.Enabled(cfg.Env), SecretKey: cfg.AuthKey},
	}
	var err error
	if p.Redis, err = kredis.Open(ctx, cfg.Redis); err != nil {
		return nil, err
	}

	// Card payments through Stripe, when its key is set.
	if cfg.Stripe != nil {
		card, err := stripe.New(cfg.Stripe, cfg.Env, log)
		if err != nil {
			return nil, err
		}
		p.Providers, p.StripePrices = []payments.Provider{card}, cfg.StripePrices
	}

	// Mail: captured to disk in development, sent by SMTP everywhere else.
	var capture *mail.Capture
	if devmode.Enabled(cfg.Env) {
		if capture, err = mail.NewCapture(mailDir, cfg.MailFrom); err != nil {
			return nil, err
		}
		p.Sender = capture
	} else if p.Sender, err = mail.NewSMTP(*cfg.SMTP); err != nil {
		return nil, err
	}

	// Files: Cloudflare R2, or a folder in development.
	if p.Driver, err = storage.Open(cfg.Storage); err != nil {
		return nil, err
	}

	// In development the site's files are read from disk on every request,
	// so a rebuilt stylesheet shows without recompiling; otherwise they come
	// from the binary.
	if devmode.Enabled(cfg.Env) {
		p.Assets, err = web.NewLiveAssets(append(KeelAssets(), fs.FS(os.DirFS("assets/static")))...)
	} else {
		p.Assets, err = web.NewAssets(append(KeelAssets(), assets.Static)...)
	}
	if err != nil {
		return nil, err
	}
	if err := CheckAssets(p.Assets); err != nil {
		return nil, err
	}

	a, err := Build(p)
	if err != nil {
		return nil, err
	}
	a.Capture = capture
	a.ReloadFile = cfg.ReloadFile
	return a, nil
}

// KeelAssets lists the static files of every Keel package this site uses:
// the components' script and styles, the upload dropzone, the cookie banner
// and the token page's copy button.
func KeelAssets() []fs.FS {
	return []fs.FS{ui.Assets, storageweb.Assets, legal.Assets, apiweb.Assets}
}

// The queues background jobs run on, and how many of each run at once.
// Mail and media have workers of their own so that a long video cannot hold
// up a password reset email.
var pools = jobs.Pools{jobs.DefaultQueue: 2, outbox.JobQueue: 2, queueMedia: 1}

// queueMedia is the queue video processing runs on.
const queueMedia = "media"

// Build puts the site together from its parts. Nothing runs in the
// background until Start.
func Build(p Parts) (*App, error) {
	a := &App{
		Pool: p.Pool, Redis: p.Redis, Assets: p.Assets, Site: p.Site, Env: p.Env, Log: p.Log, Media: p.Media,
		SEO:          seo.Site{Name: Name, URL: p.Site.URL, Locale: Locale, NoIndex: p.NoIndex},
		metricsToken: p.MetricsToken,
	}
	a.Limiter = ratelimit.New(a.Redis)
	a.Turnstile = cloudflare.NewTurnstile(p.Turnstile, p.Site.URL.Hostname(), nil)
	a.Settings = settings.New(a.Pool, settings.Options{})

	// The languages the site is offered in. English has no prefix; Spanish
	// lives under /es/. Paths that have no language versions are skipped.
	a.Langs = i18n.New(i18n.Options{
		Languages: []string{"en", "es"},
		Names:     map[string]string{"en": "English", "es": "Español"},
		Locales:   map[string]string{"en": Locale, "es": "es_MX"},
		Skip:      []string{"/admin", "/api/", storageweb.DefaultPath, storage.DiskPath, legal.DefaultPath, paymentsweb.WebhookPrefix},
		Secure:    p.Site.Secure(),
	})

	// The cookie banner. This site sets no optional cookies of its own; the
	// one category shows how a site that adds analytics would ask.
	a.Consents = legal.New(legal.Options{
		Categories: []legal.Category{legal.Analytics},
		Secure:     p.Site.Secure(),
		Assets:     a.Assets,
		PolicyHref: "/privacy",
		Endpoint:   legal.DefaultPath,
	})

	// Problems are reported by email, and to a webhook when one is set.
	// Alerts go through the direct sender, not the job queue, so that a
	// broken queue can still say so.
	var err error
	p.Alerts.Sender, p.Alerts.SiteName = p.Sender, Name
	p.Alerts.Route = routePattern
	if a.Alerts, err = ops.NewAlerter(p.Alerts, a.Log); err != nil {
		return nil, err
	}
	a.Metrics = ops.NewMetrics(ops.MetricsOptions{Route: routePattern})
	ops.PoolGauges(a.Metrics, a.Pool)
	if p.Backups != nil {
		driver, err := p.Backups.Driver()
		if err != nil {
			return nil, err
		}
		if a.Backups, err = ops.NewBackups(a.Pool, driver, p.DatabaseURL, a.Log, p.Backups.Options(Slug)); err != nil {
			return nil, err
		}
		ops.BackupGauges(a.Metrics, a.Backups)
	}

	// Background jobs. A job that is given up is logged by the queue and
	// reported; the video job also tells the member on their page.
	a.Jobs = jobs.New(a.Pool, a.Log, jobs.Options{OnGiveUp: func(j jobs.Job, reason error) {
		a.jobGivenUp(j, reason)
		a.Alerts.JobGivenUp(j.Kind, j.ID, j.Attempts, reason.Error())
	}})
	a.jobGauges()

	// Mail goes through the job queue, so a request never waits for it and
	// waiting mail survives a restart.
	a.Mail = outbox.New(a.Pool, a.Jobs, p.Sender, a.Log, outbox.Options{})

	a.Auth = auth.New(a.Pool, a.Redis, a.Limiter, authweb.NewNotifier(a.Mail, p.Site, Name, a.Log), a.Log, p.Auth)
	a.Auth.EnableGoogle(p.Google, p.Site.Abs(authweb.GoogleCallbackPath))

	a.Files = a.newFiles(p.Driver)
	// Deleting an account marks its files for deletion and removes its
	// videos in the same transaction.
	a.Auth.OnDelete(a.Files.DeleteOwner)
	a.Auth.OnDelete(deleteVideosOf)

	// What the site sells. The rest of the site asks one question of it:
	// a.Pay.Entitled(ctx, userID, "pro").
	a.Pay = payments.New(a.Pool, a.Log, payments.Options{Providers: p.Providers, Plans: Plans(p.StripePrices)})
	// Deleting an account ends its subscriptions and removes its records;
	// the payments themselves are kept, without the account, for the books.
	a.Auth.OnDelete(a.Pay.DeleteOwner)

	// Personal access tokens for the JSON API.
	a.Tokens = api.New(a.Pool, a.Log, api.Options{Scopes: []api.Scope{
		{Name: ScopeFilesRead, Description: "See your files"},
		{Name: ScopeFilesWrite, Description: "Add files"},
	}})

	a.registerJobs()
	a.buildAdmin()
	return a, nil
}

// The site's own ids for what it sells.
const (
	// PlanPro is the one paid plan; it grants "pro".
	PlanPro = "pro"
	// PriceProMonthly and PriceProYearly are subscriptions.
	PriceProMonthly = "pro-monthly"
	PriceProYearly  = "pro-yearly"
	// PricePro30Days is thirty days of access, paid once. It does not renew
	// by itself; the member is reminded before it runs out.
	PricePro30Days = "pro-30d"
)

// Plans is the site's catalog: what it sells and for how much. stripePrices
// holds Stripe's ids for the recurring prices. Change this function to
// change what the site sells; the pricing and billing pages follow.
func Plans(stripePrices map[string]string) []payments.Plan {
	return []payments.Plan{{
		ID:          PlanPro,
		Name:        "Pro",
		Description: "For people who use this every day.",
		Features:    []string{"Everything in the free plan", "Longer videos (60 minutes instead of 30)", "Help by email within a day"},
		Grants:      []string{PlanPro},
		Prices: []payments.Price{
			{ID: PriceProMonthly, Amount: 900, Currency: "usd", Every: payments.Month, Refs: map[string]string{stripe.Name: stripePrices[PriceProMonthly]}},
			{ID: PriceProYearly, Amount: 9000, Currency: "usd", Every: payments.Year, Refs: map[string]string{stripe.Name: stripePrices[PriceProYearly]}},
			{ID: PricePro30Days, Amount: 1200, Currency: "usd", Period: 30 * 24 * time.Hour},
		},
	}}
}

// billing is how the billing screens, the receipts and the renewal
// reminders are set up; the routes and the daily reminder job share it.
func (a *App) billing() paymentsweb.Config {
	return paymentsweb.Config{
		Payments: a.Pay, Limiter: a.Limiter, Log: a.Log, Page: a.page, Layout: a.frame,
		Sender: a.Mail, SiteName: Name, Site: a.Site,
		// Receipts and reminders go to the account's address as it is now.
		Email: func(ctx context.Context, userID int64) (string, error) {
			u, err := a.Auth.UserByID(ctx, userID)
			if errors.Is(err, auth.ErrUserNotFound) {
				return "", nil
			}
			if err != nil {
				return "", err
			}
			return u.Email, nil
		},
	}
}

// The things an access token can be allowed to do.
const (
	ScopeFilesRead  = "files:read"
	ScopeFilesWrite = "files:write"
)

// routePattern names a request's route for the metrics and the alerts: the
// pattern it matched, such as "/files/{id}/download", never the address
// the visitor typed.
func routePattern(r *http.Request) string {
	if rc := chi.RouteContext(r.Context()); rc != nil {
		return rc.RoutePattern()
	}
	return ""
}

// jobGauges adds the job queue's numbers to /metrics.
func (a *App) jobGauges() {
	for _, queue := range []string{jobs.DefaultQueue, outbox.JobQueue, queueMedia} {
		stat := func(pick func(jobs.QueueStats) float64) func(context.Context) (float64, error) {
			return func(ctx context.Context) (float64, error) {
				all, err := a.Jobs.Stats(ctx)
				if err != nil {
					return 0, err
				}
				for _, s := range all {
					if s.Queue == queue {
						return pick(s), nil
					}
				}
				return 0, nil
			}
		}
		labels := map[string]string{"queue": queue}
		a.Metrics.Gauge("keel_jobs_waiting", "Jobs waiting to run.", labels, stat(func(s jobs.QueueStats) float64 { return float64(s.Waiting) }))
		a.Metrics.Gauge("keel_jobs_failed", "Jobs given up and kept for review.", labels, stat(func(s jobs.QueueStats) float64 { return float64(s.Failed) }))
		a.Metrics.Gauge("keel_jobs_oldest_waiting_seconds", "How long the oldest due job has waited.", labels, stat(func(s jobs.QueueStats) float64 { return s.OldestWaiting.Seconds() }))
	}
}

// buildAdmin sets up the admin panel: Keel's standard sections, then the
// site's own. Adding a section for something the site looks after is the
// few lines at the end.
func (a *App) buildAdmin() {
	a.Admin = admin.New(admin.Config{
		Auth: a.Auth, Pool: a.Pool, Page: a.page, Log: a.Log, SiteName: Name,
		NavIcon: adminNavIcon, Toolbar: adminToolbar,
		// A development build opens the panel on a password, so a new
		// checkout can be looked at without a phone. Everywhere else the
		// panel requires two-step login.
		PasswordOnly: devmode.Enabled(a.Env),
	})
	a.Admin.AddStandard(admin.Standard{
		DashboardView: a.adminDashboard,
		Jobs:          a.Jobs, Mail: a.Mail, Files: a.Files, Settings: a.Settings, Payments: a.Pay,
		Editable: []admin.Setting{
			{Key: SettingSiteName, Label: "Site name", Default: Name, Hint: "Shown at the top of every page."},
			{Key: SettingVideosPaused, Label: "Pause video uploads", Kind: admin.SettingSwitch,
				Hint: "Members can still watch their videos, but cannot add new ones."},
		},
	})

	// The site's own section: the videos members uploaded.
	videos := admin.Table{
		From:  "videos v join keel.files f on f.public_id = v.file_id left join keel.users u on u.id = v.owner_id",
		Where: "f.status <> 'deleting'",
		ID:    "v.file_id",
		Columns: map[string]string{
			"title": "v.title", "status": "v.status", "owner": "coalesce(u.email, '')",
			"problem": "v.error", "added": admin.TimeExpr("v.created_at"),
		},
		Search:  []string{"v.title", "u.email"},
		Filters: map[string]string{"status": "v.status"},
		Sorts:   map[string]string{"added": "v.created_at"},
	}
	columns := []admin.Column{
		{Key: "title", Label: "Title", Sort: true},
		{Key: "status", Label: "Status", Kind: admin.CellBadge, Badges: map[string]ui.BadgeKind{
			"ready": ui.BadgeSuccess, "failed": ui.BadgeDanger, "processing": ui.BadgeNotice}},
		{Key: "owner", Label: "Uploaded by"},
		{Key: "problem", Label: "Problem"},
		{Key: "added", Label: "Added", Kind: admin.CellTime, Sort: true},
	}
	a.Admin.Add(admin.Resource{
		Slug: "videos", Title: "Videos", Group: admin.GroupContent,
		Intro:      "Videos members uploaded, and how processing went.",
		Searchable: true,
		Columns:    columns,
		Filters: []admin.Filter{{Key: "status", Label: "Status", Options: []ui.Option{
			{Value: "processing", Label: "Processing"}, {Value: "ready", Label: "Ready"}, {Value: "failed", Label: "Failed"}}}},
		DefaultSort: ui.Sort{Key: "added", Desc: true},
		List:        admin.SQL(a.Pool, videos),
		Get:         admin.SQLRecord(a.Pool, videos, "title", columns[1:]...),
		Actions: []admin.Action{
			{Key: "process-again", Label: "Process again", Bulk: true, Run: func(ctx context.Context, _ *http.Request, ids []string, _ string) (string, error) {
				for _, id := range ids {
					if _, err := a.Pool.Exec(ctx, `update videos set status = 'processing', error = '' where file_id = $1`, id); err != nil {
						return "", err
					}
					if _, err := a.Jobs.Enqueue(ctx, jobVideo, videoJob{FileID: id}, jobs.Unique("video:"+id)); err != nil {
						return "", err
					}
				}
				return "Queued for processing.", nil
			}},
			{Key: "remove", Label: "Remove", Danger: true, Bulk: true, Confirm: "Remove this video for good? Its owner loses it.",
				Run: func(ctx context.Context, _ *http.Request, ids []string, _ string) (string, error) {
					for _, id := range ids {
						if err := a.Files.Delete(ctx, id); err != nil && !errors.Is(err, storage.ErrNotFound) {
							return "", err
						}
						if _, err := a.Pool.Exec(ctx, `delete from videos where file_id = $1`, id); err != nil {
							return "", err
						}
					}
					return "Removed.", nil
				}},
		},
		Empty: "No videos have been uploaded yet.",
	})
}

// The settings an admin can change on the panel's settings page.
const (
	// SettingSiteName is the name shown at the top of every page.
	SettingSiteName = "site.name"
	// SettingVideosPaused stops new video uploads.
	SettingVideosPaused = "videos.paused"
)

// registerJobs names the site's background work and when the repeating
// parts of it run.
func (a *App) registerJobs() {
	q := a.Jobs
	// Remove abandoned uploads and finish deletions storage could not take.
	q.Register("storage.sweep", func(ctx context.Context, _ *jobs.Job) error {
		return a.Files.Sweep(ctx)
	}, jobs.Kind{Timeout: 10 * time.Minute, MaxAttempts: 1})
	q.Schedule("storage-cleanup", jobs.Every(10*time.Minute), "storage.sweep", nil)

	// Remove used links, forgotten browsers and old security events.
	q.Register("auth.cleanup", func(ctx context.Context, _ *jobs.Job) error {
		_, err := a.Auth.Cleanup(ctx, 0)
		return err
	}, jobs.Kind{MaxAttempts: 2})
	q.Schedule("account-cleanup", jobs.Daily(3, 15), "auth.cleanup", nil)

	// Remove old rows of the mail log.
	q.Register("mail.cleanup", func(ctx context.Context, _ *jobs.Job) error {
		_, err := a.Mail.Clean(ctx)
		return err
	}, jobs.Kind{MaxAttempts: 2})
	q.Schedule("mail-log-cleanup", jobs.Daily(3, 30), "mail.cleanup", nil)

	// Make a poster and a web-ready copy of an uploaded video.
	q.Register(jobVideo, a.processVideo, jobs.Kind{Queue: queueMedia, Timeout: 30 * time.Minute, MaxAttempts: 3})

	// Remove access tokens that were revoked or ran out a month ago.
	q.Register("api.cleanup", func(ctx context.Context, _ *jobs.Job) error {
		_, err := a.Tokens.Cleanup(ctx)
		return err
	}, jobs.Kind{MaxAttempts: 2})
	q.Schedule("token-cleanup", jobs.Daily(3, 45), "api.cleanup", nil)

	// Remind members whose thirty days are about to run out, once a day,
	// and forget payment events the provider will not send again.
	q.Register("payments.reminders", func(ctx context.Context, _ *jobs.Job) error {
		_, err := paymentsweb.SendReminders(ctx, a.billing())
		return err
	}, jobs.Kind{MaxAttempts: 1})
	q.Schedule("renewal-reminders", jobs.Daily(9, 0), "payments.reminders", nil)
	q.Register("payments.prune-events", func(ctx context.Context, _ *jobs.Job) error {
		_, err := a.Pay.PruneEvents(ctx, 30*24*time.Hour)
		return err
	}, jobs.Kind{MaxAttempts: 2})
	q.Schedule("payment-event-cleanup", jobs.Daily(4, 0), "payments.prune-events", nil)

	// Database backups, when they are switched on: one a night, a restore
	// test once a week, and an hourly check that a recent backup exists.
	if a.Backups != nil {
		q.Register("ops.backup", func(ctx context.Context, _ *jobs.Job) error {
			_, err := a.Backups.Run(ctx)
			return err
		}, jobs.Kind{Timeout: 2 * time.Hour, MaxAttempts: 2})
		q.Schedule("backup", jobs.Daily(2, 30), "ops.backup", nil)

		// The first nightly backup can start nearly 24 hours from now
		// and run for two hours. Allow that window once, across restarts.
		const maxAge = 26 * time.Hour
		q.Register("ops.restore-check", func(ctx context.Context, _ *jobs.Job) error {
			// With no usable backup the hourly check already alerts. A
			// manual restore-check still reports ErrNoBackup.
			if _, err := a.Backups.Latest(ctx); errors.Is(err, ops.ErrNoBackup) {
				return nil
			} else if err != nil {
				return err
			}
			_, err := a.Backups.RestoreCheck(ctx)
			return err
		}, jobs.Kind{Timeout: 2 * time.Hour, MaxAttempts: 1})
		q.Schedule("restore-check", jobs.EveryAfter(7*24*time.Hour, maxAge), "ops.restore-check", nil)

		q.Register("ops.backup-age", func(ctx context.Context, _ *jobs.Job) error {
			return ops.CheckBackupAge(ctx, a.Backups, a.Alerts, maxAge)
		}, jobs.Kind{MaxAttempts: 1})
		q.Schedule("backup-age", jobs.EveryAfter(time.Hour, maxAge), "ops.backup-age", nil)
	}
}

// Start begins the background work: the job workers. Call it once, when
// the site starts serving.
func (a *App) Start() {
	ctx, cancel := context.WithCancel(context.Background())
	a.stop, a.stopped = cancel, make(chan struct{})
	go func() {
		defer close(a.stopped)
		a.Jobs.Run(ctx, pools)
	}()
}

// newFiles returns the storage service with the kinds of upload this site
// accepts. Everything about a kind is decided here; the browser only names
// it.
func (a *App) newFiles(driver storage.Driver) *storage.Service {
	log := a.Log
	files := storage.New(a.Pool, driver, log, storage.Options{})
	// A profile picture: only two small re-encoded copies are kept, so
	// nothing of the original photo's metadata (such as where it was taken)
	// is stored. A new one replaces the old.
	files.Register(storage.Kind{
		Name:    KindAvatar,
		MaxSize: 5 << 20,
		Types:   storage.Images,
		Variants: []storage.Variant{
			{Name: "small", Width: 64, Height: 64, Fit: storage.Cover},
			{Name: "large", Width: 256, Height: 256, Fit: storage.Cover},
		},
		DropOriginal: true,
		MaxPixels:    12_000_000,
		// Safe to run twice: it only ever deletes pictures older than f.
		OnComplete: func(ctx context.Context, f *storage.File) error {
			old, err := files.FilesOf(ctx, f.Owner, KindAvatar, 20, 0)
			if err != nil {
				return err
			}
			for _, o := range old {
				// Only pictures older than this one: if this check is a
				// repeat for an old upload, a newer picture must survive it.
				if o.ID != f.ID && o.CreatedAt.Before(f.CreatedAt) {
					if err := files.Delete(ctx, o.ID); err != nil && !errors.Is(err, storage.ErrNotFound) {
						log.Warn("an old profile picture could not be removed yet", "error", err.Error())
					}
				}
			}
			return nil
		},
	})
	// Anything a member wants to keep: pictures, video and PDFs. Pictures
	// get a thumbnail for the list.
	files.Register(storage.Kind{
		Name:     KindFile,
		MaxSize:  2 << 30,
		Types:    append(append(append([]string{}, storage.Images...), storage.Video...), storage.PDF...),
		Variants: []storage.Variant{{Name: "thumb", Width: 160, Height: 160, Fit: storage.Cover}},
	})
	// A video for the videos page. When the upload has passed its checks,
	// the video is recorded and a job is written to process it.
	files.Register(storage.Kind{
		Name:       KindVideo,
		MaxSize:    2 << 30,
		Types:      storage.Video,
		OnComplete: a.videoUploaded,
	})
	return files
}

// The kinds of upload this site accepts.
const (
	// KindAvatar is a member's profile picture.
	KindAvatar = "avatar"
	// KindFile is a file in a member's own list.
	KindFile = "file"
	// KindVideo is a video on a member's videos page.
	KindVideo = "video"
)

// Close stops the job workers, giving running jobs their time to finish,
// lets running file checks finish for up to ten seconds, and closes Redis.
// Call it after the HTTP server has stopped. Mail that has not gone out yet
// stays in the database and is sent after the next start.
func (a *App) Close() {
	a.once.Do(func() {
		if a.stop != nil {
			a.stop()
			<-a.stopped
		}
		if a.Files != nil {
			// Give file checks that are running ten seconds to finish, then
			// end them. One that is cut short decides nothing: its upload can
			// be completed again after the restart.
			checks := make(chan struct{})
			go func() {
				a.Files.Wait()
				close(checks)
			}()
			select {
			case <-checks:
			case <-time.After(10 * time.Second):
				a.Files.Stop()
				<-checks
			}
		}
		if a.Alerts != nil {
			// Let alerts that are on their way go out.
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			_ = a.Alerts.Close(ctx)
			cancel()
		}
		if a.Redis != nil {
			_ = a.Redis.Close()
		}
	})
}

// Routes returns the site's HTTP handler.
func (a *App) Routes() http.Handler {
	// Uploads go from the browser straight to the storage service, and
	// stored pictures and video are shown from it, so the page's policy
	// names it. LocalPreviews lets the dropzone show a file the visitor has
	// just picked.
	stored := a.Files.Policy()
	policy := web.SecurityOptions{
		Env:            a.Env,
		ConnectSources: stored.Connect,
		ImageSources:   stored.Image,
		MediaSources:   stored.Media,
		LocalPreviews:  true,
	}
	if a.Turnstile.Enabled() {
		policy.FrameSources = []string{cloudflare.TurnstileOrigin}
	}

	r := chi.NewRouter()
	// Order matters. The error pages come first, so every refusal below is
	// answered in the site's look. The request ID and the visitor's address
	// come next so the log line has them. The security headers run before
	// panic recovery, so the error page a panic produces carries the page's
	// nonce. Then the cross-site check and the host check, before any
	// handler, and the one-time messages.
	r.Use(
		// The language comes first: it reads a prefix such as /es/ off the
		// address, so everything after it sees the plain path.
		a.Langs.Localize,
		// Refusals under /api/ are answered as JSON, the rest as pages.
		web.Errors(api.ErrorPages("/api/", ui.ErrorPages(a.page))),
		web.RequestID,
		web.ClientIP,
		a.Metrics.Middleware,
		web.LogRequests(a.Log),
		web.SecureHeaders(policy),
		// A panic is logged, answered with the error page, and reported.
		web.RecoverWith(a.Log, a.Alerts.Panic),
		web.CSRF,
		web.RequireHost(a.Site, a.Env, "/healthz", "/readyz", "/metrics"),
		web.Flash(a.Site.Secure()),
		a.Consents.Middleware,
	)
	r.NotFound(func(w http.ResponseWriter, r *http.Request) { web.Error(w, r, http.StatusNotFound) })
	r.MethodNotAllowed(func(w http.ResponseWriter, r *http.Request) { web.Error(w, r, http.StatusMethodNotAllowed) })

	health := web.NewHealth(a.Log)
	health.Add("database", func(ctx context.Context) error { return a.Pool.Ping(ctx) })
	health.Add("redis", func(ctx context.Context) error { return a.Redis.Ping(ctx).Err() })
	r.Get("/healthz", health.Live)
	r.Get("/readyz", health.Ready)
	r.Handle(web.StaticPrefix+"*", a.Assets.Handler())
	r.Method(http.MethodGet, "/sitemap.xml", seo.SitemapHandler(a.SEO, a.Log, a.sitemap))
	r.Method(http.MethodGet, "/robots.txt", seo.RobotsHandler(a.SEO, "/admin", "/api/"))
	// Numbers for a monitoring system. Readable from this machine, and from
	// elsewhere only with METRICS_TOKEN. Nginx does not pass it on.
	r.Method(http.MethodGet, "/metrics", a.Metrics.Handler(a.metricsToken))
	// The cookie banner tells the server each answer here.
	legal.Mount(r, a.Consents)

	// The JSON API: the same accounts and the same storage as the pages,
	// reached with a personal access token instead of a session.
	r.Route("/api/v1", func(r chi.Router) {
		r.Use(a.Tokens.Limit(a.Limiter, 300)) // by address, before a token is known
		r.Use(a.Tokens.Authenticate)
		r.Use(a.Tokens.Limit(a.Limiter, 120)) // by token
		// Maintenance mode covers the API as well; nobody is let through.
		r.Use(settings.Maintenance(a.Settings, settings.MaintenanceOptions{}))
		r.NotFound(api.NotFound)
		r.MethodNotAllowed(api.MethodNotAllowed)
		r.Get("/me", a.apiMe)
		r.With(api.RequireScope(ScopeFilesRead)).Get("/files", a.apiFiles)
		r.Group(func(r chi.Router) {
			r.Use(api.RequireScope(ScopeFilesWrite))
			// The upload endpoints, again, at /api/v1/uploads.
			storageweb.Mount(r, storageweb.Config{Files: a.Files, Limiter: a.Limiter, Log: a.Log, NoDisk: true})
		})
	})

	// Everything below knows who is logged in. Static files and health
	// checks above do not need to, and so never touch the session store.
	r.Group(func(r chi.Router) {
		r.Use(a.Auth.LoadUser)
		// Maintenance mode, switched on the admin's settings page: everyone
		// but an admin gets the "back soon" page. Logging in and the panel
		// itself stay up.
		r.Use(settings.Maintenance(a.Settings, settings.MaintenanceOptions{
			Allow: func(r *http.Request) bool {
				u := auth.CurrentUser(r.Context())
				return u != nil && u.Role == auth.RoleAdmin
			},
			// Payment webhooks stay up too: the provider must be heard.
			Exempt: []string{"/login", "/logout", "/account/confirm", "/account/two-factor", a.Admin.Path(), "/auth/google", "/dev", "/webhooks"},
		}))

		r.Get("/", a.home)
		r.Get("/about", a.about)
		r.Get("/pricing", a.pricing)
		r.Get("/terms", a.legalPage("terms"))
		r.Get("/privacy", a.legalPage("privacy"))
		r.Get("/refunds", a.legalPage("refunds"))
		r.Get("/fragments/greeting", a.greeting)
		r.With(a.Auth.RequireLogin(authweb.LoginPath)).Get("/members", a.members)

		accounts := authweb.Config{
			AfterLogin: "/members",
			Auth:       a.Auth,
			Turnstile:  a.Turnstile,
			Limiter:    a.Limiter,
			SiteName:   Name,
			Page:       a.page,
			Log:        a.Log,
			Layout:     a.frame,
		}
		authweb.Mount(r, accounts)

		// Uploads: the endpoints the dropzone talks to, and the member's
		// files page.
		storageweb.Mount(r, storageweb.Config{Files: a.Files, Limiter: a.Limiter, Log: a.Log})
		// Billing: checkout, the billing page, the provider's portal and
		// the provider's webhooks.
		paymentsweb.Mount(r, a.billing())
		// The page where a member makes and revokes access tokens.
		apiweb.Mount(r, apiweb.Config{Tokens: a.Tokens, Auth: a.Auth, Limiter: a.Limiter, SiteName: Name, Page: a.page, Layout: a.frame, Log: a.Log})
		// The admin panel. It protects itself: admins only, two-step login,
		// a recent login, and an audit record of every change.
		a.Admin.Mount(r)
		r.Group(func(r chi.Router) {
			r.Use(a.Auth.RequireLogin(authweb.LoginPath))
			r.Get("/projects", a.projects)
			r.Post("/projects", a.saveProject)
			r.Get("/activity", a.activity)
			r.Get("/files", a.files)
			r.Get("/files/{id}/download", a.downloadFile)
			r.Post("/files/{id}/delete", a.deleteFile)
			r.Get("/videos", a.videos)
			r.Post("/videos/{id}/delete", a.deleteVideo)
		})

		// Development only. In a production build these calls do nothing:
		// the code behind them is not compiled in.
		kitchensink.Mount(r, a.Env, a.page)
		devmode.MountMail(r, a.Env, a.Capture, a.Assets.Path(Stylesheet))
		devmode.Mount(r, a.Env, a.ReloadFile)
	})
	return r
}

// page returns the layout settings shared by every page: the head tags for
// the page at this address in the visitor's language, the stylesheet and
// the assets. It is also what Keel's own screens (accounts, errors, the
// admin panel, the kitchen sink) are given.
func (a *App) page(r *http.Request, title string) ui.Page {
	return ui.Page{
		// The canonical address and the links to the page's other
		// languages are built for the language the visitor is reading.
		Meta:       a.Langs.Page(r.Context(), a.SEO, r.URL.Path, title, ""),
		Lang:       ui.Lang(r.Context()),
		Stylesheet: Stylesheet,
		Favicon:    "logo.svg",
		FontURL:    "/static/fonts/inter-latin-wght-normal.woff2",
		Assets:     a.Assets,
		Dev:        devmode.Enabled(a.Env),
	}
}

// view is page for the site's own pages: it adds the page's description and
// takes the one-time messages, which then show as toasts.
func (a *App) view(w http.ResponseWriter, r *http.Request, title, description string) ui.Page {
	p := a.page(r, title)
	p.Description = description
	p.Messages = web.TakeFlash(w, r)
	return p
}

// frame puts content inside the site's layout: the navigation, with the
// current page marked and the right links for this visitor, and the footer.
// Every link goes through i18n.Path, so a visitor reading Spanish stays in
// Spanish.
func (a *App) frame(r *http.Request, p ui.Page, content templ.Component) templ.Component {
	ctx := r.Context()
	link := func(key, path string) ui.NavItem {
		return ui.NavItem{Label: ui.T(ctx, key), Href: i18n.Path(ctx, path), Current: path == r.URL.Path}
	}
	links := []ui.NavItem{
		link("site.nav.home", "/"), link("site.nav.about", "/about"), link("site.nav.pricing", "/pricing"),
	}
	user := auth.CurrentUser(ctx)
	account := []ui.NavItem{link("site.nav.login", "/login"), link("site.nav.signup", "/signup")}
	if user != nil {
		account = []ui.NavItem{link("site.nav.account", "/account"), link("site.nav.billing", "/billing"), link("site.nav.tokens", apiweb.DefaultPath)}
	}
	legalLinks := []ui.NavItem{link("site.nav.terms", "/terms"), link("site.nav.privacy", "/privacy"), link("site.nav.refunds", "/refunds")}
	shell := ui.ShellProps{
		Navbar: ui.NavbarProps{Brand: a.Settings.String(ctx, SettingSiteName, Name), BrandHref: i18n.Path(ctx, "/"), Links: links, End: navEnd(user)},
		Footer: ui.FooterProps{
			Columns: []ui.FooterColumn{
				{Title: ui.T(ctx, "site.footer.site"), Links: links},
				{Title: ui.T(ctx, "site.footer.account"), Links: account},
				{Title: ui.T(ctx, "site.footer.legal"), Links: legalLinks},
			},
			Note: ui.T(ctx, "site.footer.note"),
		},
	}
	return layout(p, frameData{
		Workspace: a.workspace(ctx, r.URL.Path, user), Shell: shell, Legal: legalLinks,
		Banner: a.Consents.Banner(), Acting: a.Admin.Acting(ctx),
	}, content)
}

// frameData is what the layout shows around a page.
type frameData struct {
	Workspace *workspaceView
	Legal     []ui.NavItem
	// Shell is the navigation and the footer.
	Shell ui.ShellProps
	// Banner is the cookie banner.
	Banner templ.Component
	// Acting is set while an admin uses the site as this account.
	Acting admin.ActingInfo
}
