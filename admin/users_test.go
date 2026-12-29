package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/auth"
)

// strict returns a world whose panel asks for two-factor, as a real one
// does, with the standard sections.
func strict(t *testing.T) *world {
	t.Helper()
	return newWorld(t, func(w *world, c *Config, a *Admin) {
		if c != nil {
			c.PasswordOnly = false
		}
		if a != nil {
			a.AddStandard(Standard{})
		}
	})
}

// withTwoFactor sets two-factor up for the account behind a session cookie
// and returns the cookie of the session that passed it.
func (w *world) withTwoFactor(cookie string) string {
	w.t.Helper()
	ctx := context.Background()
	token := strings.TrimPrefix(cookie, w.auth.SessionCookieName()+"=")
	setup, err := w.auth.SetUpTwoFactor(ctx, token, auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		w.t.Fatal(err)
	}
	code, err := auth.TOTPCode(setup.Secret, w.now)
	if err != nil {
		w.t.Fatal(err)
	}
	fresh, _, err := w.auth.ConfirmTwoFactor(ctx, token, code, auth.Meta{IP: "127.0.0.1"})
	if err != nil {
		w.t.Fatal(err)
	}
	return w.auth.SessionCookieName() + "=" + fresh
}

// jar keeps cookies across requests, like a browser.
type jar map[string]string

func (j jar) header() string {
	var parts []string
	for k, v := range j {
		parts = append(parts, k+"="+v)
	}
	return strings.Join(parts, "; ")
}

func (j jar) take(rec *httptest.ResponseRecorder) {
	for _, c := range rec.Result().Cookies() {
		if c.MaxAge < 0 || c.Value == "" {
			delete(j, c.Name)
		} else {
			j[c.Name] = c.Value
		}
	}
}

func jarOf(cookie string) jar {
	name, value, _ := strings.Cut(cookie, "=")
	return jar{name: value}
}

