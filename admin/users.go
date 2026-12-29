package admin

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/ui"
)

// addUsers adds the accounts section.
func (a *Admin) addUsers() { a.Add(a.users()) }

// users is the accounts section: search and filter everyone with an
// account, and on an account's page change its role, suspend it, end its
// sessions, send it a password reset, turn off its two-factor login, delete
// it, or use the site as that account for support.
//
// Every change goes through auth's operator functions, which refuse anyone
// who is not an admin, write a security event on the account naming the
// admin, and will not let an admin demote, suspend or delete themselves.
func (a *Admin) users() Resource {
	t := Table{
		From: "keel.users u left join keel.two_factor tf on tf.user_id = u.id and tf.confirmed_at is not null",
		ID:   "u.id",
		Columns: map[string]string{
			"email": "u.email", "role": "u.role",
			"state":     "case when u.suspended_at is null then 'active' else 'suspended' end",
			"twofactor": "case when tf.user_id is null then 'off' else 'on' end",
			"created":   TimeExpr("u.created_at"), "seen": TimeExpr("u.last_login_at"),
			"login": "case when u.password_hash is not null and u.google_sub is not null then 'password and Google' when u.google_sub is not null then 'Google' else 'password' end",
		},
		Search:  []string{"u.email"},
		Filters: map[string]string{"role": "u.role"},
		Conditions: map[string]map[string]string{
			"state":     {"active": "u.suspended_at is null", "suspended": "u.suspended_at is not null"},
			"twofactor": {"on": "tf.user_id is not null", "off": "tf.user_id is null"},
		},
		Sorts: map[string]string{"created": "u.created_at", "seen": "u.last_login_at", "email": "u.email_normalized"},
	}
	onOff := map[string]ui.BadgeKind{"on": ui.BadgeSuccess, "off": ui.BadgeNeutral}
	columns := []Column{
		{Key: "email", Label: "Email", Sort: true},
		{Key: "role", Label: "Role", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"admin": ui.BadgeNotice}},
		{Key: "state", Label: "State", Kind: CellBadge, Badges: map[string]ui.BadgeKind{"active": ui.BadgeSuccess, "suspended": ui.BadgeDanger}},
		{Key: "twofactor", Label: "Two-factor", Kind: CellBadge, Badges: onOff},
		{Key: "login", Label: "Logs in with"},
		{Key: "created", Label: "Joined", Kind: CellTime, Sort: true},
		{Key: "seen", Label: "Last login", Kind: CellTime, Sort: true},
	}
	load := SQLRecord(a.c.Pool, t, "email", columns[1:]...)
	accounts := a.c.Auth

	// one runs an operator function on a single account. These actions are
	// offered on an account's own page, never in bulk.
	one := func(fn func(ctx context.Context, id int64) error, done string) func(context.Context, *http.Request, []string, string) (string, error) {
		return func(ctx context.Context, _ *http.Request, ids []string, _ string) (string, error) {
			id, err := strconv.ParseInt(ids[0], 10, 64)
			if err != nil {
				return "", ErrNotFound
			}
			return done, userError(fn(ctx, id))
		}
	}
	role := func(r auth.Role) func(context.Context, int64) error {
		return func(ctx context.Context, id int64) error { return accounts.SetRole(ctx, id, r) }
	}

	actions := []Action{
		{Key: "send-reset", Label: "Send a password reset", Run: one(accounts.SendPasswordReset, "A password reset link was emailed to the account."),
			Confirm: "Email this account a link to choose a new password?"},
		{Key: "end-sessions", Label: "Log out everywhere", Run: one(accounts.EndSessionsOf, "The account was logged out everywhere."),
			Confirm: "End every session of this account?"},
		{Key: "suspend", Label: "Suspend", Danger: true, Run: one(accounts.Suspend, "The account is suspended and logged out."),
			Confirm: "Suspend this account? It is logged out at once and cannot log in until it is unsuspended."},
		{Key: "unsuspend", Label: "Unsuspend", Run: one(accounts.Unsuspend, "The account can log in again.")},
		{Key: "make-admin", Label: "Make an admin", Danger: true, Run: one(role(auth.RoleAdmin), "The account is now an admin."),
			Confirm: "Give this account the admin role? It will be able to do everything in this panel."},
		{Key: "make-member", Label: "Remove the admin role", Run: one(role(auth.RoleUser), "The account is no longer an admin."),
			Confirm: "Take the admin role away from this account?"},
		{Key: "two-factor-off", Label: "Turn off two-factor login", Danger: true, Run: one(accounts.DisableTwoFactor, "Two-factor login is off for the account."),
			Confirm: "Turn off two-factor login for this account? Do this only for someone who has lost both their phone and their recovery codes, after checking it really is them."},
		{Key: "delete", Label: "Delete the account", Danger: true, Run: one(accounts.DeleteUser, "The account was deleted."), Then: a.href("users"),
			Confirm: "Delete this account and everything it owns? This cannot be undone."},
	}
	actions = append(actions, Action{
		Key: "act-as", Label: "Use the site as this account", Input: "Reason (kept in the security log of both accounts)",
		Run: a.actAs, Then: "/",
	})

	return Resource{
		Slug: "users", Title: "Users", Group: GroupPeople,
		Intro:      "Everyone with an account.",
		Searchable: true,
		Columns:    columns,
		Filters: []Filter{
			{Key: "role", Label: "Role", Options: []ui.Option{{Value: "user", Label: "Member"}, {Value: "admin", Label: "Admin"}}},
			{Key: "state", Label: "State", Options: []ui.Option{{Value: "active", Label: "Active"}, {Value: "suspended", Label: "Suspended"}}},
			{Key: "twofactor", Label: "Two-factor", Options: []ui.Option{{Value: "on", Label: "On"}, {Value: "off", Label: "Off"}}},
		},
		DefaultSort: ui.Sort{Key: "created", Desc: true},
		List:        SQL(a.c.Pool, t),
		Get: func(ctx context.Context, id string) (Record, error) {
			rec, err := load(ctx, id)
			if err != nil {
				return rec, err
			}
			n, _ := strconv.ParseInt(id, 10, 64)
			// Only what applies to this account is offered.
			without := map[string]bool{
				"suspend": rec.Values["state"] == "suspended", "unsuspend": rec.Values["state"] == "active",
				"make-admin": rec.Values["role"] == "admin", "make-member": rec.Values["role"] != "admin",
				"two-factor-off": rec.Values["twofactor"] == "off",
				"act-as":         rec.Values["role"] == "admin" || rec.Values["state"] == "suspended",
				"send-reset":     rec.Values["state"] == "suspended",
			}
			if me := Actor(ctx); me != nil && me.ID == n {
				// Nobody removes their own access by a slip of the hand.
				for _, key := range []string{"suspend", "make-member", "delete", "two-factor-off", "act-as"} {
					without[key] = true
				}
			}
			for key, skip := range without {
				if skip {
					rec.Without = append(rec.Without, key)
				}
			}
			sessions, err := accounts.SessionsOf(ctx, n)
			if err != nil && !errors.Is(err, auth.ErrUserNotFound) {
				return rec, err
			}
			rec.Panels = append(rec.Panels, sessionsPanel(sessionRows(sessions)))
			return rec, nil
		},
		Actions: actions,
		Empty:   "Nobody has signed up yet.",
	}
}

