package admin

import (
	"bytes"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/a-h/templ"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/jobs"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/mail/outbox"
	"github.com/freddiehdxd/keel/payments"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/settings"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// thingsSchema is a small table of the kind a site adds to its admin.
var thingsSchema = db.Source{Name: "test", FS: fstest.MapFS{"0001_things.sql": &fstest.MapFile{Data: []byte(`
create table things (
	id bigint generated always as identity primary key,
	name text not null,
	status text not null default 'new',
	note text not null default '',
	created_at timestamptz not null default now()
);`)}}}

// quiet is a notifier that sends nothing.
type quiet struct{}

func (quiet) VerifySignUp(context.Context, string, string)           {}
func (quiet) AccountExists(context.Context, string)                  {}
func (quiet) PasswordReset(context.Context, string, string)          {}
func (quiet) PasswordChanged(context.Context, string)                {}
func (quiet) NewLogin(context.Context, string, auth.Meta, time.Time) {}
func (quiet) ConfirmEmailChange(context.Context, string, string)     {}
func (quiet) EmailChanged(context.Context, string)                   {}
func (quiet) GoogleLinked(context.Context, string)                   {}
func (quiet) TwoFactorEnabled(context.Context, string)               {}
func (quiet) TwoFactorDisabled(context.Context, string)              {}
func (quiet) RecoveryCodesRegenerated(context.Context, string)       {}
func (quiet) RecoveryCodeUsed(context.Context, string, int)          {}

// muxRouter lets the panel mount on http.ServeMux.
type muxRouter struct{ mux *http.ServeMux }

func (m muxRouter) Method(method, pattern string, h http.Handler) {
	m.mux.Handle(method+" "+pattern, h)
}

// world is a panel on a real database with one admin and one member.
type world struct {
	t       *testing.T
	pool    *pgxpool.Pool
	auth    *auth.Service
	admin   *Admin
	h       http.Handler
	boss    string // session cookie of the admin
	member  string // session cookie of a plain member
	ran     []string
	failRun error
	now     time.Time
	log     *slog.Logger
	mux     *http.ServeMux
}

func things() Table {
	return Table{
		From:    "things t",
		ID:      "t.id",
		Columns: map[string]string{"name": "t.name", "status": "t.status", "created": TimeExpr("t.created_at")},
		Search:  []string{"t.name", "t.note"},
		Filters: map[string]string{"status": "t.status"},
		Conditions: map[string]map[string]string{
			"noted": {"yes": "t.note <> ''", "no": "t.note = ''"},
		},
		Sorts: map[string]string{"created": "t.created_at"},
	}
}

func newWorld(t *testing.T, change ...func(*world, *Config, *Admin)) *world {
	t.Helper()
	w := &world{t: t, now: time.Now().UTC().Truncate(time.Second)}
	w.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	w.pool = keeltest.NewDB(t, auth.Migrations, storage.Migrations, jobs.Migrations, outbox.Migrations, settings.Migrations, payments.Migrations, Migrations, thingsSchema)
	redis := keeltest.NewRedis(t)
	log := w.log
	w.auth = auth.New(w.pool, redis, ratelimit.New(redis), quiet{}, log, auth.Options{
		Password:  auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2},
		Insecure:  true,
		SecretKey: auth.SecretKey(bytes.Repeat([]byte{7}, 32)),
		Now:       func() time.Time { return w.now },
	})
	assets, err := web.NewAssets(ui.Assets, fstest.MapFS{"css/site.css": &fstest.MapFile{Data: []byte("body{}")}})
	if err != nil {
		t.Fatal(err)
	}
	c := Config{
		Auth: w.auth, Pool: w.pool, Log: log, SiteName: "Test Site",
		// Most tests are not about two-factor; the ones that are switch
		// this back off.
		PasswordOnly: true,
		Page: func(r *http.Request, title string) ui.Page {
			return ui.Page{Stylesheet: "css/site.css", Assets: assets}
		},
	}
	for _, fn := range change {
		fn(w, &c, nil)
	}
	w.admin = New(c)
	columns := []Column{
		{Key: "name", Label: "Name", Sort: true},
		{Key: "status", Label: "Status", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"done": ui.BadgeSuccess}},
		{Key: "created", Label: "Created", Kind: CellTime, Sort: true},
	}
	w.admin.Add(Resource{
		Slug: "things", Title: "Things", Searchable: true, PerPage: 10,
		Columns: columns,
		Filters: []Filter{
			{Key: "status", Label: "Status", Options: []ui.Option{{Value: "new", Label: "New"}, {Value: "done", Label: "Done"}}},
			{Key: "noted", Label: "Has a note", Options: []ui.Option{{Value: "yes", Label: "Yes"}, {Value: "no", Label: "No"}}},
		},
		DefaultSort: ui.Sort{Key: "name"},
		List:        SQL(w.pool, things()),
		Get:         SQLRecord(w.pool, things(), "name", columns...),
		Fields: []Field{
			{Key: "name", Label: "Name", Required: true},
			{Key: "status", Label: "Status", Kind: FieldSelect, Options: []ui.Option{{Value: "new", Label: "New"}, {Value: "done", Label: "Done"}}},
		},
		Update: func(ctx context.Context, id string, v map[string]string) (map[string]string, error) {
			if v["name"] == "" {
				return map[string]string{"name": "Enter a name."}, nil
			}
			_, err := w.pool.Exec(ctx, `update things set name = $2, status = $3 where id::text = $1`, id, v["name"], v["status"])
			return nil, err
		},
		Actions: []Action{
			{Key: "finish", Label: "Finish", Bulk: true, Run: func(ctx context.Context, r *http.Request, ids []string, _ string) (string, error) {
				w.ran = append(w.ran, "finish:"+strings.Join(ids, ","))
				if w.failRun != nil {
					return "", w.failRun
				}
				_, err := w.pool.Exec(ctx, `update things set status = 'done' where id::text = any($1)`, ids)
				return fmt.Sprintf("%d finished.", len(ids)), err
			}},
			{Key: "annotate", Label: "Annotate", Input: "Note", Run: func(ctx context.Context, r *http.Request, ids []string, input string) (string, error) {
				_, err := w.pool.Exec(ctx, `update things set note = $2 where id::text = any($1)`, ids, input)
				return "Noted.", err
			}},
		},
	})
	w.admin.AddPage(Page{
		Slug: "notes", Title: "Notes",
		View: func(r *http.Request) (templ.Component, error) { return templ.Raw("<p>notes page</p>"), nil },
		Post: func(http.ResponseWriter, *http.Request) (string, error) { return "Kept.", nil },
	})
	for _, fn := range change {
		fn(w, nil, w.admin)
	}
	mux := http.NewServeMux()
	w.mux = mux
	w.admin.Mount(muxRouter{mux})
	mux.HandleFunc("GET /login", func(rw http.ResponseWriter, r *http.Request) { rw.Write([]byte("login page")) })
	w.h = web.Flash(false)(w.auth.LoadUser(mux))

	w.boss = w.account("boss@example.com", auth.RoleAdmin)
	w.member = w.account("member@example.com", auth.RoleUser)
	return w
}

