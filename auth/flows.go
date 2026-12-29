package auth

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/ratelimit"
)

// Limits used by the flows. Counters live in Redis under these names.
const (
	// limitLogin is the backoff for repeated attempts from one client on one
	// address.
	limitLogin = "login"
	// limitLoginAddress counts failures on one address from anywhere.
	limitLoginAddress = "login-addr"
	// limitSignUpMail, limitResetMail and limitEmailChangeMail cap how many
	// emails a flow sends to one address or for one account.
	limitSignUpMail      = "signup-mail"
	limitResetMail       = "reset-mail"
	limitEmailChangeMail = "email-change-mail"
)

// loginBackoff slows guessing from one client: the fifth attempt in a row
// starts a 30-second wait, and each attempt allowed after a wait doubles the
// next one, up to 15 minutes. A success clears it; a day without attempts
// starts the count over.
var loginBackoff = ratelimit.Backoff{Free: 5, Base: 30 * time.Second, Max: 15 * time.Minute, Forget: 24 * time.Hour}

const (
	// addressFailureLimit is how many failed logins one address may collect
	// in an hour, from all clients together, before logins from browsers the
	// account has never used are refused.
	addressFailureLimit = 20
	// mailsPerHour is how many emails one flow sends to one address an hour.
	mailsPerHour = 3
)

// unavailable maps infrastructure errors to ErrUnavailable and leaves the
// flows' own errors alone.
func unavailable(err error) error {
	if err == nil {
		return nil
	}
	var tooMany *TooManyAttemptsError
	switch {
	case errors.As(err, &tooMany),
		errors.Is(err, ErrInvalidCredentials), errors.Is(err, ErrInvalidToken), errors.Is(err, ErrWeakPassword),
		errors.Is(err, ErrInvalidEmail), errors.Is(err, ErrRecentAuthRequired), errors.Is(err, ErrSuspended),
		errors.Is(err, ErrNoSession), errors.Is(err, ErrGoogleConflict), errors.Is(err, ErrGoogleUnverified),
		errors.Is(err, ErrInvalidCode), errors.Is(err, ErrLoginExpired), errors.Is(err, ErrTwoFactorUnavailable),
		errors.Is(err, ErrTwoFactorOn), errors.Is(err, ErrTwoFactorOff), errors.Is(err, ErrActing),
		errors.Is(err, ErrActingOff), errors.Is(err, ErrNotAdmin), errors.Is(err, ErrUserNotFound),
		errors.Is(err, ErrOwnAccount), errors.Is(err, ErrReasonRequired):
		return err
	}
	return ErrUnavailable
}

// mailAllowed reports whether a flow may send another email for key this
// hour. Over the limit the flows carry on and answer exactly as before, but
// send nothing, so nobody can use them to flood an inbox.
func (s *Service) mailAllowed(ctx context.Context, limit, key string) (bool, error) {
	res, err := s.limits.Allow(ctx, limit, key, mailsPerHour, time.Hour)
	if err != nil {
		return false, ErrUnavailable
	}
	return res.Allowed, nil
}

// SignUp starts a registration for an email address. It returns nil whether
// or not the address already has an account, so the caller always shows
// "check your email":
//
//   - A new address gets a link. The account is created, and its password
//     chosen, on the page that link opens. Nothing but the address is kept
//     until then, so whoever starts a sign-up for someone else's address
//     gains nothing: only the owner of the mailbox can open the link, and
//     whoever opens it sets the password.
//   - An address that already has an account gets an email saying so.
//
// It returns ErrInvalidEmail for text that is not an address, which does not
// depend on whether an account exists.
func (s *Service) SignUp(ctx context.Context, email string, m Meta) error {
	typed := strings.TrimSpace(email)
	norm, err := NormalizeEmail(email)
	if err != nil {
		return err
	}
	allowed, err := s.mailAllowed(ctx, limitSignUpMail, norm)
	if err != nil {
		return err
	}
	existing, err := userByEmail(ctx, s.pool, norm)
	if err != nil {
		return ErrUnavailable
	}
	if existing != nil {
		s.event(ctx, s.pool, &existing.id, "signup_requested", m, map[string]any{"existing": true})
		if allowed {
			s.notify.AccountExists(ctx, existing.email)
		}
		return nil
	}
	s.event(ctx, s.pool, nil, "signup_requested", m, nil)
	if !allowed {
		return nil
	}
	token, err := s.newToken(ctx, s.pool, purposeSignUp, nil, typed, norm, signUpLinkLife)
	if err != nil {
		return ErrUnavailable
	}
	s.notify.VerifySignUp(ctx, typed, token)
	return nil
}

