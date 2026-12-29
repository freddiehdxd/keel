package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/web"
)

// admin makes an admin account, logs it in and returns its ID, its session
// token and a context that carries it, the way a request's context does
// after LoadUser.
func (w *world) admin(email string) (id int64, token string, ctx context.Context) {
	w.t.Helper()
	u, err := w.s.CreateVerifiedUser(context.Background(), email, goodPassword, RoleAdmin)
	if err != nil {
		w.t.Fatal(err)
	}
	token = w.login(email, meta).SessionToken
	return u.ID, token, w.as(token)
}

// as returns a context carrying the session's account, as LoadUser makes it.
func (w *world) as(token string) context.Context {
	w.t.Helper()
	sess, u, err := w.s.Authenticate(context.Background(), token)
	if err != nil {
		w.t.Fatalf("authenticate: %v", err)
	}
	return withUser(context.Background(), sess, u)
}

// userID returns the ID of the account with an address.
func (w *world) userID(email string) int64 {
	w.t.Helper()
	u, err := w.s.UserByEmail(context.Background(), email)
	if err != nil {
		w.t.Fatalf("UserByEmail(%s): %v", email, err)
	}
	return u.ID
}

// lastEvent returns the detail of the newest event of a type about a user.
func (w *world) lastEvent(typ string, userID int64) string {
	w.t.Helper()
	var detail string
	err := w.pool.QueryRow(context.Background(), `select detail::text from keel.security_events where type = $1 and user_id = $2 order by id desc limit 1`, typ, userID).Scan(&detail)
	if err != nil {
		w.t.Fatalf("no %s event about user %d: %v", typ, userID, err)
	}
	return detail
}

func TestOperatorFunctionsNeedAnAdminBehindThem(t *testing.T) {
	w := newWorld(t)
	_, adminToken, adminCtx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	w.signUp("q@example.com")
	target := w.userID("p@example.com")
	memberToken := w.login("q@example.com", meta).SessionToken
	acting, err := w.s.StartActing(context.Background(), adminToken, w.userID("q@example.com"), "support ticket 1", meta)
	if err != nil {
		t.Fatal(err)
	}
	suspended := *CurrentUser(adminCtx)
	suspended.Suspended = true

	for who, ctx := range map[string]context.Context{
		"nobody":                    context.Background(),
		"a member":                  w.as(memberToken),
		"an admin acting as member": w.as(acting),
		"a suspended admin":         withUser(context.Background(), CurrentSession(adminCtx), &suspended),
		"an admin on an acting session": withUser(context.Background(),
			&Session{UserID: 1, ActingAdmin: 99}, CurrentUser(adminCtx)),
	} {
		for name, call := range map[string]func() error{
			"SetRole":           func() error { return w.s.SetRole(ctx, target, RoleAdmin) },
			"Suspend":           func() error { return w.s.Suspend(ctx, target) },
			"Unsuspend":         func() error { return w.s.Unsuspend(ctx, target) },
			"DeleteUser":        func() error { return w.s.DeleteUser(ctx, target) },
			"SendPasswordReset": func() error { return w.s.SendPasswordReset(ctx, target) },
			"EndSessionsOf":     func() error { return w.s.EndSessionsOf(ctx, target) },
			"DisableTwoFactor":  func() error { return w.s.DisableTwoFactor(ctx, target) },
		} {
			if err := call(); !errors.Is(err, ErrNotAdmin) {
				t.Errorf("%s called by %s: %v", name, who, err)
			}
		}
	}
	u, err := w.s.UserByID(context.Background(), target)
	if err != nil || u.Role != RoleUser || u.Suspended {
		t.Fatalf("the account was changed: %+v, %v", u, err)
	}
	// Only the two sign-up emails went out: nothing was sent for a refusal.
	if w.mail.kinds() != "verify,verify" {
		t.Fatalf("emails sent: %s", w.mail.kinds())
	}
}