// userError turns auth's refusals into words for the admin.
func userError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, auth.ErrUserNotFound):
		return ErrNotFound
	case errors.Is(err, auth.ErrOwnAccount):
		return Say("you cannot do that to your own account. Ask another admin.")
	case errors.Is(err, auth.ErrSuspended):
		return Say("the account is suspended.")
	case errors.Is(err, auth.ErrNotAdmin):
		return Say("only an admin can do that.")
	case errors.Is(err, auth.ErrActingAsAdmin):
		return Say("you cannot use the site as another admin.")
	case errors.Is(err, auth.ErrActingOff):
		return Say("using the site as another account is switched off on this site.")
	case errors.Is(err, auth.ErrTwoFactorRequired):
		return Say("log in with two-factor first.")
	case errors.Is(err, auth.ErrReasonRequired):
		return Say("a reason is needed.")
	case errors.Is(err, auth.ErrTwoFactorOff):
		return Say("the account does not have two-factor login.")
	}
	return err
}

// sessionRow is one session on an account's page.
type sessionRow struct {
	Started, LastSeen, Address, Browser string
	Support                             bool
}

// sessionRows turns sessions into what the page shows.
func sessionRows(sessions []auth.Session) []sessionRow {
	out := make([]sessionRow, len(sessions))
	for i, s := range sessions {
		out[i] = sessionRow{
			Started: s.CreatedAt.UTC().Format(time.RFC3339), LastSeen: s.LastSeen.UTC().Format(time.RFC3339),
			Address: s.IP, Browser: s.UserAgent, Support: s.ActingAdmin != 0,
		}
	}
	return out
}