// SignUpEmail returns the address a sign-up link is for, so the page that
// asks for a password can show it. It returns ErrInvalidToken if the link is
// wrong, expired or used.
func (s *Service) SignUpEmail(ctx context.Context, token string) (string, error) {
	if !validToken(token) {
		return "", ErrInvalidToken
	}
	var email string
	err := s.pool.QueryRow(ctx, `
		select coalesce(email, '') from keel.auth_tokens
		where token_hash = $1 and purpose = $2 and used_at is null and expires_at > $3`,
		tokenHash(token), purposeSignUp, s.now()).Scan(&email)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrInvalidToken
	}
	if err != nil {
		return "", ErrUnavailable
	}
	return email, nil
}

// VerifySignUp completes a registration with the token from the emailed link
// and the password chosen on the page it opened: it creates the account. The
// link works once. It returns ErrInvalidToken if the link is wrong, expired
// or used, or if the address got an account in the meantime, and an error
// wrapping ErrWeakPassword for a password that cannot be used, in which case
// the link stays valid. The person then logs in; this does not log them in.
func (s *Service) VerifySignUp(ctx context.Context, token, password string, m Meta) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Lock the link first, so the password is judged before the link is
		// spent and two requests cannot both use it.
		t, err := s.peekToken(ctx, tx, purposeSignUp, token)
		if err != nil {
			return err
		}
		if err := CheckPassword(password, t.norm); err != nil {
			return err
		}
		hash, err := s.hasher.hash(ctx, password)
		if err != nil {
			return err
		}
		if _, err := s.useToken(ctx, tx, purposeSignUp, token); err != nil {
			return err
		}
		var id int64
		err = tx.QueryRow(ctx, `
			insert into keel.users (email, email_normalized, password_hash, created_at, updated_at)
			values ($1, $2, $3, $4, $4)
			on conflict (email_normalized) do nothing
			returning id`, t.email, t.norm, hash, s.now()).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			// The address was registered through another link meanwhile.
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		// Other pending links for the address are useless now.
		if _, err := tx.Exec(ctx, `update keel.auth_tokens set used_at = $2 where purpose = $3 and email_normalized = $1 and used_at is null`, t.norm, s.now(), purposeSignUp); err != nil {
			return err
		}
		s.event(ctx, tx, &id, "signup_verified", m, nil)
		return nil
	})
	return unavailable(err)
}

// LoginResult is what a successful login returns.
//
// For an account with two-factor login, the password or Google step returns
// only PendingToken: nobody is logged in yet and no session exists. The
// caller keeps the token in the pending-login cookie (SetPendingLogin),
// asks for the code, and passes both to CompleteLogin, which returns the
// session.
type LoginResult struct {
	// SessionToken is the value for the session cookie. It is "" when
	// PendingToken is set.
	SessionToken string
	// DeviceToken is the value for the device cookie, set when this browser
	// was not known for the account. It is "" when the browser already has
	// one, in which case the cookie is left alone.
	DeviceToken string
	// User is the account that logged in. It is nil when PendingToken is
	// set.
	User *User
	// PendingToken is set when the account uses two-factor login and the
	// second step is still owed. It is not a session and opens nothing; it
	// is good for five minutes and for CompleteLogin only.
	PendingToken string
}