func TestLookUps(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("Person@Example.com")
	u, err := w.s.UserByEmail(ctx, "  person@EXAMPLE.com ")
	if err != nil || u.Email != "Person@Example.com" || u.Role != RoleUser {
		t.Fatalf("UserByEmail = %+v, %v", u, err)
	}
	same, err := w.s.UserByID(ctx, u.ID)
	if err != nil || *same != *u {
		t.Fatalf("UserByID = %+v, %v", same, err)
	}
	if _, err := w.s.UserByID(ctx, u.ID+100); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("an unknown ID: %v", err)
	}
	for _, email := range []string{"nobody@example.com", "not an address", ""} {
		if _, err := w.s.UserByEmail(ctx, email); !errors.Is(err, ErrUserNotFound) {
			t.Fatalf("UserByEmail(%q): %v", email, err)
		}
	}
}

func TestSetRole(t *testing.T) {
	w := newWorld(t)
	adminID, _, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	session := w.login("p@example.com", meta).SessionToken

	if err := w.s.SetRole(ctx, id, RoleAdmin); err != nil {
		t.Fatal(err)
	}
	// The change reaches the account's live session at once.
	if _, u, err := w.s.Authenticate(context.Background(), session); err != nil || u.Role != RoleAdmin {
		t.Fatalf("after SetRole: %+v, %v", u, err)
	}
	detail := w.lastEvent("role_changed", id)
	if !strings.Contains(detail, `"by_admin": 1`) || !strings.Contains(detail, `"role": "admin"`) || !strings.Contains(detail, `"was": "user"`) {
		t.Fatalf("role_changed event = %s (admin is %d)", detail, adminID)
	}
	if err := w.s.SetRole(ctx, id, RoleUser); err != nil {
		t.Fatal(err)
	}
	if u, _ := w.s.UserByID(ctx, id); u.Role != RoleUser {
		t.Fatal("the role was not changed back")
	}
	if err := w.s.SetRole(ctx, adminID, RoleUser); !errors.Is(err, ErrOwnAccount) {
		t.Fatalf("an admin changing their own role: %v", err)
	}
	if err := w.s.SetRole(ctx, id, Role("owner")); err == nil {
		t.Fatal("an unknown role was accepted")
	}
	if err := w.s.SetRole(ctx, id+100, RoleAdmin); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("an unknown account: %v", err)
	}
}

func TestSuspendEndsSessionsAndUnsuspendLetsBackIn(t *testing.T) {
	w := newWorld(t)
	adminID, _, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	one := w.login("p@example.com", meta)
	two := w.login("p@example.com", Meta{IP: "198.51.100.2", Device: one.DeviceToken})

	if err := w.s.Suspend(ctx, id); err != nil {
		t.Fatal(err)
	}
	if w.redisKeys("sess") != 1 { // only the admin's
		t.Fatalf("%d sessions are left in the store", w.redisKeys("sess"))
	}
	for _, token := range []string{one.SessionToken, two.SessionToken} {
		if _, _, err := w.s.Authenticate(context.Background(), token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("a suspended account's session still works: %v", err)
		}
	}
	if _, err := w.s.Login(context.Background(), "p@example.com", goodPassword, meta); !errors.Is(err, ErrSuspended) {
		t.Fatalf("login while suspended: %v", err)
	}
	if !strings.Contains(w.lastEvent("user_suspended", id), `"by_admin": 1`) {
		t.Fatalf("user_suspended event = %s", w.lastEvent("user_suspended", id))
	}
	if err := w.s.SendPasswordReset(ctx, id); !errors.Is(err, ErrSuspended) {
		t.Fatalf("a reset link for a suspended account: %v", err)
	}
	if err := w.s.Suspend(ctx, adminID); !errors.Is(err, ErrOwnAccount) {
		t.Fatalf("an admin suspending their own account: %v", err)
	}

	w.advance(time.Minute)
	if err := w.s.Unsuspend(ctx, id); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.lastEvent("user_unsuspended", id), `"by_admin": 1`) {
		t.Fatal("no user_unsuspended event naming the admin")
	}
	w.login("p@example.com", Meta{IP: "198.51.100.3", Device: one.DeviceToken})
}

// A session the store failed to delete when the account was suspended must
// not come back to life when the suspension is lifted.
func TestSessionsFromBeforeASuspensionStayDead(t *testing.T) {
	w := newWorld(t)
	_, _, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	old := w.login("p@example.com", meta).SessionToken
	saved, err := w.redis.HGetAll(context.Background(), w.s.sessionKey(sessionID(old))).Result()
	if err != nil {
		t.Fatal(err)
	}
	w.advance(time.Minute)
	if err := w.s.Suspend(ctx, id); err != nil {
		t.Fatal(err)
	}
	// Put the session back, as if deleting it had failed.
	if err := w.redis.HSet(context.Background(), w.s.sessionKey(sessionID(old)), saved).Err(); err != nil {
		t.Fatal(err)
	}
	if err := w.s.Unsuspend(ctx, id); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(context.Background(), old); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a session from before the suspension works again: %v", err)
	}
}

