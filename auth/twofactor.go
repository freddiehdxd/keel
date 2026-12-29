package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/auth/internal/qr"
	"github.com/freddiehdxd/keel/ratelimit"
)

// limitTwoFactor is the backoff for second-step attempts on one account.
const limitTwoFactor = "two-factor"

// twoFactorBackoff slows guessing of codes: the fifth attempt in a row
// starts a 30-second wait, and each attempt allowed after a wait doubles the
// next one, up to 15 minutes. With three codes valid at any moment out of a
// million, that leaves a guesser a few chances in ten thousand per day. A
// success clears it.
var twoFactorBackoff = ratelimit.Backoff{Free: 5, Base: 30 * time.Second, Max: 15 * time.Minute, Forget: 24 * time.Hour}

const (
	// pendingLoginLife is how long the second login step may take.
	pendingLoginLife = 5 * time.Minute
	// setupLife is how long a set-up may sit between showing the secret and
	// confirming it with a code. After that a new secret is made.
	setupLife = time.Hour
)

// TwoFactorAvailable reports whether accounts can switch two-factor login
// on, which needs Options.SecretKey.
func (s *Service) TwoFactorAvailable() bool { return s.box != nil }

// ---- the second login step

// pendingKey returns the Redis key of a login that still owes its second
// step. Like sessions, it is stored under the hash of its token.
func (s *Service) pendingKey(token string) string { return s.redis.Key("login2", sessionID(token)) }

// pendingLogin is a login whose first step passed.
type pendingLogin struct {
	userID int64
	method string
	issued time.Time
}

// startPending records that the first login step passed for an account with
// two-factor, and returns the token for the second step. No session is
// created: the token opens nothing by itself.
func (s *Service) startPending(ctx context.Context, u *userRow, m Meta, method string) (LoginResult, error) {
	token := randomToken()
	now := s.now()
	key := s.pendingKey(token)
	pipe := s.redis.TxPipeline()
	// The record carries its own expiry so the test clock applies too.
	pipe.HSet(ctx, key, map[string]any{
		"uid":    u.id,
		"method": method,
		"issued": now.UnixMilli(),
		"exp":    now.Add(pendingLoginLife).UnixMilli(),
	})
	pipe.Expire(ctx, key, pendingLoginLife)
	if _, err := pipe.Exec(ctx); err != nil {
		return LoginResult{}, ErrUnavailable
	}
	s.event(ctx, s.pool, &u.id, "login_second_step_required", m, map[string]any{"method": method})
	return LoginResult{PendingToken: token}, nil
}

// loadPending reads a pending login, or returns ErrLoginExpired.
func (s *Service) loadPending(ctx context.Context, token string) (*pendingLogin, error) {
	if !validToken(token) {
		return nil, ErrLoginExpired
	}
	fields, err := s.redis.HGetAll(ctx, s.pendingKey(token)).Result()
	if err != nil {
		return nil, ErrUnavailable
	}
	uid, err1 := strconv.ParseInt(fields["uid"], 10, 64)
	issued, err2 := strconv.ParseInt(fields["issued"], 10, 64)
	exp, err3 := strconv.ParseInt(fields["exp"], 10, 64)
	if err1 != nil || err2 != nil || err3 != nil || !s.now().Before(time.UnixMilli(exp)) {
		return nil, ErrLoginExpired
	}
	return &pendingLogin{userID: uid, method: fields["method"], issued: time.UnixMilli(issued).UTC()}, nil
}

// PendingLogin reports whether a pending-login token can still be finished.
// It returns nil, ErrLoginExpired, or ErrUnavailable. The screen that asks
// for the code uses it to send a visitor whose five minutes are up back to
// log in.
func (s *Service) PendingLogin(ctx context.Context, pendingToken string) error {
	_, err := s.loadPending(ctx, pendingToken)
	return err
}