// Login checks an address and password and starts a session.
//
// A wrong address and a wrong password both return exactly
// ErrInvalidCredentials, and an address with no account costs one password
// hash like any other. Attempts are limited in two ways, both applied
// identically whether or not the address has an account, and both counted
// before the password is looked at, so a burst of simultaneous guesses
// cannot get ahead of the count:
//
//   - per address and client (one IPv4 address or one IPv6 /64): the fifth
//     attempt in a row starts a wait that doubles each time, up to fifteen
//     minutes, and attempts during a wait are refused outright. A success
//     clears it.
//   - per address from anywhere: after 20 failures in an hour, logins are
//     refused unless the browser carries a device cookie of that account,
//     so a guessing attack spread over many machines cannot lock the owner
//     out of a browser they have used before.
//
// Both return *TooManyAttemptsError. A correct password on a suspended
// account returns ErrSuspended.
//
// For an account with two-factor login a correct password does not log in:
// the result carries only PendingToken (see LoginResult). Nothing about the
// answer or its timing differs for such an account until the password is
// right.
func (s *Service) Login(ctx context.Context, email, password string, m Meta) (LoginResult, error) {
	norm, emailErr := NormalizeEmail(email)
	if emailErr != nil {
		// Not an address at all: go through the same motions under whatever
		// was typed, so the answer and the time taken stay the same.
		norm = strings.ToLower(strings.TrimSpace(email))
	}
	pair := norm + "\x00" + ratelimit.IPKey(m.IP)

	// Count this attempt for the client before doing any work.
	wait, err := s.limits.Attempt(ctx, limitLogin, pair, loginBackoff)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if wait > 0 {
		return LoginResult{}, &TooManyAttemptsError{RetryAfter: wait}
	}

	var u *userRow
	if emailErr == nil {
		if u, err = userByEmail(ctx, s.pool, norm); err != nil {
			return LoginResult{}, ErrUnavailable
		}
	}
	known := false
	if u != nil {
		if known, err = s.deviceKnown(ctx, u.id, m.Device); err != nil {
			return LoginResult{}, ErrUnavailable
		}
	}
	// Take one of the address's hourly failures now and give it back on
	// success. A browser the account has used before is not held to it.
	res, err := s.limits.Allow(ctx, limitLoginAddress, norm, addressFailureLimit, time.Hour)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if !known && !res.Allowed {
		return LoginResult{}, &TooManyAttemptsError{RetryAfter: res.RetryAfter}
	}

	stored := s.dummyHash
	if u != nil && u.passwordHash != "" {
		stored = u.passwordHash
	}
	ok, rehash, err := s.verifyLoginPassword(ctx, stored, password)
	if err != nil && ctx.Err() != nil {
		return LoginResult{}, ErrUnavailable
	}
	if err != nil || !ok || u == nil || u.passwordHash == "" {
		var uid *int64
		if u != nil {
			uid = &u.id
		}
		s.event(ctx, s.pool, uid, "login_failed", m, nil)
		return LoginResult{}, ErrInvalidCredentials
	}
	// The password was right: this attempt is not a failure.
	if err := s.limits.Refund(ctx, limitLoginAddress, norm); err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if u.suspended {
		s.event(ctx, s.pool, &u.id, "login_refused_suspended", m, nil)
		return LoginResult{}, ErrSuspended
	}

	if rehash {
		// Do not overwrite a concurrent password reset or issue a session
		// from a credential that has since been replaced.
		fresh, err := s.hasher.hash(ctx, password)
		if err != nil {
			return LoginResult{}, ErrUnavailable
		}
		result, err := s.pool.Exec(ctx, `update keel.users set password_hash = $2, updated_at = $3
                where id = $1 and password_hash = $4 and suspended_at is null`, u.id, fresh, s.now(), stored)
		if err != nil {
			return LoginResult{}, ErrUnavailable
		}
		if result.RowsAffected() != 1 {
			return LoginResult{}, ErrInvalidCredentials
		}
	}
	if u.twoFactor {
		// The password was right, so the client's password backoff is
		// cleared. The second step has its own.
		if err := s.limits.Reset(ctx, limitLogin, pair); err != nil {
			return LoginResult{}, ErrUnavailable
		}
		return s.startPending(ctx, u, m, "password")
	}
	return s.startSession(ctx, u, known, m, "password", false)
}