func TestDeleteUserRunsTheSameHooksAsDeleteAccount(t *testing.T) {
	w := newWorld(t)
	adminID, _, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	session := w.login("p@example.com", meta).SessionToken

	var hooked []int64
	fail := true
	w.s.OnDelete(func(ctx context.Context, tx pgx.Tx, userID int64) error {
		if fail {
			return errors.New("the site says no")
		}
		hooked = append(hooked, userID)
		return nil
	})
	if err := w.s.DeleteUser(ctx, id); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("delete with a failing hook: %v", err)
	}
	if _, _, err := w.s.Authenticate(context.Background(), session); err != nil {
		t.Fatalf("the account was harmed although its deletion failed: %v", err)
	}
	fail = false
	if err := w.s.DeleteUser(ctx, id); err != nil {
		t.Fatal(err)
	}
	if len(hooked) != 1 || hooked[0] != id {
		t.Fatalf("hooks ran for %v, want [%d]", hooked, id)
	}
	if _, err := w.s.UserByID(ctx, id); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("the account still exists: %v", err)
	}
	if _, _, err := w.s.Authenticate(context.Background(), session); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a deleted account's session still works: %v", err)
	}
	var detail string
	if err := w.pool.QueryRow(ctx, `select detail::text from keel.security_events where type = 'account_deleted'`).Scan(&detail); err != nil ||
		!strings.Contains(detail, `"by_admin": 1`) || !strings.Contains(detail, `"deleted_user": 2`) {
		t.Fatalf("account_deleted event = %s, %v", detail, err)
	}
	if err := w.s.DeleteUser(ctx, adminID); !errors.Is(err, ErrOwnAccount) {
		t.Fatalf("an admin deleting their own account: %v", err)
	}
	if err := w.s.DeleteUser(ctx, id); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("deleting twice: %v", err)
	}
}

func TestSendPasswordResetSendsTheNormalLink(t *testing.T) {
	w := newWorld(t)
	_, _, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	if err := w.s.SendPasswordReset(ctx, id); err != nil {
		t.Fatal(err)
	}
	m := w.mail.last(t, "reset")
	if m.to != "p@example.com" {
		t.Fatalf("the link went to %s", m.to)
	}
	if detail := w.lastEvent("password_reset_requested", id); !strings.Contains(detail, `"by_admin": 1`) || strings.Contains(detail, m.token) {
		t.Fatalf("event = %s", detail)
	}
	if err := w.s.ResetPassword(context.Background(), m.token, "a brand new password", meta); err != nil {
		t.Fatalf("the link does not work: %v", err)
	}
	if _, err := w.s.Login(context.Background(), "p@example.com", "a brand new password", meta); err != nil {
		t.Fatal(err)
	}
}

func TestSessionsOfAndEndSessionsOf(t *testing.T) {
	w := newWorld(t)
	_, adminToken, ctx := w.admin("admin@example.com")
	w.signUp("p@example.com")
	id := w.userID("p@example.com")
	one := w.login("p@example.com", meta)
	w.advance(2 * time.Minute)
	two := w.login("p@example.com", Meta{IP: "198.51.100.2", UserAgent: "Phone", Device: one.DeviceToken})

	list, err := w.s.SessionsOf(ctx, id)
	if err != nil || len(list) != 2 {
		t.Fatalf("SessionsOf = %+v, %v", list, err)
	}
	if list[0].ID != sessionID(two.SessionToken) || list[0].IP != "198.51.100.2" || list[0].UserAgent != "Phone" || list[0].Current || list[1].Current {
		t.Fatalf("the list = %+v", list)
	}
	if list[0].CreatedAt.IsZero() || list[0].AuthAt.IsZero() || !list[1].CreatedAt.Before(list[0].CreatedAt) {
		t.Fatalf("the sessions do not say when they began: %+v", list)
	}
	if err := w.s.EndSessionsOf(ctx, id); err != nil {
		t.Fatal(err)
	}
	for _, token := range []string{one.SessionToken, two.SessionToken} {
		if _, _, err := w.s.Authenticate(context.Background(), token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("a session survived EndSessionsOf: %v", err)
		}
	}
	if list, err := w.s.SessionsOf(ctx, id); err != nil || len(list) != 0 {
		t.Fatalf("after EndSessionsOf: %+v, %v", list, err)
	}
	if !strings.Contains(w.lastEvent("sessions_ended", id), `"by_admin": 1`) {
		t.Fatal("no sessions_ended event naming the admin")
	}
	// The admin's own session was not touched, and the member can log in
	// again.
	if _, _, err := w.s.Authenticate(context.Background(), adminToken); err != nil {
		t.Fatalf("the admin was logged out: %v", err)
	}
	w.advance(time.Second)
	w.login("p@example.com", Meta{IP: "198.51.100.2", Device: one.DeviceToken})
}

