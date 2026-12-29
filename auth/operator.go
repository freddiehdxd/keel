package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The functions in this file are for an admin panel and for command-line
// tools: they look after other people's accounts. They hold no HTML and
// check no forms.
//
// The ones that change something need to know who is behind the change, and
// take it from the context: either the logged-in admin that LoadUser put
// there (pass the request's context), or a name given with AsOperator by a
// command-line tool. Without one they return ErrNotAdmin and change nothing.
// An admin who is acting as another account does not count. Each change is
// written to the security event log of the account it was made to, naming
// who made it.

// operatorKey is the context key for AsOperator.
type operatorKey struct{}

// AsOperator returns a context that lets the operator functions (SetRole,
// Suspend, DeleteUser and the rest) be called from a command-line tool,
// where there is no logged-in admin. name says who or what is acting, for
// the security event log, for example "cli". Never use it in code that
// serves requests: there the admin comes from the session.
func AsOperator(ctx context.Context, name string) context.Context {
	name = strings.TrimSpace(cleanText(name, 100))
	if name == "" {
		name = "operator"
	}
	return context.WithValue(ctx, operatorKey{}, name)
}

// actor is who is behind an operator function.
type actor struct {
	// adminID is the admin's account, or 0 for a command-line operator.
	adminID int64
	// name is the operator's name when adminID is 0.
	name string
	// meta is what is known about the admin's session, for the event log.
	meta Meta
}

// detail returns the event detail naming the actor, with extra added.
func (a actor) detail(extra map[string]any) map[string]any {
	d := map[string]any{}
	for k, v := range extra {
		d[k] = v
	}
	if a.adminID != 0 {
		d["by_admin"] = a.adminID
	} else {
		d["by"] = "operator: " + a.name
	}
	return d
}

// actorFrom finds who is behind an operator function, or returns
// ErrNotAdmin.
func actorFrom(ctx context.Context) (actor, error) {
	if name, ok := ctx.Value(operatorKey{}).(string); ok && name != "" {
		return actor{name: name}, nil
	}
	u := CurrentUser(ctx)
	if u == nil || u.Role != RoleAdmin || u.Suspended || IsActing(ctx) {
		return actor{}, ErrNotAdmin
	}
	a := actor{adminID: u.ID}
	if sess := CurrentSession(ctx); sess != nil {
		a.meta = Meta{IP: sess.IP, UserAgent: sess.UserAgent}
	}
	return a, nil
}

// target loads the account an operator function is about. With notSelf it
// refuses the admin's own account.
func (s *Service) target(ctx context.Context, a actor, userID int64, notSelf bool) (*userRow, error) {
	u, err := userByID(ctx, s.pool, userID)
	if err != nil {
		return nil, ErrUnavailable
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	if notSelf && a.adminID == u.id {
		return nil, ErrOwnAccount
	}
	return u, nil
}

// UserByID returns the account with this ID, or ErrUserNotFound.
func (s *Service) UserByID(ctx context.Context, id int64) (*User, error) {
	u, err := userByID(ctx, s.pool, id)
	if err != nil {
		return nil, ErrUnavailable
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	return u.public(), nil
}

// UserByEmail returns the account with this email address, compared the way
// logins compare it, or ErrUserNotFound. It is for operators: never show its
// answer to a visitor, who must not learn which addresses have accounts.
func (s *Service) UserByEmail(ctx context.Context, email string) (*User, error) {
	norm, err := NormalizeEmail(email)
	if err != nil {
		return nil, ErrUserNotFound
	}
	u, err := userByEmail(ctx, s.pool, norm)
	if err != nil {
		return nil, ErrUnavailable
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	return u.public(), nil
}

// SetRole changes an account's role. The change applies to the account's
// sessions at once. An admin cannot change their own role (ErrOwnAccount),
// so the last admin cannot remove themselves by mistake.
func (s *Service) SetRole(ctx context.Context, userID int64, role Role) error {
	if role != RoleUser && role != RoleAdmin {
		return errors.New("auth: unknown role")
	}
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, true)
	if err != nil {
		return err
	}
	if u.role == role {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `update keel.users set role = $2, updated_at = $3 where id = $1`, u.id, string(role), s.now()); err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "role_changed", a.meta, a.detail(map[string]any{"role": string(role), "was": string(u.role)}))
	return nil
}

// GrantAdmin makes the account with this email address an admin. It is for
// a command-line "make the first admin" command, run by someone with access
// to the server: unlike SetRole it needs no admin behind it, so it must
// never be reachable from a request. The person signs up first; then the
// command is run. It returns ErrUserNotFound when the address has no
// account.
func (s *Service) GrantAdmin(ctx context.Context, email string) (*User, error) {
	norm, err := NormalizeEmail(email)
	if err != nil {
		return nil, ErrUserNotFound
	}
	u, err := userByEmail(ctx, s.pool, norm)
	if err != nil {
		return nil, ErrUnavailable
	}
	if u == nil {
		return nil, ErrUserNotFound
	}
	if u.role != RoleAdmin {
		a, err := actorFrom(ctx)
		if err != nil {
			a = actor{name: "command line"}
		}
		if _, err := s.pool.Exec(ctx, `update keel.users set role = $2, updated_at = $3 where id = $1`, u.id, string(RoleAdmin), s.now()); err != nil {
			return nil, ErrUnavailable
		}
		s.event(ctx, s.pool, &u.id, "role_changed", a.meta, a.detail(map[string]any{"role": string(RoleAdmin), "was": string(u.role)}))
		u.role = RoleAdmin
	}
	return u.public(), nil
}

// Suspend stops an account from logging in and ends all its sessions. A
// suspended account keeps its data. An admin cannot suspend their own
// account (ErrOwnAccount).
func (s *Service) Suspend(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, true)
	if err != nil {
		return err
	}
	// Sessions from before this moment stay dead after the suspension is
	// lifted, even ones the session store fails to delete now.
	now := s.now()
	if _, err := s.pool.Exec(ctx, `update keel.users set suspended_at = coalesce(suspended_at, $2), sessions_valid_after = $2, updated_at = $2 where id = $1`, u.id, now); err != nil {
		return ErrUnavailable
	}
	if !u.suspended {
		s.event(ctx, s.pool, &u.id, "user_suspended", a.meta, a.detail(nil))
	}
	return s.endSessions(ctx, u.id, "")
}