// CompleteLogin is the second login step. pendingToken is
// LoginResult.PendingToken from Login or GoogleCallback; code is either the
// six digits from the authenticator app or one of the account's recovery
// codes. On success the session is created, so its ID is new at the moment
// the account opens, and the result is the same as a login without
// two-factor: session, device cookie for a new browser, the "new login"
// email. The session is marked Session.TwoFactor.
//
// A wrong code returns ErrInvalidCode. A code from the app works once: it is
// refused the second time, and so is any code older than the last one
// accepted. A recovery code works once ever, and its use is emailed to the
// owner. Attempts are counted per account before the code is looked at: the
// fifth in a row starts a wait that doubles each time, up to fifteen
// minutes, during which every attempt returns *TooManyAttemptsError. A
// browser the account has used before is counted apart from all others, so
// someone who has the password cannot keep the owner out of their own
// browser by guessing.
//
// It returns ErrLoginExpired when the five minutes are up, when the token
// was already used, or when the password changed or two-factor was switched
// off in the meantime; and ErrSuspended for an account suspended since the
// first step.
func (s *Service) CompleteLogin(ctx context.Context, pendingToken, code string, m Meta) (LoginResult, error) {
	p, err := s.loadPending(ctx, pendingToken)
	if err != nil {
		return LoginResult{}, err
	}
	drop := func() { _ = s.redis.Del(ctx, s.pendingKey(pendingToken)).Err() }
	u, err := userByID(ctx, s.pool, p.userID)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if u == nil {
		drop()
		return LoginResult{}, ErrLoginExpired
	}
	if u.suspended {
		drop()
		s.event(ctx, s.pool, &u.id, "login_refused_suspended", m, nil)
		return LoginResult{}, ErrSuspended
	}
	// A first step from before the password changed, or before sessions were
	// ended, counts for nothing. Neither does one for an account that no
	// longer has two-factor: logging in again goes straight through.
	if !u.twoFactor || (u.validAfter != nil && p.issued.Before(u.validAfter.Truncate(time.Millisecond))) {
		drop()
		return LoginResult{}, ErrLoginExpired
	}
	known, err := s.deviceKnown(ctx, u.id, m.Device)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}

	// Count this attempt before looking at the code.
	limitKey := twoFactorLimitKey(u.id, known)
	wait, err := s.limits.Attempt(ctx, limitTwoFactor, limitKey, twoFactorBackoff)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if wait > 0 {
		return LoginResult{}, &TooManyAttemptsError{RetryAfter: wait}
	}

	recovery, err := s.checkSecondStep(ctx, u.id, code)
	if errors.Is(err, ErrInvalidCode) {
		s.event(ctx, s.pool, &u.id, "twofactor_failed", m, map[string]any{"during": "login"})
		return LoginResult{}, ErrInvalidCode
	}
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}

	// The token is used up. If another request finished this login a moment
	// ago, there is nothing left to finish.
	gone, err := s.redis.Del(ctx, s.pendingKey(pendingToken)).Result()
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if gone == 0 {
		return LoginResult{}, ErrLoginExpired
	}
	if err := s.limits.Reset(ctx, limitTwoFactor, limitKey); err != nil {
		return LoginResult{}, ErrUnavailable
	}
	if recovery {
		left, err := s.recoveryCodesLeft(ctx, u.id)
		if err != nil {
			return LoginResult{}, ErrUnavailable
		}
		s.event(ctx, s.pool, &u.id, "recovery_code_used", m, map[string]any{"left": left})
		s.notify.RecoveryCodeUsed(ctx, u.email, left)
	}
	return s.startSession(ctx, u, known, m, p.method, true)
}

// twoFactorLimitKey returns the key second-step attempts on an account are
// counted under: one count for browsers the account has used before, one
// for all the rest.
func twoFactorLimitKey(userID int64, deviceKnown bool) string {
	key := strconv.FormatInt(userID, 10)
	if deviceKnown {
		return key + "\x00known"
	}
	return key
}