func TestDisableTwoFactorForALockedOutAccount(t *testing.T) {
	w := newWorld(t, withKey)
	adminID, _, ctx := w.admin("admin@example.com")
	secret, session, codes := w.member("p@example.com")
	id := w.userID("p@example.com")
	stale := w.firstStep("p@example.com", meta)

	if err := w.s.DisableTwoFactor(ctx, id); err != nil {
		t.Fatal(err)
	}
	if u, _ := w.s.UserByID(ctx, id); u.TwoFactor {
		t.Fatal("two-factor is still on")
	}
	if w.count(`select count(*) from keel.two_factor`)+w.count(`select count(*) from keel.recovery_codes`) != 0 {
		t.Fatal("the secret or the recovery codes were kept")
	}
	if _, _, err := w.s.Authenticate(context.Background(), session); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the account's session survived: %v", err)
	}
	if w.mail.last(t, "twofactor-disabled").to != "p@example.com" {
		t.Fatal("the owner was not told")
	}
	if !strings.Contains(w.lastEvent("twofactor_disabled", id), `"by_admin": 1`) {
		t.Fatalf("event = %s", w.lastEvent("twofactor_disabled", id))
	}
	w.advance(time.Second)
	for _, code := range []string{w.codeAt(secret, 0), codes[0]} {
		if _, err := w.s.CompleteLogin(context.Background(), stale, code, meta); !errors.Is(err, ErrLoginExpired) {
			t.Fatalf("a pending login from before: %v", err)
		}
	}
	if res := w.login("p@example.com", meta); res.SessionToken == "" {
		t.Fatal("the account is still asked for a code")
	}
	if err := w.s.DisableTwoFactor(ctx, id); !errors.Is(err, ErrTwoFactorOff) {
		t.Fatalf("disabling twice: %v", err)
	}
	if err := w.s.DisableTwoFactor(ctx, adminID); !errors.Is(err, ErrOwnAccount) {
		t.Fatalf("an admin disabling their own two-factor this way: %v", err)
	}
}

func TestGrantAdminFromTheCommandLine(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if _, err := w.s.GrantAdmin(ctx, "p@example.com"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("an address without an account: %v", err)
	}
	if _, err := w.s.GrantAdmin(ctx, "not an address"); !errors.Is(err, ErrUserNotFound) {
		t.Fatalf("not an address: %v", err)
	}
	w.signUp("P@example.com")
	u, err := w.s.GrantAdmin(ctx, " p@EXAMPLE.com ")
	if err != nil || u.Role != RoleAdmin || u.Email != "P@example.com" {
		t.Fatalf("GrantAdmin = %+v, %v", u, err)
	}
	if detail := w.lastEvent("role_changed", u.ID); !strings.Contains(detail, `"by": "operator: command line"`) || !strings.Contains(detail, `"role": "admin"`) {
		t.Fatalf("event = %s", detail)
	}
	// Running it again changes nothing and writes nothing.
	if u, err := w.s.GrantAdmin(ctx, "p@example.com"); err != nil || u.Role != RoleAdmin {
		t.Fatalf("second GrantAdmin = %+v, %v", u, err)
	}
	if w.events("role_changed") != 1 {
		t.Fatalf("%d role_changed events", w.events("role_changed"))
	}
	if _, err := w.s.Login(ctx, "p@example.com", goodPassword, meta); err != nil {
		t.Fatal(err)
	}
}

