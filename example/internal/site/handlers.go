package site

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/a-h/templ"
	"github.com/go-chi/chi/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/api"
	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/paymentsweb"
	"github.com/freddiehdxd/keel/seo"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// render writes a templ component as an HTML response.
func (a *App) render(w http.ResponseWriter, r *http.Request, c templ.Component) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := c.Render(r.Context(), w); err != nil {
		a.Log.Error("render failed", "path", r.URL.Path, "error", err.Error())
	}
}

// show writes a page of the site inside its layout.
func (a *App) show(w http.ResponseWriter, r *http.Request, p ui.Page, content templ.Component) {
	a.render(w, r, a.frame(r, p, content))
}

// home serves the home page.
func (a *App) home(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "Keel starter", "A private workspace for projects, activity and files, built with Keel.")
	// Structured data tells search engines what the site is and who runs it.
	p.JSONLD = []any{
		seo.WebSite(Name, a.SEO.Abs("/")),
		seo.Organization(Name, a.SEO.Abs("/"), ""),
	}
	a.show(w, r, p, homePage(auth.CurrentUser(r.Context()) != nil))
}

// aboutPublished is when the about page was written. A real site reads such
// dates from its content.
var aboutPublished = time.Date(2026, 12, 28, 9, 0, 0, 0, time.UTC)

// about serves the sample content page. It carries every tag a search engine
// or a link preview reads: description, canonical address, Open Graph,
// Twitter card and structured data.
func (a *App) about(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "About · "+Name, "Explore project tracking, file storage and account security in Keel.")
	p.Type = "article"
	p.Published, p.Modified = aboutPublished, aboutPublished
	p.JSONLD = []any{
		seo.Article(seo.ArticleData{Headline: "About " + Name, URL: p.Canonical, Published: aboutPublished, Modified: aboutPublished}),
		seo.BreadcrumbList(seo.Crumb{Name: "Home", URL: a.SEO.Abs("/")}, seo.Crumb{Name: "About", URL: p.Canonical}),
	}
	a.show(w, r, p, aboutPage())
}

// sitemap lists the pages search engines should know about. A real site
// adds its content here, read from the database.
func (a *App) sitemap(context.Context) ([]seo.Entry, error) {
	// Each page is listed once per language it is offered in.
	return a.Langs.Sitemap([]seo.Entry{
		{Path: "/"},
		{Path: "/about", LastMod: aboutPublished},
		{Path: "/pricing"},
		{Path: "/terms", LastMod: legalUpdated},
		{Path: "/privacy", LastMod: legalUpdated},
		{Path: "/refunds", LastMod: legalUpdated},
	}), nil
}