// checkSecondStep checks a code from the app or a recovery code for an
// account and uses it up. It returns whether it was a recovery code, or
// ErrInvalidCode.
func (s *Service) checkSecondStep(ctx context.Context, userID int64, code string) (recovery bool, err error) {
	if clean := cleanCode(code); isTOTPCode(clean) {
		secret, err := s.confirmedSecret(ctx, userID)
		if err != nil {
			return false, err
		}
		step, ok := matchStep(secret, clean, s.now())
		if !ok {
			return false, ErrInvalidCode
		}
		// One statement both checks that the step is newer than the last
		// one accepted and records it, so of two requests with the same
		// code exactly one is let in.
		tag, err := s.pool.Exec(ctx, `update keel.two_factor set last_step = $2 where user_id = $1 and confirmed_at is not null and last_step < $2`, userID, step)
		if err != nil {
			return false, err
		}
		if tag.RowsAffected() != 1 {
			return false, ErrInvalidCode
		}
		return false, nil
	}
	clean := cleanRecoveryCode(code)
	if clean == "" {
		return false, ErrInvalidCode
	}
	rows, err := s.pool.Query(ctx, `select id, code_hash from keel.recovery_codes where user_id = $1 and used_at is null`, userID)
	if err != nil {
		return false, err
	}
	want := recoveryHash(clean)
	var id, match int64
	var hash []byte
	// Every stored hash is compared, in constant time, whether or not an
	// earlier one matched.
	_, err = pgx.ForEachRow(rows, []any{&id, &hash}, func() error {
		if subtle.ConstantTimeCompare(hash, want) == 1 {
			match = id
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	if match == 0 {
		return false, ErrInvalidCode
	}
	// Marking it used is one statement, so a code sent twice at the same
	// moment works once.
	tag, err := s.pool.Exec(ctx, `update keel.recovery_codes set used_at = $2 where id = $1 and used_at is null`, match, s.now())
	if err != nil {
		return false, err
	}
	if tag.RowsAffected() != 1 {
		return false, ErrInvalidCode
	}
	return true, nil
}

// confirmedSecret returns the shared secret of an account that has
// two-factor on.
func (s *Service) confirmedSecret(ctx context.Context, userID int64) ([]byte, error) {
	var sealed []byte
	err := s.pool.QueryRow(ctx, `select secret from keel.two_factor where user_id = $1 and confirmed_at is not null`, userID).Scan(&sealed)
	if err != nil {
		return nil, err
	}
	return s.openSecret(sealed, userID)
}

// openSecret decrypts a stored secret. A failure here is the operator's to
// fix, so it is logged with what to look at; it never reaches the visitor.
func (s *Service) openSecret(sealed []byte, userID int64) ([]byte, error) {
	if s.box == nil {
		s.log.Error("an account uses two-factor login but AUTH_SECRET_KEY is not set, so its codes cannot be checked; recovery codes still work", "user_id", userID)
		return nil, ErrUnavailable
	}
	secret, err := s.box.open(sealed, userID)
	if err != nil {
		s.log.Error("a stored two-factor secret could not be decrypted; check that AUTH_SECRET_KEY has not changed", "user_id", userID)
		return nil, ErrUnavailable
	}
	return secret, nil
}

// recoveryCodesLeft counts an account's unused recovery codes.
func (s *Service) recoveryCodesLeft(ctx context.Context, userID int64) (int, error) {
	var n int
	err := s.pool.QueryRow(ctx, `select count(*) from keel.recovery_codes where user_id = $1 and used_at is null`, userID).Scan(&n)
	return n, err
}

// RecoveryCodesLeft returns how many unused recovery codes the account has.
func (s *Service) RecoveryCodesLeft(ctx context.Context, u *User) (int, error) {
	n, err := s.recoveryCodesLeft(ctx, u.ID)
	if err != nil {
		return 0, ErrUnavailable
	}
	return n, nil
}

// ---- switching it on and off

// TwoFactorSetup is what the set-up screen shows: the secret the
// authenticator app needs, as text to type and as a link for a QR code.
type TwoFactorSetup struct {
	// Secret is the shared secret in base32, for typing into the app by
	// hand.
	Secret string
	// Account is the account's email address, which the app shows next to
	// the codes.
	Account string
}

// URL returns the otpauth link an authenticator app reads from a QR code.
// issuer is the site's name; the app shows it next to the codes.
func (t TwoFactorSetup) URL(issuer string) string {
	secret, err := secretEncoding.DecodeString(t.Secret)
	if err != nil {
		return ""
	}
	return otpauthURL(issuer, t.Account, secret)
}

// SetUpTwoFactor starts switching two-factor login on for the logged-in
// account and returns the secret to show. Nothing changes for the account
// until ConfirmTwoFactor is given a code made from that secret. Calling it
// again within an hour returns the same secret, so the set-up page can be
// reloaded; after that a new one is made.
//
// It needs a recent login (ErrRecentAuthRequired otherwise). It returns
// ErrTwoFactorUnavailable when the site has no Options.SecretKey,
// ErrTwoFactorOn when the account already has two-factor, and ErrActing for
// an admin acting as the account.
func (s *Service) SetUpTwoFactor(ctx context.Context, sessionToken string, m Meta) (TwoFactorSetup, error) {
	if s.box == nil {
		return TwoFactorSetup{}, ErrTwoFactorUnavailable
	}
	_, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return TwoFactorSetup{}, err
	}
	if u.twoFactor {
		return TwoFactorSetup{}, ErrTwoFactorOn
	}
	if secret, err := s.runningSetup(ctx, u.id); err != nil {
		return TwoFactorSetup{}, ErrUnavailable
	} else if secret != nil {
		return TwoFactorSetup{Secret: secretText(secret), Account: u.email}, nil
	}
	secret := newTOTPSecret()
	tag, err := s.pool.Exec(ctx, `
		insert into keel.two_factor (user_id, secret, created_at) values ($1, $2, $3)
		on conflict (user_id) do update set secret = excluded.secret, created_at = excluded.created_at, last_step = 0
		where keel.two_factor.confirmed_at is null`, u.id, s.box.seal(secret, u.id), s.now())
	if err != nil {
		return TwoFactorSetup{}, ErrUnavailable
	}
	if tag.RowsAffected() != 1 {
		// It was confirmed from another tab a moment ago.
		return TwoFactorSetup{}, ErrTwoFactorOn
	}
	return TwoFactorSetup{Secret: secretText(secret), Account: u.email}, nil
}

// runningSetup returns the secret of a set-up that was started within the
// last hour and not confirmed yet, or nil.
func (s *Service) runningSetup(ctx context.Context, userID int64) ([]byte, error) {
	var sealed []byte
	var created time.Time
	err := s.pool.QueryRow(ctx, `select secret, created_at from keel.two_factor where user_id = $1 and confirmed_at is null`, userID).Scan(&sealed, &created)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if s.now().Sub(created) > setupLife {
		return nil, nil
	}
	secret, err := s.box.open(sealed, userID)
	if err != nil {
		// Sealed under another key: start over with a new secret.
		return nil, nil
	}
	return secret, nil
}

// ConfirmTwoFactor switches two-factor login on. code is the six digits the
// authenticator app shows for the secret from SetUpTwoFactor, which proves
// the app has it. It returns the account's ten recovery codes, which are
// shown once and never again, and a new session token: the current session
// continues under it, marked as having passed two-factor, and every other
// session of the account ends. The owner is told by email.
//
// It needs a recent login. It returns ErrInvalidCode for a wrong code (the
// set-up stays open), ErrTwoFactorOff when no set-up is running, and
// ErrTwoFactorOn when the account already has two-factor.
func (s *Service) ConfirmTwoFactor(ctx context.Context, sessionToken, code string, m Meta) (newSessionToken string, recoveryCodes []string, err error) {
	if s.box == nil {
		return "", nil, ErrTwoFactorUnavailable
	}
	sess, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return "", nil, err
	}
	if u.twoFactor {
		return "", nil, ErrTwoFactorOn
	}
	secret, err := s.runningSetup(ctx, u.id)
	if err != nil {
		return "", nil, ErrUnavailable
	}
	if secret == nil {
		return "", nil, ErrTwoFactorOff
	}
	step, ok := matchStep(secret, cleanCode(code), s.now())
	if !ok {
		s.event(ctx, s.pool, &u.id, "twofactor_failed", m, map[string]any{"during": "setup"})
		return "", nil, ErrInvalidCode
	}
	now := s.now()
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The step is recorded, so the code that confirmed the set-up cannot
		// also be used to log in.
		tag, err := tx.Exec(ctx, `update keel.two_factor set confirmed_at = $2, last_step = $3 where user_id = $1 and confirmed_at is null`, u.id, now, step)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return ErrTwoFactorOn
		}
		if recoveryCodes, err = s.replaceRecoveryCodes(ctx, tx, u.id); err != nil {
			return err
		}
		// Sessions from before this moment are dead, even ones the session
		// store fails to delete.
		if _, err := tx.Exec(ctx, `update keel.users set sessions_valid_after = $2, updated_at = $2 where id = $1`, u.id, now); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "twofactor_enabled", m, nil)
		return nil
	})
	if err != nil {
		return "", nil, unavailable(err)
	}
	s.notify.TwoFactorEnabled(ctx, u.email)
	sess.TwoFactor = true
	fresh, err := s.rotate(ctx, sess, m)
	if err != nil {
		return "", nil, err
	}
	if err := s.endSessions(ctx, u.id, sessionID(fresh)); err != nil {
		return "", nil, err
	}
	return fresh, recoveryCodes, nil
}