// account creates an account and returns its session cookie.
func (w *world) account(email string, role auth.Role) string {
	w.t.Helper()
	ctx := context.Background()
	if _, err := w.auth.CreateVerifiedUser(ctx, email, "a long enough password", role); err != nil {
		w.t.Fatal(err)
	}
	res, err := w.auth.Login(ctx, email, "a long enough password", auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		w.t.Fatal(err)
	}
	return w.auth.SessionCookieName() + "=" + res.SessionToken
}

func (w *world) get(path, cookie string) *httptest.ResponseRecorder {
	req := httptest.NewRequest("GET", path, nil)
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec
}

func (w *world) post(path, cookie string, form url.Values) *httptest.ResponseRecorder {
	req := httptest.NewRequest("POST", path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec
}

// seed adds things and returns their ids.
func (w *world) seed(names ...string) []string {
	w.t.Helper()
	ids := make([]string, len(names))
	for i, n := range names {
		if err := w.pool.QueryRow(context.Background(), `insert into things (name) values ($1) returning id::text`, n).Scan(&ids[i]); err != nil {
			w.t.Fatal(err)
		}
	}
	return ids
}

// audit returns the audit log as "action target ok" lines, oldest first.
func (w *world) audit() []string {
	w.t.Helper()
	rows, err := w.pool.Query(context.Background(), `select section, action, target, ok, actor_email from keel.admin_audit order by id`)
	if err != nil {
		w.t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var section, action, target, email string
		var ok bool
		if err := rows.Scan(&section, &action, &target, &ok, &email); err != nil {
			w.t.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %s %s %v %s", section, action, target, ok, email))
	}
	return out
}

func TestOnlyAdminsGetIn(t *testing.T) {
	w := newWorld(t)
	ids := w.seed("alpha")

	// Logged out: sent to log in, and brought back afterwards.
	rec := w.get("/admin/things", "")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/login?next=%2Fadmin%2Fthings" {
		t.Errorf("logged out: status %d, to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A member: the same answer as for a page that does not exist.
	for _, path := range []string{"/admin", "/admin/things", "/admin/things/" + ids[0], "/admin/things/export.csv", "/admin/notes"} {
		if rec := w.get(path, w.member); rec.Code != http.StatusNotFound {
			t.Errorf("a member opening %s: status %d", path, rec.Code)
		}
	}
	// A member cannot run anything, and nothing is recorded as done.
	if rec := w.post("/admin/things/"+ids[0]+"/actions/finish", w.member, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a member running an action: status %d", rec.Code)
	}
	if rec := w.post("/admin/things/"+ids[0], w.member, url.Values{"name": {"changed"}}); rec.Code != http.StatusNotFound {
		t.Errorf("a member saving a record: status %d", rec.Code)
	}
	if len(w.ran) != 0 || len(w.audit()) != 0 {
		t.Errorf("a member's requests ran %v and left %v in the audit log", w.ran, w.audit())
	}
	var name string
	w.pool.QueryRow(context.Background(), `select name from things`).Scan(&name)
	if name != "alpha" {
		t.Errorf("a member changed a record to %q", name)
	}

	// The admin gets in, and no cache may keep the page.
	rec = w.get("/admin/things", w.boss)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "alpha") {
		t.Fatalf("the admin: status %d", rec.Code)
	}
	if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q", cc)
	}
	body := rec.Body.String()
	for _, want := range []string{"Test Site", "boss@example.com", `href="/admin/notes"`, `aria-current="page"`} {
		if !strings.Contains(body, want) {
			t.Errorf("the panel's frame lacks %q", want)
		}
	}
}

func TestFurtherChecksCanBeAdded(t *testing.T) {
	w := newWorld(t, func(_ *world, c *Config, _ *Admin) {
		if c != nil {
			c.Protect = []func(http.Handler) http.Handler{func(next http.Handler) http.Handler {
				return http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
					http.Redirect(rw, r, "/account/two-factor", http.StatusSeeOther)
				})
			}}
		}
	})
	if rec := w.get("/admin/things", w.boss); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/two-factor" {
		t.Errorf("an admin who fails a further check: status %d", rec.Code)
	}
	// The role check still comes first: a member learns nothing.
	if rec := w.get("/admin/things", w.member); rec.Code != http.StatusNotFound {
		t.Errorf("a member: status %d", rec.Code)
	}
}