// verifyLoginPassword keeps legacy checks behind the normal login limits.
// A wrong password still incurs the same Argon2id work as an unknown user.
// Do not fall back to a legacy verifier on a failed native verification.
func (s *Service) verifyLoginPassword(ctx context.Context, stored, password string) (ok, rehash bool, err error) {
	encoded, imported := strings.CutPrefix(stored, "$legacy$")
	if !imported {
		return s.hasher.verify(ctx, stored, password)
	}
	if verify := s.opts.VerifyLegacyPassword; verify != nil && encoded != "" && password != "" {
		select {
		case s.hasher.slots <- struct{}{}:
		case <-ctx.Done():
			return false, false, ctx.Err()
		}
		ok = func() bool {
			defer func() { <-s.hasher.slots }()
			return verify(ctx, encoded, password)
		}()
		if ok {
			return true, true, nil
		}
	}
	_, _, err = s.hasher.verify(ctx, s.dummyHash, password)
	return false, false, err
}

// startSession finishes a successful login by any method: session, device
// cookie, bookkeeping, event and, for a browser not seen before, the "new
// login" email. twoFactor says whether a second step was passed.
func (s *Service) startSession(ctx context.Context, u *userRow, deviceKnown bool, m Meta, method string, twoFactor bool) (LoginResult, error) {
	now := s.now()
	token, err := s.createSession(ctx, Session{UserID: u.id, CreatedAt: now, AuthAt: now, IP: m.IP, UserAgent: m.UserAgent, TwoFactor: twoFactor})
	if err != nil {
		return LoginResult{}, err
	}
	res := LoginResult{SessionToken: token, User: u.public()}
	if !deviceKnown {
		if res.DeviceToken, err = s.newDevice(ctx, s.pool, u.id); err != nil {
			return LoginResult{}, ErrUnavailable
		}
	}
	if _, err := s.pool.Exec(ctx, `update keel.users set last_login_at = $2 where id = $1`, u.id, now); err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if err := s.limits.Reset(ctx, limitLogin, u.norm+"\x00"+ratelimit.IPKey(m.IP)); err != nil {
		return LoginResult{}, ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "login", m, map[string]any{"method": method, "new_device": !deviceKnown, "two_factor": twoFactor})
	// The first login ever is expected; warn only about later ones.
	if !deviceKnown && u.lastLogin != nil {
		s.notify.NewLogin(ctx, u.email, m, now)
	}
	return res, nil
}

// RequestPasswordReset sends a reset link if the address has an account. It
// returns nil either way, and for a malformed address too, so the caller
// always shows "if that address has an account, a link is on its way". The
// link works once, for an hour.
func (s *Service) RequestPasswordReset(ctx context.Context, email string, m Meta) error {
	norm, err := NormalizeEmail(email)
	if err != nil {
		return nil
	}
	allowed, err := s.mailAllowed(ctx, limitResetMail, norm)
	if err != nil {
		return err
	}
	u, err := userByEmail(ctx, s.pool, norm)
	if err != nil {
		return ErrUnavailable
	}
	if u == nil || u.suspended {
		s.event(ctx, s.pool, nil, "password_reset_requested", m, map[string]any{"sent": false})
		return nil
	}
	if !allowed {
		s.event(ctx, s.pool, &u.id, "password_reset_requested", m, map[string]any{"sent": false})
		return nil
	}
	token, err := s.newToken(ctx, s.pool, purposeReset, &u.id, "", "", shortLinkLife)
	if err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "password_reset_requested", m, map[string]any{"sent": true})
	s.notify.PasswordReset(ctx, u.email, token)
	return nil
}