// replaceRecoveryCodes deletes an account's recovery codes and makes ten new
// ones. It returns them as shown to the owner; only their hashes are stored.
func (s *Service) replaceRecoveryCodes(ctx context.Context, tx pgx.Tx, userID int64) ([]string, error) {
	if _, err := tx.Exec(ctx, `delete from keel.recovery_codes where user_id = $1`, userID); err != nil {
		return nil, err
	}
	codes := make([]string, 0, recoveryCodeCount)
	now := s.now()
	for len(codes) < recoveryCodeCount {
		code := newRecoveryCode()
		if _, err := tx.Exec(ctx, `insert into keel.recovery_codes (user_id, code_hash, created_at) values ($1, $2, $3)`,
			userID, recoveryHash(cleanRecoveryCode(code)), now); err != nil {
			return nil, err
		}
		codes = append(codes, code)
	}
	return codes, nil
}

// removeTwoFactor deletes an account's two-factor secret and recovery codes
// and marks every session from before this moment as dead.
func (s *Service) removeTwoFactor(ctx context.Context, tx pgx.Tx, userID int64) error {
	now := s.now()
	if _, err := tx.Exec(ctx, `delete from keel.two_factor where user_id = $1`, userID); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `delete from keel.recovery_codes where user_id = $1`, userID); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `update keel.users set sessions_valid_after = $2, updated_at = $2 where id = $1`, userID, now)
	return err
}

