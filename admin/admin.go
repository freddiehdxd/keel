// Package admin is the admin panel: a small framework a site adds its own
// sections to, and the sections every site needs (users, jobs, uploads,
// email, security events, settings).
//
// A site registers a section in a few lines:
//
//	a := admin.New(admin.Config{Auth: accounts, Pool: pool, Page: page, Log: log})
//	a.Add(admin.Resource{
//	    Slug: "videos", Title: "Videos",
//	    Columns: []admin.Column{{Key: "title", Label: "Title", Sort: true}, {Key: "status", Label: "Status"}},
//	    List: admin.SQL(pool, admin.Table{From: "videos v", ID: "v.file_id",
//	        Columns: map[string]string{"title": "v.title", "status": "v.status"},
//	        Search:  []string{"v.title"}}),
//	})
//	a.Mount(router)
//
// and gets a table with search, filters, sorting and pages, CSV export, a
// detail page, and whatever actions it declares.
//
// Every route of the panel is protected the same way, by the panel itself:
// a visitor who is not logged in is sent to log in; a logged-in account
// that is not an admin is told the page does not exist; an admin must have
// logged in with two-factor, within the last twelve hours, and have proved
// who they are within the last thirty minutes; and every request that
// changes something is written to the audit log with who made it, on what,
// and how it went. A site's own sections get all of this without doing
// anything.
package admin