// ResetPassword sets a new password with the token from a reset link. In
// the same transaction it makes everything issued under the old password
// worthless: every session, every device cookie and every other emailed
// link of the account, including a pending email change. It then clears the
// login limits for the address. It returns ErrInvalidToken for a wrong,
// expired or used link, and an error wrapping ErrWeakPassword for a password
// that cannot be used, in which case the link stays valid.
//
// If the session store cannot be reached, the password is still changed and
// the old sessions are still dead (see sessions_valid_after); the error
// returned is ErrUnavailable.
func (s *Service) ResetPassword(ctx context.Context, token, newPassword string, m Meta) error {
	var u *userRow
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.peekToken(ctx, tx, purposeReset, token)
		if err != nil {
			return err
		}
		if t.userID == nil {
			return ErrInvalidToken
		}
		if u, err = userByID(ctx, tx, *t.userID); err != nil {
			return err
		}
		if u == nil {
			return ErrInvalidToken
		}
		if err := CheckPassword(newPassword, u.norm); err != nil {
			return err
		}
		hash, err := s.hasher.hash(ctx, newPassword)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `update keel.users set password_hash = $2, updated_at = $3 where id = $1`, u.id, hash, s.now()); err != nil {
			return err
		}
		// This also marks the reset link itself as used.
		if err := s.revokeCredentials(ctx, tx, u.id, ""); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "password_reset_completed", m, nil)
		return nil
	})
	if err != nil {
		return unavailable(err)
	}
	s.notify.PasswordChanged(ctx, u.email)
	if err := s.endSessions(ctx, u.id, ""); err != nil {
		return err
	}
	// The owner proved control of the address: let them straight back in.
	if err := s.limits.Reset(ctx, limitLoginAddress, u.norm); err != nil {
		return ErrUnavailable
	}
	if err := s.limits.Reset(ctx, limitLogin, u.norm+"\x00"+ratelimit.IPKey(m.IP)); err != nil {
		return ErrUnavailable
	}
	return nil
}

// recent returns the session and account for token if the person logged in,
// or confirmed it is them, within Options.RecentAuth. Otherwise it returns
// ErrRecentAuthRequired. Every action that changes how an account logs in,
// or deletes it, goes through here, and none of them is open to an admin
// acting as the account: for an acting session it returns ErrActing.
func (s *Service) recent(ctx context.Context, token string) (*Session, *userRow, error) {
	sess, _, err := s.Authenticate(ctx, token)
	if err != nil {
		return nil, nil, err
	}
	if sess.ActingAdmin != 0 {
		return nil, nil, ErrActing
	}
	if s.now().Sub(sess.AuthAt) > s.opts.RecentAuth {
		return nil, nil, ErrRecentAuthRequired
	}
	u, err := userByID(ctx, s.pool, sess.UserID)
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	if u == nil {
		return nil, nil, ErrNoSession
	}
	return sess, u, nil
}

