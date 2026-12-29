package auth

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/ratelimit"
)

// acting sets up an admin, a member, and the admin acting as the member.
func (w *world) acting() (adminID int64, adminToken string, memberID int64, actingToken string) {
	w.t.Helper()
	adminID, adminToken, _ = w.admin("admin@example.com")
	w.signUp("member@example.com")
	memberID = w.userID("member@example.com")
	token, err := w.s.StartActing(context.Background(), adminToken, memberID, "  support ticket 4521  ", Meta{IP: "192.0.2.10", UserAgent: "AdminBrowser/1.0"})
	if err != nil {
		w.t.Fatalf("StartActing: %v", err)
	}
	return adminID, adminToken, memberID, token
}

func TestActingStartsASeparateMarkedSession(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	adminID, adminToken, memberID, token := w.acting()

	if token == "" || token == adminToken {
		t.Fatal("acting did not get a session of its own")
	}
	sess, u, err := w.s.Authenticate(ctx, token)
	if err != nil {
		t.Fatal(err)
	}
	if u.ID != memberID || u.Email != "member@example.com" || sess.UserID != memberID {
		t.Fatalf("the acting session is for %+v", u)
	}
	if sess.ActingAdmin != adminID || sess.ActingReason != "support ticket 4521" || sess.TwoFactor {
		t.Fatalf("the acting session = %+v", sess)
	}
	if !sess.Expires.Equal(w.clock.Add(30*time.Minute)) || sess.IP != "192.0.2.10" || sess.UserAgent != "AdminBrowser/1.0" {
		t.Fatalf("the acting session = %+v", sess)
	}
	// The admin's own session carries on, unmarked.
	own, admin, err := w.s.Authenticate(ctx, adminToken)
	if err != nil || admin.ID != adminID || own.ActingAdmin != 0 || !own.Expires.IsZero() {
		t.Fatalf("the admin's own session = %+v, %v", own, err)
	}
	// Both accounts have the start on record, with the reason.
	if d := w.lastEvent("acting_started", adminID); !strings.Contains(d, `"target_user": 2`) || !strings.Contains(d, `"reason": "support ticket 4521"`) {
		t.Fatalf("the admin's event = %s", d)
	}
	if d := w.lastEvent("acting_started", memberID); !strings.Contains(d, `"by_admin": 1`) || !strings.Contains(d, `"reason": "support ticket 4521"`) {
		t.Fatalf("the member's event = %s", d)
	}
	// The member, and an admin, can see the session for what it is.
	list, err := w.s.SessionsOf(ctx, memberID)
	if err != nil || len(list) != 1 || list[0].ActingAdmin != adminID {
		t.Fatalf("SessionsOf = %+v, %v", list, err)
	}
	// The key in Redis does not outlive the 30 minutes.
	if ttl, _ := w.redis.TTL(ctx, w.s.sessionKey(sessionID(token))).Result(); ttl <= 0 || ttl > 30*time.Minute {
		t.Fatalf("the acting session lives %s in Redis", ttl)
	}
}