func TestThePanelNeedsTwoFactorAndAFreshLogin(t *testing.T) {
	w := strict(t)

	// A password alone does not open the panel: the admin is sent to set
	// two-factor up.
	rec := w.get("/admin/users", w.boss)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/two-factor" {
		t.Fatalf("a password-only admin session: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec := w.post("/admin/users/1/actions/suspend", w.boss, nil); rec.Code == http.StatusSeeOther && strings.HasPrefix(rec.Header().Get("Location"), "/admin") {
		t.Fatal("a password-only admin session ran an action")
	}

	boss := w.withTwoFactor(w.boss)
	if rec := w.get("/admin/users", boss); rec.Code != 200 {
		t.Fatalf("an admin who passed two-factor: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A member is still told there is nothing here, two-factor or not.
	if rec := w.get("/admin/users", w.withTwoFactor(w.member)); rec.Code != http.StatusNotFound {
		t.Errorf("a member with two-factor: status %d", rec.Code)
	}

	// Half an hour later the password is asked for again.
	w.now = w.now.Add(31 * time.Minute)
	rec = w.get("/admin/users", boss)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/account/confirm") {
		t.Errorf("after 31 minutes: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// After twelve hours the session no longer opens the panel at all.
	w.now = w.now.Add(12 * time.Hour)
	// The session is ended; the next request finds nobody logged in.
	if rec = w.get("/admin/users", boss); rec.Code != http.StatusSeeOther {
		t.Errorf("after 12 hours: status %d", rec.Code)
	}
	rec = w.get("/admin/users", boss)
	if rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Errorf("after 12 hours, the second request: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestAPanelWithoutTwoFactorMustBeAskedFor(t *testing.T) {
	w := newWorld(t)
	// A site with no two-factor key.
	plain := auth.New(w.pool, nil, nil, quiet{}, w.log, auth.Options{Password: auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, Concurrent: 2}})
	c := w.admin.c
	c.Auth, c.PasswordOnly = plain, false
	func() {
		defer func() {
			r := recover()
			if r == nil || !strings.Contains(r.(string), "AUTH_SECRET_KEY") {
				t.Errorf("starting a panel that cannot require two-factor: %v", r)
			}
		}()
		New(c)
	}()
	c.PasswordOnly = true
	New(c) // asked for: fine
}

func TestUserActions(t *testing.T) {
	w := strict(t)
	boss := w.withTwoFactor(w.boss)
	ctx := context.Background()
	var bossID, memberID string
	w.pool.QueryRow(ctx, `select id::text from keel.users where email = 'boss@example.com'`).Scan(&bossID)
	w.pool.QueryRow(ctx, `select id::text from keel.users where email = 'member@example.com'`).Scan(&memberID)
	base := "/admin/users/" + memberID

	body := w.get(base, boss).Body.String()
	for _, want := range []string{"member@example.com", "Sessions", "/actions/suspend", "/actions/make-admin", "/actions/act-as", "/actions/delete"} {
		if !strings.Contains(body, want) {
			t.Errorf("the account's page lacks %q", want)
		}
	}
	for _, not := range []string{"/actions/unsuspend", "/actions/make-member", "/actions/two-factor-off"} {
		if strings.Contains(body, not) {
			t.Errorf("the account's page offers %q, which does not apply", not)
		}
	}
	// An admin's own page offers nothing that would lock them out.
	own := w.get("/admin/users/"+bossID, boss).Body.String()
	for _, not := range []string{"/actions/suspend", "/actions/make-member", "/actions/delete", "/actions/act-as", "/actions/two-factor-off"} {
		if strings.Contains(own, not) {
			t.Errorf("an admin's own page offers %q", not)
		}
	}
	// Asking anyway is refused, and recorded as refused.
	w.post("/admin/users/"+bossID+"/actions/suspend", boss, nil)
	var suspended bool
	w.pool.QueryRow(ctx, `select suspended_at is not null from keel.users where id::text = $1`, bossID).Scan(&suspended)
	if suspended {
		t.Fatal("an admin suspended themselves")
	}

	// Suspend: the member is logged out at once.
	w.post(base+"/actions/suspend", boss, nil)
	if rec := w.get("/admin/users", w.member); rec.Code != http.StatusSeeOther {
		t.Errorf("a suspended member's session still works: status %d", rec.Code)
	}
	if body := w.get(base, boss).Body.String(); !strings.Contains(body, "suspended") || !strings.Contains(body, "/actions/unsuspend") {
		t.Error("the page does not show the account as suspended")
	}
	w.post(base+"/actions/unsuspend", boss, nil)
	w.post(base+"/actions/make-admin", boss, nil)
	var role string
	w.pool.QueryRow(ctx, `select role from keel.users where id::text = $1`, memberID).Scan(&role)
	if role != "admin" {
		t.Errorf("after Make an admin the role is %q", role)
	}
	w.post(base+"/actions/make-member", boss, nil)
	w.post(base+"/actions/send-reset", boss, nil)
	rec := w.post(base+"/actions/delete", boss, nil)
	if rec.Header().Get("Location") != "/admin/users" {
		t.Errorf("after deleting, sent to %q", rec.Header().Get("Location"))
	}
	var left int
	w.pool.QueryRow(ctx, `select count(*) from keel.users where id::text = $1`, memberID).Scan(&left)
	if left != 0 {
		t.Error("the account was not deleted")
	}
	if rec := w.get(base, boss); rec.Code != http.StatusNotFound {
		t.Errorf("a deleted account's page: status %d", rec.Code)
	}

	got := strings.Join(w.audit(), "\n")
	for _, want := range []string{
		"users action:suspend " + bossID + " false boss@example.com",
		"users action:suspend " + memberID + " true boss@example.com",
		"users action:unsuspend " + memberID + " true",
		"users action:make-admin " + memberID + " true",
		"users action:make-member " + memberID + " true",
		"users action:send-reset " + memberID + " true",
		"users action:delete " + memberID + " true",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the audit log lacks %q:\n%s", want, got)
		}
	}
	// The account's own security log names the admin who did it.
	var events int
	w.pool.QueryRow(ctx, `select count(*) from keel.security_events where type in ('user_suspended', 'role_changed') and detail::text like '%by_admin%'`).Scan(&events)
	if events < 2 {
		t.Errorf("%d security events name the admin; want at least the suspension and the role change", events)
	}
}

func TestUsingTheSiteAsAnAccount(t *testing.T) {
	w := strict(t)
	// A page of the site that shows the bar, as a site's layout would.
	w.mux.HandleFunc("GET /{$}", func(rw http.ResponseWriter, r *http.Request) {
		ActingBar(w.admin.Acting(r.Context())).Render(r.Context(), rw)
		if u := auth.CurrentUser(r.Context()); u != nil {
			rw.Write([]byte(" [" + u.Email + "]"))
		}
	})
	ctx := context.Background()
	var memberID string
	w.pool.QueryRow(ctx, `select id::text from keel.users where email = 'member@example.com'`).Scan(&memberID)
	browser := jarOf(w.withTwoFactor(w.boss))
	do := func(method, path string, form url.Values) *httptest.ResponseRecorder {
		var rec *httptest.ResponseRecorder
		if method == "GET" {
			rec = w.get(path, browser.header())
		} else {
			rec = w.post(path, browser.header(), form)
		}
		browser.take(rec)
		return rec
	}

	// A reason is required.
	do("POST", "/admin/users/"+memberID+"/actions/act-as", nil)
	if body := do("GET", "/", nil).Body.String(); !strings.Contains(body, "[boss@example.com]") {
		t.Fatalf("acting started without a reason: %s", body)
	}

	rec := do("POST", "/admin/users/"+memberID+"/actions/act-as", url.Values{"input-act-as": {"Ticket 42: cannot see their files"}})
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Fatalf("starting: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	body := do("GET", "/", nil).Body.String()
	for _, want := range []string{"[member@example.com]", "You are using the site as", "Ticket 42: cannot see their files", `action="/admin/stop-acting"`} {
		if !strings.Contains(body, want) {
			t.Errorf("while acting, the page lacks %q:\n%s", want, body)
		}
	}
	// While acting, the admin is the member: the panel is not there.
	if rec := do("GET", "/admin/users", nil); rec.Code != http.StatusNotFound {
		t.Errorf("the panel while acting: status %d", rec.Code)
	}
	if rec := do("POST", "/admin/users/"+memberID+"/actions/suspend", nil); rec.Code != http.StatusNotFound {
		t.Errorf("an admin action while acting: status %d", rec.Code)
	}

	// Stop: back in the panel as the admin, on the account's page.
	rec = do("POST", "/admin/stop-acting", nil)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/admin/users/"+memberID {
		t.Fatalf("stopping: status %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if _, kept := browser[w.admin.returnCookie()]; kept {
		t.Error("the cookie that kept the admin's session was not removed")
	}
	if rec := do("GET", "/admin/users/"+memberID, nil); rec.Code != 200 {
		t.Errorf("the panel after stopping: status %d", rec.Code)
	}
	if body := do("GET", "/", nil).Body.String(); strings.Contains(body, "You are using the site as") {
		t.Error("the bar is still shown after stopping")
	}
	// Stopping when not acting does nothing and reveals nothing.
	if rec := do("POST", "/admin/stop-acting", nil); rec.Code != http.StatusNotFound {
		t.Errorf("stopping when not acting: status %d", rec.Code)
	}
	if rec := w.post("/admin/stop-acting", w.member, nil); rec.Code != http.StatusNotFound {
		t.Errorf("a member posting to stop: status %d", rec.Code)
	}

	got := strings.Join(w.audit(), "\n")
	for _, want := range []string{
		"users action:act-as " + memberID + " false boss@example.com",
		"users action:act-as " + memberID + " true boss@example.com",
		"users action:stop-acting " + memberID + " true boss@example.com",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("the audit log lacks %q:\n%s", want, got)
		}
	}
	var reason string
	w.pool.QueryRow(ctx, `select detail->>'input' from keel.admin_audit where action = 'action:act-as' and ok`).Scan(&reason)
	if reason != "Ticket 42: cannot see their files" {
		t.Errorf("the audit log's reason: %q", reason)
	}
	// Both accounts' security logs have the start and the stop.
	var events int
	w.pool.QueryRow(ctx, `select count(*) from keel.security_events where type in ('acting_started', 'acting_stopped')`).Scan(&events)
	if events != 4 {
		t.Errorf("%d acting events; want a start and a stop on each account", events)
	}

	// A stolen return cookie is no use to a member: stopping needs an
	// acting session, and the cookie alone opens nothing.
	thief := jarOf(w.member)
	thief[w.admin.returnCookie()] = "not-a-session"
	if rec := w.post("/admin/stop-acting", thief.header(), nil); rec.Code != http.StatusNotFound {
		t.Errorf("a member with a made-up return cookie: status %d", rec.Code)
	}
}