// ConfirmIdentity re-checks the logged-in person's password before a
// sensitive action and returns a new session token, which replaces the old
// one. Attempts are counted before the password is looked at and slowed the
// same way logins are, so a stolen session cannot be used to guess the
// password. An account without a password confirms by going through Google
// again instead.
func (s *Service) ConfirmIdentity(ctx context.Context, sessionToken, password string, m Meta) (string, error) {
	sess, _, err := s.Authenticate(ctx, sessionToken)
	if err != nil {
		return "", err
	}
	if sess.ActingAdmin != 0 {
		// An acting admin must not get to try the account's password.
		return "", ErrActing
	}
	u, err := userByID(ctx, s.pool, sess.UserID)
	if err != nil || u == nil {
		return "", ErrUnavailable
	}
	key := "confirm\x00" + strconv.FormatInt(u.id, 10)
	wait, err := s.limits.Attempt(ctx, limitLogin, key, loginBackoff)
	if err != nil {
		return "", ErrUnavailable
	}
	if wait > 0 {
		return "", &TooManyAttemptsError{RetryAfter: wait}
	}
	stored := s.dummyHash
	if u.passwordHash != "" {
		stored = u.passwordHash
	}
	ok, _, err := s.hasher.verify(ctx, stored, password)
	if err != nil && ctx.Err() != nil {
		return "", ErrUnavailable
	}
	if err != nil || !ok || u.passwordHash == "" {
		s.event(ctx, s.pool, &u.id, "identity_confirm_failed", m, nil)
		return "", ErrInvalidCredentials
	}
	if err := s.limits.Reset(ctx, limitLogin, key); err != nil {
		return "", ErrUnavailable
	}
	fresh, err := s.rotate(ctx, sess, m)
	if err != nil {
		return "", err
	}
	s.event(ctx, s.pool, &u.id, "identity_confirmed", m, nil)
	return fresh, nil
}

// ChangePassword sets a new password for the logged-in account. It needs a
// recent login (ErrRecentAuthRequired otherwise). On success everything
// issued under the old password stops working: every other session, every
// other browser's device cookie, and every emailed link of the account. The
// current session continues under the new token returned, and the owner is
// told by email. An account without a password sets its first one this way.
func (s *Service) ChangePassword(ctx context.Context, sessionToken, newPassword string, m Meta) (string, error) {
	sess, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return "", err
	}
	if err := CheckPassword(newPassword, u.norm); err != nil {
		return "", err
	}
	hash, err := s.hasher.hash(ctx, newPassword)
	if err != nil {
		return "", unavailable(err)
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `update keel.users set password_hash = $2, updated_at = $3 where id = $1`, u.id, hash, s.now()); err != nil {
			return err
		}
		if err := s.revokeCredentials(ctx, tx, u.id, m.Device); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "password_changed", m, nil)
		return nil
	})
	if err != nil {
		return "", ErrUnavailable
	}
	s.notify.PasswordChanged(ctx, u.email)
	// The new session is authenticated now, which is not before the cut-off
	// just written, so it alone survives.
	fresh, err := s.rotate(ctx, sess, m)
	if err != nil {
		return "", err
	}
	if err := s.endSessions(ctx, u.id, sessionID(fresh)); err != nil {
		return "", err
	}
	return fresh, nil
}

// RequestEmailChange starts changing the logged-in account's address. It
// needs a recent login. The new address gets a confirmation link, valid for
// an hour; nothing changes until it is used. If the new address belongs to
// another account the answer is the same, and that address's owner is told
// instead. At most three such emails are sent per account per hour. It
// returns ErrInvalidEmail for text that is not an address or is already the
// account's address.
func (s *Service) RequestEmailChange(ctx context.Context, sessionToken, newEmail string, m Meta) error {
	_, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return err
	}
	typed := strings.TrimSpace(newEmail)
	norm, err := NormalizeEmail(newEmail)
	if err != nil {
		return err
	}
	if norm == u.norm {
		return ErrInvalidEmail
	}
	allowed, err := s.mailAllowed(ctx, limitEmailChangeMail, strconv.FormatInt(u.id, 10))
	if err != nil {
		return err
	}
	other, err := userByEmail(ctx, s.pool, norm)
	if err != nil {
		return ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "email_change_requested", m, nil)
	if !allowed {
		return nil
	}
	if other != nil {
		s.notify.AccountExists(ctx, other.email)
		return nil
	}
	token, err := s.newToken(ctx, s.pool, purposeEmailChange, &u.id, typed, norm, shortLinkLife)
	if err != nil {
		return ErrUnavailable
	}
	s.notify.ConfirmEmailChange(ctx, typed, token)
	return nil
}