func TestActingIsRefusedWhereItMustBe(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	// The admin's session passed two-factor, as acting needs on a site that
	// has it.
	w.signUp("admin@example.com")
	if _, err := w.s.GrantAdmin(ctx, "admin@example.com"); err != nil {
		t.Fatal(err)
	}
	_, adminToken, _ := w.enable(w.login("admin@example.com", meta).SessionToken)
	secret, memberSession, _ := w.member("member@example.com")
	memberID := w.userID("member@example.com")
	token, err := w.s.StartActing(ctx, adminToken, memberID, "ticket 7", meta)
	if err != nil {
		t.Fatal(err)
	}
	// An email change the member started themselves, for the acting admin to
	// try to finish.
	if err := w.s.RequestEmailChange(ctx, memberSession, "new@example.com", meta); err != nil {
		t.Fatal(err)
	}
	link := w.mail.last(t, "confirm-email").token
	mails := len(w.mail.all())

	for name, call := range map[string]func() error{
		"ChangePassword":     func() error { _, err := w.s.ChangePassword(ctx, token, "a brand new password", meta); return err },
		"RequestEmailChange": func() error { return w.s.RequestEmailChange(ctx, token, "other@example.com", meta) },
		"ConfirmEmailChange": func() error { return w.s.ConfirmEmailChange(ctx, token, link, meta) },
		"DeleteAccount":      func() error { return w.s.DeleteAccount(ctx, token, meta) },
		"ConfirmIdentity":    func() error { _, err := w.s.ConfirmIdentity(ctx, token, goodPassword, meta); return err },
		"SetUpTwoFactor":     func() error { _, err := w.s.SetUpTwoFactor(ctx, token, meta); return err },
		"ConfirmTwoFactor":   func() error { _, _, err := w.s.ConfirmTwoFactor(ctx, token, w.codeAt(secret, 0), meta); return err },
		"TurnOffTwoFactor":   func() error { _, err := w.s.TurnOffTwoFactor(ctx, token, meta); return err },
		"NewRecoveryCodes":   func() error { _, err := w.s.NewRecoveryCodes(ctx, token, meta); return err },
	} {
		if err := call(); !errors.Is(err, ErrActing) {
			t.Errorf("%s while acting: %v", name, err)
		}
	}
	// Nothing happened to the account.
	u, err := w.s.UserByID(ctx, memberID)
	if err != nil || u.Email != "member@example.com" || !u.TwoFactor {
		t.Fatalf("the account was changed: %+v, %v", u, err)
	}
	if _, _, err := w.s.Authenticate(ctx, memberSession); err != nil {
		t.Fatalf("the member's own session was harmed: %v", err)
	}
	if len(w.mail.all()) != mails {
		t.Fatalf("an email was sent: %s", w.mail.kinds())
	}
	if _, err := w.s.Login(ctx, "member@example.com", goodPassword, Meta{IP: "198.51.100.1"}); err != nil {
		t.Fatalf("the password was changed: %v", err)
	}

	// The routes that are closed to an acting admin.
	h := w.guarded()
	for _, path := range []string{"/two-factor-only", "/fresh-only", "/admin-only", "/no-acting"} {
		if rec := w.request(h, "GET", path, token); rec.Code != http.StatusForbidden {
			t.Errorf("%s while acting: %d", path, rec.Code)
		}
	}
	// The member's own session is not caught by RefuseActing.
	if rec := w.request(h, "GET", "/no-acting", memberSession); rec.Code != http.StatusOK {
		t.Errorf("/no-acting for the member: %d", rec.Code)
	}
	// Even an admin account behind an acting session never passes for an
	// admin.
	guard := RequireRole(RoleAdmin)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("let through") }))
	r, _ := http.NewRequest("GET", "/", nil)
	rec := w.request(http.HandlerFunc(func(rw http.ResponseWriter, _ *http.Request) {
		guard.ServeHTTP(rw, r.WithContext(withUser(ctx, &Session{UserID: 5, ActingAdmin: 1}, &User{ID: 5, Role: RoleAdmin})))
	}), "GET", "/", "")
	if rec.Code != http.StatusForbidden {
		t.Errorf("an admin account on an acting session passed RequireRole: %d", rec.Code)
	}
	if !IsActing(w.as(token)) || IsActing(w.as(memberSession)) || IsActing(ctx) {
		t.Error("IsActing is wrong")
	}
}

func TestWhoMayActAsWhom(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	adminID, adminToken, memberID, token := w.acting()
	otherAdmin, _, _ := w.admin("second@example.com")
	memberSession := w.login("member@example.com", meta).SessionToken
	w.signUp("gone@example.com")
	goneID := w.userID("gone@example.com")
	if err := w.s.Suspend(w.as(adminToken), goneID); err != nil {
		t.Fatal(err)
	}

	for name, c := range map[string]struct {
		token  string
		target int64
		reason string
		want   error
	}{
		"another admin":          {adminToken, otherAdmin, "why", ErrActingAsAdmin},
		"themselves":             {adminToken, adminID, "why", ErrOwnAccount},
		"without a reason":       {adminToken, memberID, "  \t ", ErrReasonRequired},
		"an unknown account":     {adminToken, 9999, "why", ErrUserNotFound},
		"a suspended account":    {adminToken, goneID, "why", ErrSuspended},
		"by a member":            {memberSession, goneID, "why", ErrNotAdmin},
		"from an acting session": {token, goneID, "why", ErrNotAdmin},
		"logged out":             {"", memberID, "why", ErrNotAdmin},
	} {
		got, err := w.s.StartActing(ctx, c.token, c.target, c.reason, meta)
		if !errors.Is(err, c.want) || got != "" {
			t.Errorf("acting as %s: %v, want %v", name, err, c.want)
		}
	}
	// A reason is cut to a sane length, never refused for being long.
	long, err := w.s.StartActing(ctx, adminToken, memberID, strings.Repeat("r", 5000), meta)
	if err != nil {
		t.Fatal(err)
	}
	if sess, _, _ := w.s.Authenticate(ctx, long); len(sess.ActingReason) != 500 {
		t.Fatalf("the reason is %d characters", len(sess.ActingReason))
	}
}

func TestActingNeedsATwoFactorSessionWhereTwoFactorExists(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	_, adminToken, _ := w.admin("admin@example.com")
	w.signUp("member@example.com")
	memberID := w.userID("member@example.com")
	if _, err := w.s.StartActing(ctx, adminToken, memberID, "ticket", meta); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("an admin session without two-factor: %v", err)
	}
	_, fresh, _ := w.enable(adminToken)
	if _, err := w.s.StartActing(ctx, fresh, memberID, "ticket", meta); err != nil {
		t.Fatalf("an admin session with two-factor: %v", err)
	}
}