// Unsuspend lets a suspended account log in again.
func (s *Service) Unsuspend(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, false)
	if err != nil {
		return err
	}
	if !u.suspended {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `update keel.users set suspended_at = null, updated_at = $2 where id = $1`, u.id, s.now()); err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "user_unsuspended", a.meta, a.detail(nil))
	return nil
}

// DeleteUser deletes an account at once and ends its sessions, exactly as
// DeleteAccount does for the account's owner: the functions registered with
// OnDelete run first, in the same transaction, and if one fails nothing is
// deleted. An admin cannot delete their own account this way
// (ErrOwnAccount); the account page does that.
func (s *Service) DeleteUser(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, true)
	if err != nil {
		return err
	}
	return s.deleteUser(ctx, u.id, a.meta, a.detail(map[string]any{"deleted_user": u.id}))
}

// deleteUser removes an account and everything the site's hooks remove with
// it, then ends its sessions.
func (s *Service) deleteUser(ctx context.Context, userID int64, m Meta, detail map[string]any) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		for _, fn := range s.onDelete {
			if err := fn(ctx, tx, userID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `delete from keel.users where id = $1`, userID); err != nil {
			return err
		}
		s.event(ctx, tx, nil, "account_deleted", m, detail)
		return nil
	})
	if err != nil {
		// A site's hook refused, or the database failed. Either way the
		// account is intact; say so without the hook's own wording.
		return ErrUnavailable
	}
	// With the user row gone no session can authenticate, even if this
	// cleanup of the session store fails.
	return s.endSessions(ctx, userID, "")
}

// SendPasswordReset emails an account the normal password reset link, as if
// its owner had asked for one. The link works once, for an hour. It returns
// ErrSuspended for a suspended account, which cannot reset its password.
func (s *Service) SendPasswordReset(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, false)
	if err != nil {
		return err
	}
	if u.suspended {
		return ErrSuspended
	}
	token, err := s.newToken(ctx, s.pool, purposeReset, &u.id, "", "", shortLinkLife)
	if err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "password_reset_requested", a.meta, a.detail(map[string]any{"sent": true}))
	s.notify.PasswordReset(ctx, u.email, token)
	return nil
}

// SessionsOf lists an account's active sessions, most recently used first,
// including any session an admin is using to act as the account.
func (s *Service) SessionsOf(ctx context.Context, userID int64) ([]Session, error) {
	return s.sessionsOf(ctx, userID, "")
}

// EndSessionsOf ends every session of an account: it is logged out
// everywhere. Sessions the session store fails to delete are dead all the
// same. Used on the admin's own account it logs the admin out too.
func (s *Service) EndSessionsOf(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, false)
	if err != nil {
		return err
	}
	now := s.now()
	if _, err := s.pool.Exec(ctx, `update keel.users set sessions_valid_after = $2, updated_at = $2 where id = $1`, u.id, now); err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "sessions_ended", a.meta, a.detail(nil))
	return s.endSessions(ctx, u.id, "")
}

// DisableTwoFactor switches two-factor login off for an account whose owner
// is locked out: the phone is gone and so are the recovery codes. Make sure
// the person asking is the owner before using it, because afterwards the
// password alone opens the account. The account's sessions end and its
// owner is told by email. An admin cannot use it on their own account
// (ErrOwnAccount); a locked-out admin needs another admin, or a
// command-line tool with AsOperator. It returns ErrTwoFactorOff when the
// account does not have two-factor.
func (s *Service) DisableTwoFactor(ctx context.Context, userID int64) error {
	a, err := actorFrom(ctx)
	if err != nil {
		return err
	}
	u, err := s.target(ctx, a, userID, true)
	if err != nil {
		return err
	}
	if !u.twoFactor {
		return ErrTwoFactorOff
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.removeTwoFactor(ctx, tx, u.id); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "twofactor_disabled", a.meta, a.detail(nil))
		return nil
	})
	if err != nil {
		return ErrUnavailable
	}
	s.notify.TwoFactorDisabled(ctx, u.email)
	if err := s.endSessions(ctx, u.id, ""); err != nil {
		return err
	}
	return s.clearTwoFactorLimits(ctx, u.id)
}