import (
	"context"
	"embed"
	"io/fs"
	"log/slog"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the panel's own tables: the audit
// log and the upload review record.
var Migrations = db.Source{Name: "keel/admin", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(f embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Router is what Mount needs from a site's router. chi's routers and
// http.ServeMux (through a one-line adapter) both fit.
type Router interface {
	// Method registers h for an HTTP method and a path pattern.
	Method(method, pattern string, h http.Handler)
}

// DefaultPath is where the panel lives when Config.Path is empty.
const DefaultPath = "/admin"

// Config is what the panel needs from the site.
type Config struct {
	// Auth is the site's account service. Required.
	Auth *auth.Service
	// Pool is the database. Required; it must have had Migrations applied.
	Pool *pgxpool.Pool
	// Page returns the page settings (assets, stylesheet, head tags) for a
	// request, the same function the site gives authweb. Required.
	Page func(r *http.Request, title string) ui.Page
	// Log is the site's logger. Required.
	Log *slog.Logger
	// Path is where the panel is mounted. Default "/admin".
	Path string
	// SiteName is shown at the top of the panel.
	SiteName string
	// NavIcon optionally supplies a decorative icon for a section by slug.
	// The dashboard slug is empty. Return nil for a text-only link.
	NavIcon func(slug string) templ.Component
	// Toolbar optionally supplies the header beside the mobile navigation.
	Toolbar func(title string) templ.Component
	// LoginPath is where a logged-out visitor is sent. Default "/login".
	LoginPath string
	// TwoFactorPath is where an admin who has not set up two-factor login
	// is sent to do so. Default "/account/two-factor", authweb's page.
	TwoFactorPath string
	// ConfirmPath is where an admin is asked for their password again.
	// Default "/account/confirm", authweb's page.
	ConfirmPath string
	// SessionMax is how old a session may be and still open the panel.
	// After it the admin logs in again. Default 12 hours.
	SessionMax time.Duration
	// Recent is how recently the admin must have proved who they are
	// (logged in, or confirmed their password). Default 30 minutes.
	Recent time.Duration
	// PasswordOnly opens the panel to an admin session that has not passed
	// two-factor login. It is off by default, and New refuses to start
	// without it when the site has no two-factor key: an admin panel that
	// opens on a password alone should be a decision, not an accident.
	PasswordOnly bool
	// Protect are further checks every request to the panel must pass,
	// after the ones above. They run in order.
	Protect []func(http.Handler) http.Handler
	// Now replaces the clock in tests.
	Now func() time.Time
}

// Admin is the panel. Create one with New, add sections, then Mount it.
type Admin struct {
	c        Config
	sections []*section
	bySlug   map[string]*section
}

// section is one entry in the panel's navigation: a resource or a page.
type section struct {
	slug, title, group string
	res                *Resource
	page               *Page
}

// Page is a section that is not a table: the dashboard, the settings form,
// or anything a site builds itself.
type Page struct {
	// Slug names the page in the address: {Path}/{Slug}. The empty slug is
	// the panel's front page.
	Slug string
	// Title is the page's name in the navigation and its heading.
	Title string
	// Group is the heading it is listed under in the navigation.
	Group string
	// View returns what the page shows.
	View func(r *http.Request) (templ.Component, error)
	// Post handles a form sent from the page. It returns the message to
	// show and where to go next (empty means back to the page). Use
	// Admin.Record inside it to describe what was changed; a Post that
	// records nothing is still written to the audit log as a plain entry.
	Post func(w http.ResponseWriter, r *http.Request) (message string, err error)
}

// New returns a panel with no sections. It panics when a required setting
// is missing, because that is a mistake in the site's code.
func New(c Config) *Admin {
	if c.Auth == nil || c.Pool == nil || c.Page == nil || c.Log == nil {
		panic("admin: Config needs Auth, Pool, Page and Log")
	}
	c.Path = "/" + strings.Trim(c.Path, "/")
	if c.Path == "/" {
		c.Path = DefaultPath
	}
	if c.LoginPath == "" {
		c.LoginPath = "/login"
	}
	if c.TwoFactorPath == "" {
		c.TwoFactorPath = "/account/two-factor"
	}
	if c.ConfirmPath == "" {
		c.ConfirmPath = "/account/confirm"
	}
	if c.SessionMax <= 0 {
		c.SessionMax = 12 * time.Hour
	}
	if c.Recent <= 0 {
		c.Recent = 30 * time.Minute
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	if !c.PasswordOnly && !c.Auth.TwoFactorAvailable() {
		panic("admin: the panel requires two-factor login, and the site has no key for it. Set AUTH_SECRET_KEY (see .env.example), or set admin.Config.PasswordOnly to open the panel on a password alone")
	}
	return &Admin{c: c, bySlug: map[string]*section{}}
}

// Path returns where the panel is mounted.
func (a *Admin) Path() string { return a.c.Path }

// Add adds a table of things to the panel. It panics on a resource that
// cannot work.
func (a *Admin) Add(r Resource) {
	r.check()
	a.add(&section{slug: r.Slug, title: r.Title, group: r.Group, res: &r})
}

// AddPage adds a page to the panel. It panics on a page that cannot work.
func (a *Admin) AddPage(p Page) {
	if p.Title == "" || p.View == nil || (p.Slug != "" && !slugPattern.MatchString(p.Slug)) {
		panic("admin: a page needs a title, a view and a plain slug")
	}
	a.add(&section{slug: p.Slug, title: p.Title, group: p.Group, page: &p})
}

// add records a section, refusing a slug used twice or one that would
// shadow the panel's own routes.
func (a *Admin) add(s *section) {
	if _, taken := a.bySlug[s.slug]; taken {
		panic("admin: the section " + s.slug + " is added twice")
	}
	a.bySlug[s.slug] = s
	a.sections = append(a.sections, s)
}

// navGroup is one titled list of links in the panel's navigation.
type navGroup struct {
	Title string
	Items []navItem
}

type navItem struct {
	ui.NavItem
	Icon templ.Component
}

// nav builds the navigation, with the current section marked. Sections
// keep the order they were added in; groups appear in the order they were
// first used.
func (a *Admin) nav(current string) []navGroup {
	var groups []navGroup
	index := map[string]int{}
	for _, s := range a.sections {
		i, ok := index[s.group]
		if !ok {
			i = len(groups)
			index[s.group] = i
			groups = append(groups, navGroup{Title: s.group})
		}
		item := navItem{NavItem: ui.NavItem{Label: s.title, Href: a.href(s.slug), Current: s.slug == current}}
		if a.c.NavIcon != nil {
			item.Icon = a.c.NavIcon(s.slug)
		}
		groups[i].Items = append(groups[i].Items, item)
	}
	// The group with no title (the front page) leads.
	sort.SliceStable(groups, func(i, j int) bool { return groups[i].Title == "" && groups[j].Title != "" })
	return groups
}

// href returns the address of a section, or of a path under one.
func (a *Admin) href(parts ...string) string {
	out := a.c.Path
	for _, p := range parts {
		if p != "" {
			out += "/" + p
		}
	}
	return out
}

// Mount registers the panel's routes. The site's router must already load
// the current user (auth.Service.LoadUser) for these paths.
func (a *Admin) Mount(r Router) {
	h := func(fn http.HandlerFunc) http.Handler { return a.guard(fn) }
	p := a.c.Path
	r.Method(http.MethodGet, p, h(a.front))
	r.Method(http.MethodPost, p, h(a.front))
	r.Method(http.MethodGet, p+"/{section}", h(a.index))
	r.Method(http.MethodPost, p+"/{section}", h(a.index))
	r.Method(http.MethodGet, p+"/{section}/export.csv", h(a.export))
	r.Method(http.MethodPost, p+"/{section}/actions", h(a.bulk))
	r.Method(http.MethodGet, p+"/{section}/{id}", h(a.detail))
	r.Method(http.MethodPost, p+"/{section}/{id}", h(a.update))
	r.Method(http.MethodGet, p+"/{section}/{id}/edit", h(a.edit))
	r.Method(http.MethodPost, p+"/{section}/{id}/actions/{action}", h(a.action))
	// Not behind the guard: it is used from the member's session an admin
	// is acting on, and can only stop that.
	r.Method(http.MethodPost, p+StopActingPath, http.HandlerFunc(a.stopActing))
}

// guard is the protection every route of the panel has: logged in, an
// admin, whatever Config.Protect adds, nothing cached, and an audit record
// for every request that changes something.
func (a *Admin) guard(next http.Handler) http.Handler {
	h := a.audited(next)
	for i := len(a.c.Protect) - 1; i >= 0; i-- {
		h = a.c.Protect[i](h)
	}
	// A young session whose owner proved who they are a short while ago,
	// and that passed two-factor login.
	h = a.c.Auth.RequireFresh(a.c.SessionMax, a.c.Recent, a.c.ConfirmPath)(h)
	if !a.c.PasswordOnly {
		h = a.c.Auth.RequireTwoFactor(a.c.TwoFactorPath)(h)
	}
	admins := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Pages of the panel hold personal data; no cache may keep them.
		w.Header().Set("Cache-Control", "no-store")
		// An admin acting as a member is that member here: not an admin.
		if user := auth.CurrentUser(r.Context()); user == nil || user.Role != auth.RoleAdmin || auth.IsActing(r.Context()) {
			// The same answer as for a page that does not exist, so the
			// panel's address tells a visitor nothing.
			web.Error(w, r, http.StatusNotFound)
			return
		}
		h.ServeHTTP(w, r)
	})
	// A logged-out visitor is sent to log in and comes back afterwards.
	return a.c.Auth.RequireLogin(a.c.LoginPath)(admins)
}

// render writes a page of the panel inside its layout.
func (a *Admin) render(w http.ResponseWriter, r *http.Request, status int, current, title string, content templ.Component) {
	p := a.c.Page(r, title+" · Admin")
	p.NoIndex = true
	p.Messages = web.TakeFlash(w, r)
	user := auth.CurrentUser(r.Context())
	view := layoutView{
		Site: a.c.SiteName, Home: a.c.Path, Nav: a.nav(current), Title: title,
	}
	if user != nil {
		view.Email = user.Email
	}
	if a.c.Toolbar != nil {
		view.Toolbar = a.c.Toolbar(title)
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(status)
	if err := layout(p, view, content).Render(r.Context(), w); err != nil {
		a.c.Log.Error("admin: rendering failed", "path", r.URL.Path, "error", err.Error())
	}
}

// Render writes a page of the panel inside its layout, for a site's own
// handler mounted beside the panel.
func (a *Admin) Render(w http.ResponseWriter, r *http.Request, title string, content templ.Component) {
	a.render(w, r, http.StatusOK, "", title, content)
}

// front serves the panel's front page: the page with the empty slug, or
// the first section when there is none.
func (a *Admin) front(w http.ResponseWriter, r *http.Request) {
	if s, ok := a.bySlug[""]; ok {
		a.servePage(w, r, s)
		return
	}
	if len(a.sections) > 0 && r.Method == http.MethodGet {
		http.Redirect(w, r, a.href(a.sections[0].slug), http.StatusSeeOther)
		return
	}
	web.Error(w, r, http.StatusNotFound)
}

// find returns the section named in the request, or answers 404.
func (a *Admin) find(w http.ResponseWriter, r *http.Request) *section {
	s, ok := a.bySlug[r.PathValue("section")]
	if !ok || r.PathValue("section") == "" {
		web.Error(w, r, http.StatusNotFound)
		return nil
	}
	return s
}

// servePage shows a Page, or handles a form sent from it.
func (a *Admin) servePage(w http.ResponseWriter, r *http.Request, s *section) {
	if r.Method == http.MethodPost {
		if s.page.Post == nil {
			web.Error(w, r, http.StatusMethodNotAllowed)
			return
		}
		message, err := s.page.Post(w, r)
		if err != nil {
			a.c.Log.Error("admin: a form could not be handled", "section", s.slug, "error", err.Error())
			a.noteOutcome(r, false, err.Error())
			web.Notify(w, r, web.KindError, "That did not work: "+publicError(err))
		} else if message != "" {
			web.Notify(w, r, web.KindSuccess, message)
		}
		http.Redirect(w, r, a.href(s.slug), http.StatusSeeOther)
		return
	}
	content, err := s.page.View(r)
	if err != nil {
		a.c.Log.Error("admin: a page could not be built", "section", s.slug, "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	a.render(w, r, http.StatusOK, s.slug, s.page.Title, content)
}

// Actor returns the admin making the request.
func Actor(ctx context.Context) *auth.User { return auth.CurrentUser(ctx) }
