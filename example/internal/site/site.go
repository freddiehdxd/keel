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

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/authweb"
	"github.com/freddiehdxd/keel/cloudflare"
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/devmode"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/mail"
	"github.com/freddiehdxd/keel/mail/outbox"
	"github.com/freddiehdxd/keel/media"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/seo"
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
	SEO        seo.Config
	Storage    storage.Config
	Media      media.Options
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
	cfg.SEO = seo.LoadConfig(l, cfg.Env)
	// The disk driver is for a developer's machine: a production build
	// reports STORAGE_DRIVER=disk as a problem instead of starting with it.
	cfg.Storage = storage.LoadConfig(l, devmode.Enabled(cfg.Env))
	cfg.Media = media.LoadOptions(l)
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
	// VideoMax is the longest video accepted. Zero means 30 minutes.
	VideoMax time.Duration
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
}

// New opens everything the settings name and returns the App. Call Start to
// begin background work, and Close when the server has stopped.
func New(ctx context.Context, cfg Config, pool *pgxpool.Pool, log *slog.Logger) (*App, error) {
	p := Parts{
		Pool: pool, Site: cfg.Site, Env: cfg.Env, Log: log,
		Turnstile: cfg.Turnstile, Google: cfg.Google, Media: cfg.Media, NoIndex: cfg.SEO.NoIndex,
		// Plain-HTTP cookies exist only in a development build on loopback.
		Auth: auth.Options{Insecure: devmode.Enabled(cfg.Env)},
	}
	var err error
	if p.Redis, err = kredis.Open(ctx, cfg.Redis); err != nil {
		return nil, err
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
		p.Assets, err = web.NewLiveAssets(ui.Assets, storageweb.Assets, fs.FS(os.DirFS("assets/static")))
	} else {
		p.Assets, err = web.NewAssets(ui.Assets, storageweb.Assets, assets.Static)
	}
	if err != nil {
		return nil, err
	}
	if err := CheckAssets(p.Assets); err != nil {
		return nil, err
	}

	a := Build(p)
	a.Capture = capture
	a.ReloadFile = cfg.ReloadFile
	return a, nil
}

// The queues background jobs run on, and how many of each run at once.
// Mail and media have workers of their own so that a long video cannot hold
// up a password reset email.
var pools = jobs.Pools{jobs.DefaultQueue: 2, outbox.JobQueue: 2, queueMedia: 1}

// queueMedia is the queue video processing runs on.
const queueMedia = "media"

// Build puts the site together from its parts. Nothing runs in the
// background until Start.
func Build(p Parts) *App {
	a := &App{
		Pool: p.Pool, Redis: p.Redis, Assets: p.Assets, Site: p.Site, Env: p.Env, Log: p.Log, Media: p.Media,
		SEO: seo.Site{Name: Name, URL: p.Site.URL, Locale: Locale, NoIndex: p.NoIndex},
	}
	a.Limiter = ratelimit.New(a.Redis)
	a.Turnstile = cloudflare.NewTurnstile(p.Turnstile, p.Site.URL.Hostname(), nil)

	// Background jobs. A job that is given up is logged by the queue; the
	// video job also tells the member on their page.
	a.Jobs = jobs.New(a.Pool, a.Log, jobs.Options{OnGiveUp: a.jobGivenUp})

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

	a.registerJobs()
	return a
}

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
		web.Errors(ui.ErrorPages(a.page)),
		web.RequestID,
		web.ClientIP,
		web.LogRequests(a.Log),
		web.SecureHeaders(policy),
		web.Recover(a.Log),
		web.CSRF,
		web.RequireHost(a.Site, a.Env, "/healthz", "/readyz"),
		web.Flash(a.Site.Secure()),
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
	r.Method(http.MethodGet, "/robots.txt", seo.RobotsHandler(a.SEO))

	// Everything below knows who is logged in. Static files and health
	// checks above do not need to, and so never touch the session store.
	r.Group(func(r chi.Router) {
		r.Use(a.Auth.LoadUser)

		r.Get("/", a.home)
		r.Get("/about", a.about)
		r.Get("/fragments/greeting", a.greeting)
		r.With(a.Auth.RequireLogin(authweb.LoginPath)).Get("/members", a.members)

		accounts := authweb.Config{
			Auth:      a.Auth,
			Turnstile: a.Turnstile,
			Limiter:   a.Limiter,
			SiteName:  Name,
			Page:      a.page,
			Log:       a.Log,
			Layout:    a.frame,
		}
		authweb.Mount(r, accounts)

		// Uploads: the endpoints the dropzone talks to, and the member's
		// files page.
		storageweb.Mount(r, storageweb.Config{Files: a.Files, Limiter: a.Limiter, Log: a.Log})
		r.Group(func(r chi.Router) {
			r.Use(a.Auth.RequireLogin(authweb.LoginPath))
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
// the page at this address, the stylesheet and the assets. It is also what
// Keel's own screens (accounts, errors, the kitchen sink) are given.
func (a *App) page(r *http.Request, title string) ui.Page {
	return ui.Page{
		Meta:       a.SEO.Page(r.URL.Path, title, ""),
		Stylesheet: Stylesheet,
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
func (a *App) frame(r *http.Request, p ui.Page, content templ.Component) templ.Component {
	links := []ui.NavItem{
		{Label: "Home", Href: "/"},
		{Label: "About", Href: "/about"},
		{Label: "Members", Href: "/members"},
		{Label: "Files", Href: "/files"},
		{Label: "Videos", Href: "/videos"},
	}
	for i := range links {
		links[i].Current = links[i].Href == r.URL.Path
	}
	user := auth.CurrentUser(r.Context())
	account := []ui.NavItem{{Label: "Log in", Href: "/login"}, {Label: "Create account", Href: "/signup"}}
	if user != nil {
		account = []ui.NavItem{{Label: "Your account", Href: "/account"}, {Label: "Members area", Href: "/members"}}
	}
	shell := ui.ShellProps{
		Navbar: ui.NavbarProps{Brand: Name, Links: links, End: navEnd(user)},
		Footer: ui.FooterProps{
			Columns: []ui.FooterColumn{
				{Title: "Site", Links: []ui.NavItem{{Label: "Home", Href: "/"}, {Label: "About", Href: "/about"}}},
				{Title: "Account", Links: account},
			},
			Note: "Built on Keel: Go, templ, Tailwind and htmx. No Node.",
		},
	}
	return layout(p, shell, content)
}