func TestSearchFilterSortAndPages(t *testing.T) {
	w := newWorld(t)
	var names []string
	for i := 0; i < 23; i++ {
		names = append(names, fmt.Sprintf("item %02d", i))
	}
	w.seed(names...)
	w.seed("100% done_now", "zebra")
	ctx := context.Background()
	w.pool.Exec(ctx, `update things set status = 'done', note = 'checked' where name in ('item 03', 'zebra')`)

	body := func(path string) string {
		rec := w.get(path, w.boss)
		if rec.Code != 200 {
			t.Fatalf("%s: status %d", path, rec.Code)
		}
		return rec.Body.String()
	}
	has := func(path string, want []string, not []string) {
		t.Helper()
		b := body(path)
		for _, s := range want {
			if !strings.Contains(b, ">"+s+"<") {
				t.Errorf("%s does not list %q", path, s)
			}
		}
		for _, s := range not {
			if strings.Contains(b, ">"+s+"<") {
				t.Errorf("%s lists %q", path, s)
			}
		}
	}
	// Ten to a page, by name; the second page carries on.
	has("/admin/things", []string{"100% done_now", "item 00", "item 08"}, []string{"item 09", "zebra"})
	has("/admin/things?page=3", []string{"item 19", "item 22", "zebra"}, []string{"item 18"})
	if !strings.Contains(body("/admin/things"), "25 rows") {
		t.Error("the total is not shown")
	}
	// A page past the end goes to the last one.
	if rec := w.get("/admin/things?page=99", w.boss); rec.Code != http.StatusSeeOther || !strings.Contains(rec.Header().Get("Location"), "page=3") {
		t.Errorf("a page past the end: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// Sorting the other way.
	has("/admin/things?sort=-name", []string{"zebra", "item 22"}, []string{"item 00"})
	// A sort key that is not a sortable column is ignored, not run.
	has("/admin/things?sort=status", []string{"item 00"}, []string{"zebra"})
	has("/admin/things?sort=t.id;drop+table+things", []string{"item 00"}, nil)

	// Search looks in the listed columns, and treats % and _ as plain text.
	has("/admin/things?q=zeb", []string{"zebra"}, []string{"item 00"})
	has("/admin/things?q=checked", []string{"item 03", "zebra"}, []string{"item 00"})
	has("/admin/things?q=%25", []string{"100% done_now"}, []string{"item 00"})
	has("/admin/things?q=done_now", []string{"100% done_now"}, nil)
	has("/admin/things?q=item_0", nil, []string{"item 00"})
	if !strings.Contains(body("/admin/things?q=nothing-like-this"), "Nothing matches") {
		t.Error("an empty search result does not say so")
	}
	// Text that would be SQL if it were pasted in is only searched for.
	has("/admin/things?q=%27%3B+drop+table+things%3B+--", nil, []string{"item 00"})
	var left int
	w.pool.QueryRow(ctx, `select count(*) from things`).Scan(&left)
	if left != 25 {
		t.Fatalf("%d things left", left)
	}

	// Filters: a plain one, one with its own condition, and both together.
	has("/admin/things?status=done", []string{"item 03", "zebra"}, []string{"item 00"})
	has("/admin/things?noted=yes", []string{"item 03", "zebra"}, []string{"item 00"})
	has("/admin/things?status=done&noted=no", nil, []string{"item 03", "zebra", "item 00"})
	// A value that is not one of the filter's options is ignored.
	has("/admin/things?status=archived", []string{"item 00"}, nil)
	has("/admin/things?noted=%27+or+1%3D1", []string{"item 00"}, nil)
	// A parameter that is not a declared filter does nothing.
	has("/admin/things?name=zebra", []string{"item 00"}, []string{"zebra"})
}

func TestExportSendsEveryMatchingRowAndIsRecorded(t *testing.T) {
	w := newWorld(t)
	var names []string
	for i := 0; i < 14; i++ {
		names = append(names, fmt.Sprintf("row %02d", i))
	}
	w.seed(names...)
	// Text a spreadsheet would run as a formula, and text CSV must quote.
	w.seed(`=HYPERLINK("http://evil.example","x")`, "+1", "-1", "@cmd", `quoted "name", with comma`)
	w.pool.Exec(context.Background(), `update things set status = 'done' where name like 'row 0%'`)

	rec := w.get("/admin/things/export.csv?status=new", w.boss)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/csv") ||
		rec.Header().Get("Content-Disposition") != `attachment; filename="things.csv"` {
		t.Fatalf("export: status %d, %q, %q", rec.Code, rec.Header().Get("Content-Type"), rec.Header().Get("Content-Disposition"))
	}
	lines, err := csv.NewReader(rec.Body).ReadAll()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := strings.Join(lines[0], "|"), "id|Name|Status|Created"; got != want {
		t.Fatalf("header %q; want %q", got, want)
	}
	// 4 rows "row 10".."row 13" and the 5 odd ones: more than fit the
	// table's page of ten would not matter; the filter does.
	if len(lines)-1 != 9 {
		t.Fatalf("%d rows exported; want the 9 that match the filter", len(lines)-1)
	}
	cells := map[string]bool{}
	for _, l := range lines[1:] {
		cells[l[1]] = true
	}
	for _, want := range []string{`'=HYPERLINK("http://evil.example","x")`, "'+1", "'-1", "'@cmd", `quoted "name", with comma`, "row 13"} {
		if !cells[want] {
			t.Errorf("the export lacks the cell %q", want)
		}
	}
	if got := w.audit(); len(got) != 1 || got[0] != "things export  true boss@example.com" {
		t.Errorf("audit log after an export: %q", got)
	}
}

func TestActionsRunAndAreRecorded(t *testing.T) {
	w := newWorld(t)
	ids := w.seed("a", "b", "c")

	// One record.
	rec := w.post("/admin/things/"+ids[0]+"/actions/finish", w.boss, nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/things/"+ids[0] {
		t.Fatalf("an action: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// Several, ticked in the table.
	rec = w.post("/admin/things/actions", w.boss, url.Values{"action": {"finish"}, "id": {ids[1], ids[2], ids[1]}, "back": {"/admin/things?page=2"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/things?page=2" {
		t.Fatalf("a bulk action: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if got := strings.Join(w.ran, " "); got != "finish:"+ids[0]+" finish:"+ids[1]+","+ids[2] {
		t.Fatalf("ran %q", got)
	}
	// An action that fails is recorded as failed, for each record.
	w.failRun = errors.New("the database said no: password=hunter2")
	rec = w.post("/admin/things/"+ids[0]+"/actions/finish", w.boss, nil)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("a failing action: status %d", rec.Code)
	}
	// The admin is not shown the raw error.
	page := w.getWithCookies("/admin/things/"+ids[0], w.boss, rec)
	if strings.Contains(page, "hunter2") || !strings.Contains(page, "did not work") {
		t.Errorf("after a failing action the page says: raw error shown=%v", strings.Contains(page, "hunter2"))
	}
	w.failRun = nil

	// An action that asks for text first.
	if rec := w.post("/admin/things/"+ids[0]+"/actions/annotate", w.boss, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("annotate without text: status %d", rec.Code)
	}
	w.post("/admin/things/"+ids[0]+"/actions/annotate", w.boss, url.Values{"input-annotate": {"looked at it"}})
	var note string
	w.pool.QueryRow(context.Background(), `select note from things where id::text = $1`, ids[0]).Scan(&note)
	if note != "looked at it" {
		t.Errorf("note = %q", note)
	}

	// Nothing ticked, an action that is not offered in bulk, an unknown one.
	if rec := w.post("/admin/things/actions", w.boss, url.Values{"action": {"finish"}}); rec.Code != http.StatusSeeOther {
		t.Errorf("a bulk action with nothing ticked: status %d", rec.Code)
	}
	if rec := w.post("/admin/things/actions", w.boss, url.Values{"action": {"annotate"}, "id": {ids[0]}}); rec.Code != http.StatusNotFound {
		t.Errorf("an action not offered in bulk: status %d", rec.Code)
	}
	if rec := w.post("/admin/things/"+ids[0]+"/actions/explode", w.boss, nil); rec.Code != http.StatusNotFound {
		t.Errorf("an unknown action: status %d", rec.Code)
	}
	// A "back" address outside the section is not followed.
	rec = w.post("/admin/things/actions", w.boss, url.Values{"action": {"finish"}, "id": {ids[0]}, "back": {"https://evil.example/"}})
	if rec.Header().Get("Location") != "/admin/things" {
		t.Errorf("an outside back address was followed: %q", rec.Header().Get("Location"))
	}

	want := []string{
		"things action:finish " + ids[0] + " true boss@example.com",
		"things action:finish " + ids[1] + " true boss@example.com",
		"things action:finish " + ids[2] + " true boss@example.com",
		"things action:finish " + ids[0] + " false boss@example.com",
		"things action:annotate " + ids[0] + " false boss@example.com",
		"things action:annotate " + ids[0] + " true boss@example.com",
		"things action:finish  false boss@example.com",
		"things post actions false boss@example.com",
		"things post " + ids[0] + "/actions/explode false boss@example.com",
		"things action:finish " + ids[0] + " true boss@example.com",
	}
	got := w.audit()
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("audit log:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	// The stored reason for the failure is kept for the record.
	var reason string
	w.pool.QueryRow(context.Background(), `select error from keel.admin_audit where not ok order by id limit 1`).Scan(&reason)
	if !strings.Contains(reason, "the database said no") {
		t.Errorf("the audit log's reason: %q", reason)
	}
}

// getWithCookies opens a page carrying the cookies an earlier answer set,
// so one-time messages show.
func (w *world) getWithCookies(path, cookie string, earlier *httptest.ResponseRecorder) string {
	req := httptest.NewRequest("GET", path, nil)
	req.Header.Set("Cookie", cookie)
	for _, c := range earlier.Result().Cookies() {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	w.h.ServeHTTP(rec, req)
	return rec.Body.String()
}

func TestDetailAndEdit(t *testing.T) {
	w := newWorld(t)
	ids := w.seed("first thing")
	base := "/admin/things/" + ids[0]

	rec := w.get(base, w.boss)
	body := rec.Body.String()
	for _, want := range []string{"first thing", "Created", `action="` + base + `/actions/finish"`, `href="` + base + `/edit"`, "Note"} {
		if rec.Code != 200 || !strings.Contains(body, want) {
			t.Errorf("the detail page (status %d) lacks %q", rec.Code, want)
		}
	}
	if rec := w.get("/admin/things/999999", w.boss); rec.Code != http.StatusNotFound {
		t.Errorf("a record that does not exist: status %d", rec.Code)
	}
	if rec := w.get("/admin/things/1%20or%201=1", w.boss); rec.Code != http.StatusNotFound {
		t.Errorf("an id that is not one: status %d", rec.Code)
	}

	// The form shows the current values.
	body = w.get(base+"/edit", w.boss).Body.String()
	if !strings.Contains(body, `value="first thing"`) {
		t.Error("the edit form does not hold the current name")
	}
	// A problem: nothing saved, the form comes back with what was typed.
	rec = w.post(base, w.boss, url.Values{"name": {""}, "status": {"done"}})
	if rec.Code != http.StatusUnprocessableEntity || !strings.Contains(rec.Body.String(), "Enter a name.") {
		t.Fatalf("a form with a problem: status %d", rec.Code)
	}
	// Saved.
	rec = w.post(base, w.boss, url.Values{"name": {"renamed"}, "status": {"done"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != base {
		t.Fatalf("saving: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	var name, status string
	w.pool.QueryRow(context.Background(), `select name, status from things`).Scan(&name, &status)
	if name != "renamed" || status != "done" {
		t.Errorf("saved %q, %q", name, status)
	}
	got := w.audit()
	if len(got) != 2 || got[0] != "things update "+ids[0]+" false boss@example.com" || got[1] != "things update "+ids[0]+" true boss@example.com" {
		t.Errorf("audit log: %q", got)
	}
	var detail string
	w.pool.QueryRow(context.Background(), `select detail::text from keel.admin_audit order by id desc limit 1`).Scan(&detail)
	if !strings.Contains(detail, `"name"`) || !strings.Contains(detail, `"status"`) || strings.Contains(detail, "renamed") {
		t.Errorf("the audit line should name the changed fields, not their values: %s", detail)
	}
}

func TestAPageThatRecordsNothingIsStillRecorded(t *testing.T) {
	w := newWorld(t)
	if rec := w.get("/admin/notes", w.boss); rec.Code != 200 || !strings.Contains(rec.Body.String(), "notes page") {
		t.Fatalf("the page: status %d", rec.Code)
	}
	if rec := w.post("/admin/notes", w.boss, nil); rec.Code != http.StatusSeeOther {
		t.Fatalf("posting to the page: status %d", rec.Code)
	}
	if got := w.audit(); len(got) != 1 || got[0] != "notes post  true boss@example.com" {
		t.Errorf("audit log: %q", got)
	}
}

func TestChartAndCells(t *testing.T) {
	c := ChartData{Title: "Sign-ups", Total: "6", Note: "last 3 days", Points: []Point{{"1 Jan", 1}, {"2 Jan", 0}, {"3 Jan", 5}}}
	bars := c.bars()
	if len(bars) != 3 || bars[1].H != "0" || bars[2].H != "116" || bars[0].Tip != "1 Jan: 1" {
		t.Errorf("bars: %+v", bars)
	}
	if c.label() != "Sign-ups: 6, last 3 days" {
		t.Errorf("label %q", c.label())
	}
	var sb strings.Builder
	if err := Chart(c).Render(context.Background(), &sb); err != nil {
		t.Fatal(err)
	}
	// The page's policy forbids inline styles; the chart must not need any.
	if strings.Contains(sb.String(), "style=") {
		t.Error("the chart uses an inline style")
	}
	if !strings.Contains(sb.String(), `aria-label="Sign-ups: 6, last 3 days"`) || !strings.Contains(sb.String(), "<title>3 Jan: 5</title>") {
		t.Errorf("the chart lacks its description or a bar's value:\n%s", sb.String())
	}
	if got := showTime("2027-01-02T03:04:05Z"); got != "2 Jan 2027, 03:04 UTC" {
		t.Errorf("showTime = %q", got)
	}
	if got := showTime("not a time"); got != "not a time" {
		t.Errorf("showTime of other text = %q", got)
	}
	for in, want := range map[string]string{"=1+1": "'=1+1", "plain": "plain", "": "", "-5": "'-5", "\tx": "'\tx"} {
		if got := csvSafe(in); got != want {
			t.Errorf("csvSafe(%q) = %q; want %q", in, got, want)
		}
	}
}

func TestBadSectionsAreRefusedAtStartup(t *testing.T) {
	w := newWorld(t)
	list := func(context.Context, Query) (Result, error) { return Result{}, nil }
	cols := []Column{{Key: "a", Label: "A"}}
	for name, fn := range map[string]func(){
		"twice":    func() { w.admin.Add(Resource{Slug: "things", Title: "T", Columns: cols, List: list}) },
		"no list":  func() { w.admin.Add(Resource{Slug: "x", Title: "T", Columns: cols}) },
		"bad slug": func() { w.admin.Add(Resource{Slug: "X/../y", Title: "T", Columns: cols, List: list}) },
		"bad sort": func() {
			w.admin.Add(Resource{Slug: "y", Title: "T", Columns: cols, List: list, DefaultSort: ui.Sort{Key: "a"}})
		},
		"fields no get": func() {
			w.admin.Add(Resource{Slug: "z", Title: "T", Columns: cols, List: list, Fields: []Field{{Key: "a", Label: "A"}}})
		},
		"empty table": func() { SQL(w.pool, Table{}) },
		"action no run": func() {
			w.admin.Add(Resource{Slug: "q", Title: "T", Columns: cols, List: list, Actions: []Action{{Key: "a", Label: "A"}}})
		},
		"page no view":    func() { w.admin.AddPage(Page{Slug: "p", Title: "P"}) },
		"missing config":  func() { New(Config{}) },
		"duplicate colum": func() { w.admin.Add(Resource{Slug: "d", Title: "T", Columns: append(cols, cols...), List: list}) },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s: no panic", name)
				}
			}()
			fn()
		}()
	}
}

func TestTheAuditLineSurvivesTextTheDatabaseWouldRefuse(t *testing.T) {
	w := newWorld(t)
	ids := w.seed("a")
	// A reason with a NUL in it is refused before anything runs, and that
	// refusal is itself recorded.
	rec := w.post("/admin/things/"+ids[0]+"/actions/annotate", w.boss, url.Values{"input-annotate": {"help\x00me"}})
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("status %d", rec.Code)
	}
	var note string
	w.pool.QueryRow(context.Background(), `select note from things`).Scan(&note)
	if note != "" {
		t.Errorf("an action ran with a control character in its text: %q", note)
	}
	// An address with bytes that are not text still leaves its line.
	w.post("/admin/things/%ff%00x/actions/finish", w.boss, nil)
	// A failure whose text is long and not ASCII, cut where a character
	// would be split.
	w.failRun = errors.New(strings.Repeat("é", 600))
	w.post("/admin/things/"+ids[0]+"/actions/finish", w.boss, nil)
	w.failRun = nil
	if got := w.audit(); len(got) != 3 {
		t.Fatalf("%d audit lines; want one for each of the three requests:\n%s", len(got), strings.Join(got, "\n"))
	}
}

func TestAPanicInAnActionStillLeavesAnAuditLine(t *testing.T) {
	w := newWorld(t, func(_ *world, c *Config, a *Admin) {
		if a != nil {
			a.AddPage(Page{
				Slug: "danger", Title: "Danger",
				View: func(*http.Request) (templ.Component, error) { return templ.NopComponent, nil },
				Post: func(http.ResponseWriter, *http.Request) (string, error) { panic("changed something, then fell over") },
			})
		}
	})
	func() {
		defer func() {
			if recover() == nil {
				t.Error("the panic did not carry on to the site's recovery")
			}
		}()
		w.post("/admin/danger", w.boss, nil)
	}()
	got := w.audit()
	if len(got) != 1 || got[0] != "danger post  false boss@example.com" {
		t.Fatalf("audit log after a panic: %q", got)
	}
}
