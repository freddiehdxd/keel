package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/redis/go-redis/v9"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the tables this package owns. List
// it before the site's own source when calling db.Migrate.
var Migrations = db.Source{Name: "keel/auth", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// tokenLen is the length of an encoded 32-byte token.
const tokenLen = 43

// randomToken returns 32 random bytes in URL-safe base64. Session IDs,
// device cookies and emailed links are all made this way.
func randomToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// validToken reports whether s has the shape randomToken produces. Anything
// else is rejected before it reaches Redis or Postgres.
func validToken(s string) bool {
	if len(s) != tokenLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// tokenHash returns the SHA-256 of a token. Only hashes are stored, so a
// copy of the database or of Redis holds nothing that can be used as a link
// or a cookie. Looking a token up by its hash also means the secret itself
// is never compared byte by byte against stored data.
func tokenHash(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// querier is satisfied by a pool, a connection and a transaction.
type querier interface {
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// userRow is a row of keel.users.
type userRow struct {
	id           int64
	email        string
	norm         string
	passwordHash string
	googleSub    string
	role         Role
	suspended    bool
	createdAt    time.Time
	lastLogin    *time.Time
	// validAfter, when set, is the moment before which sessions are dead.
	validAfter *time.Time
	// twoFactor reports whether two-factor login is on.
	twoFactor bool
}

// public returns the row as the exported User.
func (u *userRow) public() *User {
	return &User{
		ID:           u.id,
		Email:        u.email,
		Role:         u.role,
		Suspended:    u.suspended,
		HasPassword:  u.passwordHash != "",
		GoogleLinked: u.googleSub != "",
		TwoFactor:    u.twoFactor,
		CreatedAt:    u.createdAt,
	}
}

// userColumns is what scanUser reads. The last column says whether
// two-factor login is on: it is, once a set-up has been confirmed.
const userColumns = `id, email, email_normalized, coalesce(password_hash, ''), coalesce(google_sub, ''), role, suspended_at is not null, created_at, last_login_at, sessions_valid_after,
	exists (select 1 from keel.two_factor tf where tf.user_id = keel.users.id and tf.confirmed_at is not null)`

// scanUser reads one user row, or returns nil if there is none.
func scanUser(row pgx.Row) (*userRow, error) {
	var u userRow
	err := row.Scan(&u.id, &u.email, &u.norm, &u.passwordHash, &u.googleSub, &u.role, &u.suspended, &u.createdAt, &u.lastLogin, &u.validAfter, &u.twoFactor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &u, nil
}

// userByEmail loads the account for a normalised address, or nil.
func userByEmail(ctx context.Context, q querier, norm string) (*userRow, error) {
	return scanUser(q.QueryRow(ctx, `select `+userColumns+` from keel.users where email_normalized = $1`, norm))
}

// userByID loads an account by ID, or nil.
func userByID(ctx context.Context, q querier, id int64) (*userRow, error) {
	return scanUser(q.QueryRow(ctx, `select `+userColumns+` from keel.users where id = $1`, id))
}

// Token purposes, as stored.
const (
	purposeSignUp      = "signup"
	purposeReset       = "reset"
	purposeEmailChange = "email_change"
)

// Lifetimes of emailed links.
const (
	signUpLinkLife = 24 * time.Hour
	shortLinkLife  = time.Hour
)

// newToken stores a single-use token and returns the secret to email. Any of
// userID, email and norm may be empty, depending on purpose.
func (s *Service) newToken(ctx context.Context, q querier, purpose string, userID *int64, email, norm string, life time.Duration) (string, error) {
	token := randomToken()
	now := s.now()
	_, err := q.Exec(ctx, `
		insert into keel.auth_tokens (purpose, token_hash, user_id, email, email_normalized, expires_at, created_at)
		values ($1, $2, $3, nullif($4, ''), nullif($5, ''), $6, $7)`,
		purpose, tokenHash(token), userID, email, norm, now.Add(life), now)
	if err != nil {
		return "", err
	}
	return token, nil
}

// tokenRow is what a used token carried.
type tokenRow struct {
	userID *int64
	email  string
	norm   string
}

// useToken marks a token as used and returns what it carried, or
// ErrInvalidToken if it is wrong, expired or already used. The update is one
// statement, so of two requests using the same token at the same moment
// exactly one gets it.
func (s *Service) useToken(ctx context.Context, q querier, purpose, token string) (*tokenRow, error) {
	if !validToken(token) {
		return nil, ErrInvalidToken
	}
	var t tokenRow
	err := q.QueryRow(ctx, `
		update keel.auth_tokens set used_at = $3
		where token_hash = $1 and purpose = $2 and used_at is null and expires_at > $3
		returning user_id, coalesce(email, ''), coalesce(email_normalized, '')`,
		tokenHash(token), purpose, s.now()).Scan(&t.userID, &t.email, &t.norm)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// peekToken locks a token's row and returns what it carries without using
// it, or ErrInvalidToken. It lets a flow check everything else first (a new
// password, who is asking) so that a refused attempt does not spend the
// link, while the lock keeps two requests from both getting it.
func (s *Service) peekToken(ctx context.Context, tx pgx.Tx, purpose, token string) (*tokenRow, error) {
	if !validToken(token) {
		return nil, ErrInvalidToken
	}
	var t tokenRow
	err := tx.QueryRow(ctx, `
		select user_id, coalesce(email, ''), coalesce(email_normalized, '') from keel.auth_tokens
		where token_hash = $1 and purpose = $2 and used_at is null and expires_at > $3
		for update`, tokenHash(token), purpose, s.now()).Scan(&t.userID, &t.email, &t.norm)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, ErrInvalidToken
	}
	if err != nil {
		return nil, err
	}
	return &t, nil
}

// revokeCredentials makes everything issued under the old password
// worthless, in the transaction that changes it: every unused emailed link
// of the account (a pending email change must not outlive a password
// reset), every device cookie except keepDevice, and, through
// sessions_valid_after, every session, even one the session store fails to
// delete.
func (s *Service) revokeCredentials(ctx context.Context, tx pgx.Tx, userID int64, keepDevice string) error {
	now := s.now()
	if _, err := tx.Exec(ctx, `update keel.auth_tokens set used_at = $2 where user_id = $1 and used_at is null`, userID, now); err != nil {
		return err
	}
	var keep []byte
	if validToken(keepDevice) {
		keep = tokenHash(keepDevice)
	}
	if _, err := tx.Exec(ctx, `delete from keel.devices where user_id = $1 and ($2::bytea is null or token_hash <> $2)`, userID, keep); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `update keel.users set sessions_valid_after = $2 where id = $1`, userID, now)
	return err
}

// isUniqueViolation reports whether err is Postgres refusing a duplicate.
func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == "23505"
}

// maxUserAgent is how many characters of a User-Agent header are kept.
const maxUserAgent = 300

// cleanText makes a request-supplied string safe to store: invalid UTF-8 is
// replaced, NUL bytes (which Postgres refuses) are dropped, and the result
// is cut to max characters without splitting one. A header a visitor
// controls must never be able to make a write fail.
func cleanText(s string, max int) string {
	s = strings.ToValidUTF8(s, "\uFFFD")
	s = strings.ReplaceAll(s, "\x00", "")
	if utf8.RuneCountInString(s) > max {
		s = string([]rune(s)[:max])
	}
	return s
}

// event writes one row to the security event log. detail must never hold a
// secret: no passwords, tokens or session IDs. A failure to write is logged
// and does not fail the flow.
func (s *Service) event(ctx context.Context, q querier, userID *int64, typ string, m Meta, detail map[string]any) {
	if detail == nil {
		detail = map[string]any{}
	}
	raw, err := json.Marshal(detail)
	if err == nil {
		write := func(q querier) error {
			_, err := q.Exec(ctx, `insert into keel.security_events (user_id, type, ip, user_agent, detail, created_at) values ($1, $2, $3, $4, $5, $6)`,
				userID, typ, cleanText(m.IP, 64), cleanText(m.UserAgent, maxUserAgent), raw, s.now())
			return err
		}
		if tx, ok := q.(pgx.Tx); ok {
			// Inside a transaction a failed statement would poison the
			// whole flow; a savepoint keeps a failed log write to itself.
			err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error { return write(sp) })
		} else {
			err = write(q)
		}
	}
	if err != nil {
		s.log.Error("could not write security event", "type", typ, "error", err.Error())
	}
}

// deviceKnown reports whether the device cookie belongs to this account, and
// if so notes that it was used.
func (s *Service) deviceKnown(ctx context.Context, userID int64, device string) (bool, error) {
	if !validToken(device) {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `update keel.devices set last_used_at = $3 where token_hash = $1 and user_id = $2`,
		tokenHash(device), userID, s.now())
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() == 1, nil
}

// newDevice records a new browser for the account and returns the value for
// its device cookie.
func (s *Service) newDevice(ctx context.Context, q querier, userID int64) (string, error) {
	token := randomToken()
	now := s.now()
	_, err := q.Exec(ctx, `insert into keel.devices (token_hash, user_id, created_at, last_used_at) values ($1, $2, $3, $3)`,
		tokenHash(token), userID, now)
	if err != nil {
		return "", err
	}
	return token, nil
}

// isRedisNil reports whether err is Redis saying "no such key".
func isRedisNil(err error) bool { return errors.Is(err, redis.Nil) }