// clearTwoFactorLimits forgets the second-step attempt counts of an account.
func (s *Service) clearTwoFactorLimits(ctx context.Context, userID int64) error {
	for _, known := range []bool{false, true} {
		if err := s.limits.Reset(ctx, limitTwoFactor, twoFactorLimitKey(userID, known)); err != nil {
			return ErrUnavailable
		}
	}
	return nil
}

// TurnOffTwoFactor switches two-factor login off for the logged-in account
// and deletes its secret and recovery codes. It needs a recent login. The
// current session continues under the new token returned, no longer marked
// as two-factor; every other session ends; the owner is told by email. It
// returns ErrTwoFactorOff when the account does not have two-factor.
func (s *Service) TurnOffTwoFactor(ctx context.Context, sessionToken string, m Meta) (newSessionToken string, err error) {
	sess, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return "", err
	}
	if !u.twoFactor {
		return "", ErrTwoFactorOff
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := s.removeTwoFactor(ctx, tx, u.id); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "twofactor_disabled", m, nil)
		return nil
	})
	if err != nil {
		return "", ErrUnavailable
	}
	s.notify.TwoFactorDisabled(ctx, u.email)
	sess.TwoFactor = false
	fresh, err := s.rotate(ctx, sess, m)
	if err != nil {
		return "", err
	}
	if err := s.endSessions(ctx, u.id, sessionID(fresh)); err != nil {
		return "", err
	}
	if err := s.clearTwoFactorLimits(ctx, u.id); err != nil {
		return "", err
	}
	return fresh, nil
}

// NewRecoveryCodes replaces the logged-in account's recovery codes with ten
// new ones and returns them. They are shown once; the old ones stop working.
// It needs a recent login, and the owner is told by email. It returns
// ErrTwoFactorOff when the account does not have two-factor.
func (s *Service) NewRecoveryCodes(ctx context.Context, sessionToken string, m Meta) ([]string, error) {
	_, u, err := s.recent(ctx, sessionToken)
	if err != nil {
		return nil, err
	}
	if !u.twoFactor {
		return nil, ErrTwoFactorOff
	}
	var codes []string
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if codes, err = s.replaceRecoveryCodes(ctx, tx, u.id); err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "recovery_codes_regenerated", m, nil)
		return nil
	})
	if err != nil {
		return nil, ErrUnavailable
	}
	s.notify.RecoveryCodesRegenerated(ctx, u.email)
	return codes, nil
}

// TOTPCode returns the six-digit code an authenticator app shows at a given
// time for a secret in base32, as in TwoFactorSetup.Secret. It is here for
// tests and tools that need to play the part of the app.
func TOTPCode(secret string, at time.Time) (string, error) {
	raw, err := secretEncoding.DecodeString(strings.ToUpper(strings.TrimRight(cleanCode(secret), "=")))
	if err != nil {
		return "", errors.New("auth: the secret is not base32")
	}
	return hotp(raw, totpStep(at), totpDigits), nil
}

// ---- the QR code

// QR is a QR code ready to draw as SVG.
type QR struct {
	// Size is the width and height of the drawing in modules, including the
	// light border the standard asks for. Use it for the viewBox:
	// "0 0 Size Size".
	Size int
	// Path is SVG path data that fills the dark modules. Draw it in black
	// on a white background, whatever the page's colours: scanners expect
	// dark on light.
	Path string
}

// qrQuiet is the light border around a QR code, in modules.
const qrQuiet = 4

// QRCode returns the QR code for text, such as TwoFactorSetup.URL. It
// accepts up to 412 bytes.
func QRCode(text string) (QR, error) {
	c, err := qr.Encode([]byte(text))
	if err != nil {
		return QR{}, errors.New("auth: the text is too long for a QR code")
	}
	return QR{Size: c.Size + 2*qrQuiet, Path: c.Path(qrQuiet)}, nil
}