func TestActingEndsAfterThirtyMinutesOrWhenStopped(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	adminID, adminToken, memberID, token := w.acting()

	w.advance(30*time.Minute - time.Second)
	if _, _, err := w.s.Authenticate(ctx, token); err != nil {
		t.Fatalf("just inside 30 minutes: %v", err)
	}
	w.advance(time.Second)
	if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("after 30 minutes: %v", err)
	}
	if err := w.s.StopActing(ctx, token, meta); !errors.Is(err, ErrNoSession) {
		t.Fatalf("stopping a session that ran out: %v", err)
	}

	// Stopping early.
	second, err := w.s.StartActing(ctx, adminToken, memberID, "ticket 2", meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.StopActing(ctx, second, Meta{IP: "192.0.2.10"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, second); !errors.Is(err, ErrNoSession) {
		t.Fatalf("after StopActing: %v", err)
	}
	if d := w.lastEvent("acting_stopped", adminID); !strings.Contains(d, `"target_user": 2`) || !strings.Contains(d, `"reason": "ticket 2"`) {
		t.Fatalf("the admin's stop event = %s", d)
	}
	if d := w.lastEvent("acting_stopped", memberID); !strings.Contains(d, `"by_admin": 1`) {
		t.Fatalf("the member's stop event = %s", d)
	}
	if w.events("acting_started") != 4 || w.events("acting_stopped") != 2 {
		t.Fatalf("events: %d started, %d stopped", w.events("acting_started"), w.events("acting_stopped"))
	}
	// StopActing only ends acting sessions.
	if err := w.s.StopActing(ctx, adminToken, meta); !errors.Is(err, ErrNoSession) {
		t.Fatalf("StopActing on the admin's own session: %v", err)
	}
	if _, _, err := w.s.Authenticate(ctx, adminToken); err != nil {
		t.Fatalf("StopActing ended the admin's own session: %v", err)
	}
	// Logging out of an acting session is recorded as stopping it.
	third, err := w.s.StartActing(ctx, adminToken, memberID, "ticket 3", meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.Logout(ctx, third, meta); err != nil {
		t.Fatal(err)
	}
	if w.events("acting_stopped") != 4 || w.events("logout") != 0 {
		t.Fatalf("after logging out of an acting session: %d stopped, %d logout", w.events("acting_stopped"), w.events("logout"))
	}
}

func TestActingStopsWhenTheAdminOrTheTargetChanges(t *testing.T) {
	for name, change := range map[string]func(w *world, boss context.Context, adminID, memberID int64) error{
		"the admin is suspended":    func(w *world, boss context.Context, a, m int64) error { return w.s.Suspend(boss, a) },
		"the admin loses the role":  func(w *world, boss context.Context, a, m int64) error { return w.s.SetRole(boss, a, RoleUser) },
		"the admin is deleted":      func(w *world, boss context.Context, a, m int64) error { return w.s.DeleteUser(boss, a) },
		"the target becomes admin":  func(w *world, boss context.Context, a, m int64) error { return w.s.SetRole(boss, m, RoleAdmin) },
		"the target is suspended":   func(w *world, boss context.Context, a, m int64) error { return w.s.Suspend(boss, m) },
		"the target's sessions end": func(w *world, boss context.Context, a, m int64) error { return w.s.EndSessionsOf(boss, m) },
		"the target changes password": func(w *world, boss context.Context, a, m int64) error {
			w.advance(time.Second)
			_, err := w.s.ChangePassword(context.Background(), w.login("member@example.com", meta).SessionToken, "a brand new password", meta)
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			adminID, _, memberID, token := w.acting()
			_, _, boss := w.admin("boss@example.com")
			if _, _, err := w.s.Authenticate(context.Background(), token); err != nil {
				t.Fatal(err)
			}
			if err := change(w, boss, adminID, memberID); err != nil {
				t.Fatal(err)
			}
			if _, _, err := w.s.Authenticate(context.Background(), token); !errors.Is(err, ErrNoSession) {
				t.Fatalf("the acting session still works: %v", err)
			}
		})
	}
}

func TestActingCanBeSwitchedOff(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	_, adminToken, memberID, token := w.acting()
	// The same site, restarted with acting switched off.
	off := New(w.pool, w.redis, ratelimit.New(w.redis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Password: fastParams, NoActing: true, Now: func() time.Time { return *w.clock }})
	if _, err := off.StartActing(ctx, adminToken, memberID, "ticket", meta); !errors.Is(err, ErrActingOff) {
		t.Fatalf("StartActing when switched off: %v", err)
	}
	if _, _, err := off.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("an acting session from before the switch still works: %v", err)
	}
	if _, _, err := off.Authenticate(ctx, adminToken); err != nil {
		t.Fatalf("ordinary sessions were harmed: %v", err)
	}
}

func TestAMalformedActingSessionIsNeverAnOrdinaryOne(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	_, _, memberID, token := w.acting()
	// If the record lost the time it ends, it must not turn into a session
	// without an end.
	key := w.s.sessionKey(sessionID(token))
	if err := w.redis.HDel(ctx, key, "exp").Err(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
		t.Fatalf("an acting session without an end: %v", err)
	}
	if list, err := w.s.SessionsOf(ctx, memberID); err != nil || len(list) != 0 {
		t.Fatalf("SessionsOf = %+v, %v", list, err)
	}
}