func TestACommandLineOperatorCanRescueALockedOutAdmin(t *testing.T) {
	w := newWorld(t, withKey)
	w.signUp("boss@example.com")
	if _, err := w.s.GrantAdmin(context.Background(), "boss@example.com"); err != nil {
		t.Fatal(err)
	}
	w.enable(w.login("boss@example.com", meta).SessionToken)
	id := w.userID("boss@example.com")

	cli := AsOperator(context.Background(), " rescue-tool ")
	if err := w.s.DisableTwoFactor(cli, id); err != nil {
		t.Fatalf("an operator disabling two-factor: %v", err)
	}
	if detail := w.lastEvent("twofactor_disabled", id); !strings.Contains(detail, `"by": "operator: rescue-tool"`) {
		t.Fatalf("event = %s", detail)
	}
	if res := w.login("boss@example.com", meta); res.SessionToken == "" {
		t.Fatal("the admin is still locked out")
	}
	if err := w.s.Suspend(AsOperator(context.Background(), ""), id); err != nil {
		t.Fatal(err)
	}
	if detail := w.lastEvent("user_suspended", id); !strings.Contains(detail, `"by": "operator: operator"`) {
		t.Fatalf("event = %s", detail)
	}
}

// guarded is a small site with one page behind each guard.
func (w *world) guarded() http.Handler {
	mux := http.NewServeMux()
	ok := http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(rw, "inside") })
	mux.Handle("/two-factor-only", w.s.RequireLogin("/login")(w.s.RequireTwoFactor("/account/two-factor")(ok)))
	mux.Handle("/fresh-only", w.s.RequireLogin("/login")(w.s.RequireFresh(12*time.Hour, 30*time.Minute, "/account/confirm")(ok)))
	mux.Handle("/admin-only", w.s.RequireLogin("/login")(RequireRole(RoleAdmin)(ok)))
	mux.Handle("/no-acting", w.s.RequireLogin("/login")(RefuseActing(ok)))
	return web.ClientIP(w.s.LoadUser(mux))
}

// request sends one request with a session cookie.
func (w *world) request(h http.Handler, method, path, sessionToken string, headers ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	if sessionToken != "" {
		r.AddCookie(&http.Cookie{Name: w.s.SessionCookieName(), Value: sessionToken})
	}
	for i := 0; i+1 < len(headers); i += 2 {
		r.Header.Set(headers[i], headers[i+1])
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, r)
	return rec
}

func TestRequireTwoFactor(t *testing.T) {
	w := newWorld(t, withKey)
	h := w.guarded()
	w.signUp("plain@example.com")
	plain := w.login("plain@example.com", meta).SessionToken

	// No two-factor yet: go and set it up.
	rec := w.request(h, "GET", "/two-factor-only", plain)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/two-factor" {
		t.Fatalf("without two-factor: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("the answer may be cached")
	}
	rec = w.request(h, "GET", "/two-factor-only", plain, "HX-Request", "true")
	if rec.Code != http.StatusForbidden || rec.Header().Get("HX-Redirect") != "/account/two-factor" {
		t.Fatalf("htmx without two-factor: %d, HX-Redirect %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}
	// Nobody logged in: RequireLogin answers first.
	if rec := w.request(h, "GET", "/two-factor-only", ""); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login") {
		t.Fatalf("logged out: %d to %q", rec.Code, rec.Header().Get("Location"))
	}

	// A session that passed the second step gets in.
	_, session, _ := w.enable(plain)
	if rec := w.request(h, "GET", "/two-factor-only", session); rec.Code != http.StatusOK || rec.Body.String() != "inside" {
		t.Fatalf("with two-factor: %d %s", rec.Code, rec.Body.String())
	}

	// A session of that account that did not pass it cannot exist through
	// the flows. If one ever did, it is ended and sent to log in again.
	now := *w.clock
	forged, err := w.s.createSession(context.Background(), Session{UserID: 1, CreatedAt: now, AuthAt: now})
	if err != nil {
		t.Fatal(err)
	}
	rec = w.request(h, "GET", "/two-factor-only?page=2", forged)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/two-factor-only?page=2" {
		t.Fatalf("two-factor account, session without it: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := cookieNamed(rec, w.s.SessionCookieName()); c == nil || c.MaxAge >= 0 {
		t.Fatal("the session cookie was not cleared")
	}
	if _, _, err := w.s.Authenticate(context.Background(), forged); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the session was not ended: %v", err)
	}
	// Used without RequireLogin in front, nobody gets a plain 403.
	bare := w.s.LoadUser(w.s.RequireTwoFactor("/account/two-factor")(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("let through") })))
	if rec := w.request(bare, "GET", "/", ""); rec.Code != http.StatusForbidden {
		t.Fatalf("nobody, without RequireLogin: %d", rec.Code)
	}
}