// ConfirmEmailChange completes an email change with the token from the link
// sent to the new address, and tells the old address. The request must come
// from a live session of the same account: the link alone is not enough, so
// someone who was logged in earlier and has since been logged out cannot
// finish a change they started. It returns ErrNoSession when nobody is
// logged in, and ErrInvalidToken if the link is wrong, expired, used, for
// another account, or if the new address got an account in the meantime. A
// refused attempt does not use the link up.
func (s *Service) ConfirmEmailChange(ctx context.Context, sessionToken, token string, m Meta) error {
	sess, _, err := s.Authenticate(ctx, sessionToken)
	if err != nil {
		return err
	}
	if sess.ActingAdmin != 0 {
		return ErrActing
	}
	var oldEmail string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		t, err := s.peekToken(ctx, tx, purposeEmailChange, token)
		if err != nil {
			return err
		}
		if t.userID == nil || *t.userID != sess.UserID {
			return ErrInvalidToken
		}
		u, err := userByID(ctx, tx, *t.userID)
		if err != nil {
			return err
		}
		if u == nil {
			return ErrInvalidToken
		}
		oldEmail = u.email
		if _, err := s.useToken(ctx, tx, purposeEmailChange, token); err != nil {
			return err
		}
		// A savepoint lets the duplicate-address case be reported cleanly.
		err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
			_, err := sp.Exec(ctx, `update keel.users set email = $2, email_normalized = $3, updated_at = $4 where id = $1`, u.id, t.email, t.norm, s.now())
			return err
		})
		if isUniqueViolation(err) {
			return ErrInvalidToken
		}
		if err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "email_changed", m, nil)
		return nil
	})
	if err != nil {
		return unavailable(err)
	}
	s.notify.EmailChanged(ctx, oldEmail)
	return nil
}

// DeleteAccount deletes the logged-in account at once and ends all its
// sessions. It needs a recent login. Functions registered with OnDelete run
// first, in the same transaction, to remove the site's own data; if one
// fails nothing is deleted. Security events about the account are kept,
// without the link to it.
func (s *Service) DeleteAccount(ctx context.Context, sessionToken string, m Meta) error {
	_, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return err
	}
	return s.deleteUser(ctx, u.id, m, nil)
}

// CreateVerifiedUser creates an account directly, without the emailed link,
// for seeds and operator tools: a development user, or the first admin on a
// new server. It must never be reachable from a public form, because it
// skips the proof that the address belongs to whoever is asking.
//
// If the address already has an account, that account is returned unchanged,
// so a seed can run more than once.
func (s *Service) CreateVerifiedUser(ctx context.Context, email, password string, role Role) (*User, error) {
	if role != RoleUser && role != RoleAdmin {
		return nil, errors.New("auth: unknown role")
	}
	norm, err := NormalizeEmail(email)
	if err != nil {
		return nil, err
	}
	if existing, err := userByEmail(ctx, s.pool, norm); err != nil {
		return nil, ErrUnavailable
	} else if existing != nil {
		return existing.public(), nil
	}
	if err := CheckPassword(password, norm); err != nil {
		return nil, err
	}
	hash, err := s.hasher.hash(ctx, password)
	if err != nil {
		return nil, unavailable(err)
	}
	u, err := scanUser(s.pool.QueryRow(ctx, `
		insert into keel.users (email, email_normalized, password_hash, role, created_at, updated_at)
		values ($1, $2, $3, $4, $5, $5)
		on conflict (email_normalized) do update set updated_at = keel.users.updated_at
		returning `+userColumns, strings.TrimSpace(email), norm, hash, string(role), s.now()))
	if err != nil || u == nil {
		return nil, ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "user_created_directly", Meta{}, map[string]any{"role": string(role)})
	return u.public(), nil
}