// members serves a page only logged-in visitors can see. It also shows the
// one question the rest of a site asks about payments: is this account
// entitled to "pro"?
func (a *App) members(w http.ResponseWriter, r *http.Request) {
	user := auth.CurrentUser(r.Context())
	pro, err := a.Pay.Entitled(r.Context(), user.ID, PlanPro)
	if err != nil {
		a.Log.Error("reading an entitlement failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	p := a.view(w, r, "Overview · "+Name, "")
	p.NoIndex = true
	w.Header().Set("Cache-Control", "no-store")
	recent, err := a.fileRows(r.Context(), user.ID, 3)
	if err != nil {
		a.Log.Error("listing recent files failed", "error", err.Error())
	}
	d, err := a.dashboard(r, user)
	if err != nil {
		a.dashboardError(w, r, err)
		return
	}
	a.show(w, r, p, membersPage(user, pro, recent, d))
}

// pricing serves the pricing page: the plans, and for each price a button
// for every way the site can take the money.
func (a *App) pricing(w http.ResponseWriter, r *http.Request) {
	p := a.view(w, r, "Pricing · "+Name, "What it costs, and what you get.")
	// The page shows what the visitor already holds, so no cache may keep it.
	w.Header().Set("Cache-Control", "no-store")
	a.show(w, r, p, pricingPage(paymentsweb.PricingFor(r, a.Pay, "")))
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
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	d.PostgresVersion, _, _ = strings.Cut(d.PostgresVersion, " ")
	d.At = time.Now()
	w.Header().Set("Cache-Control", "no-store")
	a.render(w, r, greetingFragment(d))
}

// The development account the seed creates. It exists only where the seed
// command is run, which is never on a server.
const (
	DevEmail    = "dev@example.com"
	DevPassword = "keel dev password"
)

// Seed loads development data: three greetings and one admin account
// (DevEmail with DevPassword). Running it again changes nothing.
func Seed(ctx context.Context, pool *pgxpool.Pool, accounts *auth.Service) error {
	_, err := pool.Exec(ctx, `
		insert into greetings (body)
		select g from unnest($1::text[]) as g
		where not exists (select 1 from greetings)`,
		[]string{"Hello from Keel", "Server-rendered, no Node", "htmx asked, Go answered"})
	if err != nil {
		return err
	}
	_, err = accounts.CreateVerifiedUser(ctx, DevEmail, DevPassword, auth.RoleAdmin)
	return err
}

// fileRow is one line of the files list.
type fileRow struct {
	ID    string
	Name  string
	Type  string
	Size  string
	Added time.Time
	// Thumb is a signed link to the picture's thumbnail, or "".
	Thumb string
}

// fileRows lists the signed-in member's most recent files, newest first.
func (a *App) fileRows(ctx context.Context, owner int64, limit int) ([]fileRow, error) {
	list, err := a.Files.FilesOf(ctx, owner, KindFile, limit, 0)
	if err != nil {
		return nil, err
	}
	rows := make([]fileRow, 0, len(list))
	for i := range list {
		f := &list[i]
		row := fileRow{ID: f.ID, Name: f.Name, Type: f.ContentType, Size: sizeText(f.Size), Added: f.CreatedAt}
		row.Thumb, _ = a.Files.URL(f, storage.URLOptions{Variant: "thumb"})
		rows = append(rows, row)
	}
	return rows, nil
}

// filesData is what the files page shows.
type filesData struct {
	// Avatar is a signed link to the member's profile picture, or "".
	Avatar string
	Rows   []fileRow
}

// files shows the member's profile picture and files, with a dropzone for
// each. The lists refresh themselves through htmx when an upload finishes.
func (a *App) files(w http.ResponseWriter, r *http.Request) {
	user := auth.CurrentUser(r.Context())
	var data filesData
	avatars, err := a.Files.FilesOf(r.Context(), user.ID, KindAvatar, 1, 0)
	if err != nil {
		a.Log.Error("listing files failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	if len(avatars) == 1 {
		// Signed links are made here, for this visitor, and last minutes.
		data.Avatar, _ = a.Files.URL(&avatars[0], storage.URLOptions{Variant: "large"})
	}
	data.Rows, err = a.fileRows(r.Context(), user.ID, 100)
	if err != nil {
		a.Log.Error("listing files failed", "error", err.Error())
		web.Error(w, r, http.StatusInternalServerError)
		return
	}
	p := a.view(w, r, "Your files · "+Name, "")
	p.NoIndex = true
	// The page holds signed links, so no cache may keep it.
	w.Header().Set("Cache-Control", "no-store")
	a.show(w, r, p, filesPage(a, data))
}

// ownFile returns the member's own file named in the URL, or answers "not
// found": the same answer for a file that does not exist and for someone
// else's, so nobody can tell which ids exist.
func (a *App) ownFile(w http.ResponseWriter, r *http.Request) *storage.File {
	f, err := a.Files.File(r.Context(), chi.URLParam(r, "id"))
	if err != nil || f.Owner != auth.CurrentUser(r.Context()).ID || f.Kind != KindFile {
		if err != nil && !errors.Is(err, storage.ErrNotFound) {
			a.Log.Error("loading a file failed", "error", err.Error())
		}
		web.Error(w, r, http.StatusNotFound)
		return nil
	}
	return f
}

// downloadFile sends the member to a signed link that downloads their file.
// The link lasts a few minutes and works for that one file only.
func (a *App) downloadFile(w http.ResponseWriter, r *http.Request) {
	f := a.ownFile(w, r)
	if f == nil {
		return
	}
	link, err := a.Files.URL(f, storage.URLOptions{Download: true, TTL: 5 * time.Minute})
	if err != nil {
		web.Error(w, r, http.StatusNotFound)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, link, http.StatusSeeOther)
}

// deleteFile removes the member's file.
func (a *App) deleteFile(w http.ResponseWriter, r *http.Request) {
	f := a.ownFile(w, r)
	if f == nil {
		return
	}
	if err := a.Files.Delete(r.Context(), f.ID); err != nil && !errors.Is(err, storage.ErrNotFound) {
		// The file is already gone from every list; storage is cleaned up
		// by the next cleanup pass.
		a.Log.Warn("a deleted file's objects could not be removed yet", "error", err.Error())
	}
	web.Notify(w, r, web.KindSuccess, f.Name+" was deleted.")
	http.Redirect(w, r, "/files", http.StatusSeeOther)
}

// sizeText writes a size the way people read one.
func sizeText(n int64) string {
	units := []string{"bytes", "KB", "MB", "GB", "TB"}
	v, u := float64(n), 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if u == 0 || v >= 100 {
		return strconv.Itoa(int(v+0.5)) + " " + units[u]
	}
	return strconv.FormatFloat(v, 'f', 1, 64) + " " + units[u]
}

// legalPage serves one of the three legal pages.
func (a *App) legalPage(which string) http.HandlerFunc {
	pages := map[string]struct {
		title, description string
		content            templ.Component
	}{
		"terms":   {"Terms of service", "The agreement between you and us when you use this site.", termsPage()},
		"privacy": {"Privacy policy", "What this site knows about you, why, and what you can do about it.", privacyPage()},
		"refunds": {"Refund policy", "When you can get your money back, and how to ask.", refundsPage()},
	}
	page := pages[which]
	return func(w http.ResponseWriter, r *http.Request) {
		a.show(w, r, a.view(w, r, page.title+" · "+Name, page.description), page.content)
	}
}

// apiMe answers GET /api/v1/me: whose token this is.
func (a *App) apiMe(w http.ResponseWriter, r *http.Request) {
	u := auth.CurrentUser(r.Context())
	api.JSON(w, http.StatusOK, map[string]any{"id": u.ID, "email": u.Email})
}

// apiFile is one file in the API's list.
type apiFile struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Type      string    `json:"type"`
	Size      int64     `json:"size"`
	CreatedAt time.Time `json:"created_at"`
}

// apiFiles answers GET /api/v1/files: the files of the token's account,
// the same ones its files page lists.
func (a *App) apiFiles(w http.ResponseWriter, r *http.Request) {
	list, err := a.Files.FilesOf(r.Context(), auth.CurrentUser(r.Context()).ID, KindFile, 100, 0)
	if err != nil {
		a.Log.Error("listing files for the API failed", "error", err.Error())
		api.Error(w, r, http.StatusInternalServerError, "internal", "Something went wrong on our side.")
		return
	}
	out := make([]apiFile, len(list))
	for i, f := range list {
		out[i] = apiFile{ID: f.ID, Name: f.Name, Type: f.ContentType, Size: f.Size, CreatedAt: f.CreatedAt}
	}
	api.JSON(w, http.StatusOK, api.NewPage(out, ""))
}