func TestRequireFresh(t *testing.T) {
	w := newWorld(t)
	h := w.guarded()
	w.signUp("p@example.com")
	session := w.login("p@example.com", meta).SessionToken

	if rec := w.request(h, "GET", "/fresh-only", session); rec.Code != http.StatusOK {
		t.Fatalf("a fresh login: %d", rec.Code)
	}
	w.advance(30 * time.Minute)
	if rec := w.request(h, "GET", "/fresh-only", session); rec.Code != http.StatusOK {
		t.Fatalf("30 minutes after login: %d", rec.Code)
	}
	// Past the limit: confirm it is you, then come back.
	w.advance(time.Minute)
	rec := w.request(h, "GET", "/fresh-only?tab=users&q=a+b", session)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/confirm?next=%2Ffresh-only%3Ftab%3Dusers%26q%3Da%2Bb" {
		t.Fatalf("31 minutes after login: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A form post returns to the page the form was on, never to the post.
	rec = w.request(h, "POST", "/fresh-only", session, "Referer", "http://example.com/admin/users?page=3")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/confirm?next=%2Fadmin%2Fusers%3Fpage%3D3" {
		t.Fatalf("a post: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	// A Referer from another site is not followed.
	rec = w.request(h, "POST", "/fresh-only", session, "Referer", "https://evil.example/admin")
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/account/confirm" {
		t.Fatalf("a post with a foreign Referer: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	rec = w.request(h, "GET", "/fresh-only", session, "HX-Request", "true")
	if rec.Code != http.StatusForbidden || rec.Header().Get("HX-Redirect") != "/account/confirm?next=%2Ffresh-only" {
		t.Fatalf("htmx: %d, HX-Redirect %q", rec.Code, rec.Header().Get("HX-Redirect"))
	}

	fresh, err := w.s.ConfirmIdentity(context.Background(), session, goodPassword, meta)
	if err != nil {
		t.Fatal(err)
	}
	if rec := w.request(h, "GET", "/fresh-only", fresh); rec.Code != http.StatusOK {
		t.Fatalf("after confirming: %d", rec.Code)
	}

	// Confirming does not make a session younger: after twelve hours it is
	// over, and the browser is sent to log in again.
	w.advance(12 * time.Hour)
	again, err := w.s.ConfirmIdentity(context.Background(), fresh, goodPassword, meta)
	if err != nil {
		t.Fatal(err)
	}
	rec = w.request(h, "GET", "/fresh-only", again)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/fresh-only" {
		t.Fatalf("a session over twelve hours old: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
	if c := cookieNamed(rec, w.s.SessionCookieName()); c == nil || c.MaxAge >= 0 {
		t.Fatal("the session cookie was not cleared")
	}
	if _, _, err := w.s.Authenticate(context.Background(), again); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the old session was not ended: %v", err)
	}
	if rec := w.request(h, "GET", "/fresh-only", again); rec.Code != http.StatusSeeOther || !strings.HasPrefix(rec.Header().Get("Location"), "/login?next=") {
		t.Fatalf("after that: %d to %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestOperatorEventsDoNotNeedARequest(t *testing.T) {
	// The operator functions take everything from the context, so they work
	// on a second Service too, such as one built by a command-line tool.
	w := newWorld(t)
	w.signUp("p@example.com")
	tool := New(w.pool, w.redis, ratelimit.New(w.redis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{Password: fastParams})
	if err := tool.EndSessionsOf(AsOperator(context.Background(), "cli"), w.userID("p@example.com")); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(w.lastEvent("sessions_ended", 1), `"by": "operator: cli"`) {
		t.Fatalf("event = %s", w.lastEvent("sessions_ended", 1))
	}
}
