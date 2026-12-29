package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/config"
)

// Prefix starts every token. It tells a Keel token apart from any other
// secret, which lets secret scanners find one that was committed by mistake.
const Prefix = "kpat_"

const (
	// secretLen is the length of 32 random bytes in URL-safe base64.
	secretLen = 43
	// tokenLen is the length of a whole token.
	tokenLen = len(Prefix) + secretLen
	// shownLen is how much of a token is kept to show in lists: the prefix
	// and six more characters.
	shownLen = len(Prefix) + 6
	// maxName is the longest name a token may have, in characters.
	maxName = 80
	// keepDead is how long a revoked or expired token's row is kept before
	// Cleanup removes it.
	keepDead = 30 * 24 * time.Hour
)

// Token is one access token as its owner sees it in a list. It never holds
// the token itself.
type Token struct {
	// ID identifies the token in lists and when revoking.
	ID int64
	// UserID is the account the token acts for.
	UserID int64
	// Name is the owner's name for it.
	Name string
	// Prefix is the first characters of the token, to tell tokens apart.
	Prefix string
	// Scopes is what the token may do.
	Scopes []string
	// CreatedAt is when it was made.
	CreatedAt time.Time
	// LastUsedAt is when it was last used, to the minute. The zero time
	// means never.
	LastUsedAt time.Time
	// ExpiresAt is when it stops working. The zero time means never.
	ExpiresAt time.Time
}

// Has reports whether the token carries scope.
func (t *Token) Has(scope string) bool {
	return scope != "" && slices.Contains(t.Scopes, scope)
}

// Expired reports whether the token has stopped working by now.
func (t *Token) Expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && !now.Before(t.ExpiresAt)
}

// newToken returns a new random token.
func newToken() string {
	var b [32]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err) // crypto/rand does not fail on supported platforms
	}
	return Prefix + base64.RawURLEncoding.EncodeToString(b[:])
}

// validToken reports whether s has the shape newToken produces. Anything
// else is refused before it reaches the database.
func validToken(s string) bool {
	if len(s) != tokenLen || !strings.HasPrefix(s, Prefix) {
		return false
	}
	for i := len(Prefix); i < len(s); i++ {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// hashToken returns the SHA-256 of a token, which is what is stored.
func hashToken(token string) []byte {
	sum := sha256.Sum256([]byte(token))
	return sum[:]
}

// cleanName checks a token's name and returns it without surrounding
// spaces.
func cleanName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || !utf8.ValidString(name) || utf8.RuneCountInString(name) > maxName {
		return "", ErrName
	}
	if strings.ContainsFunc(name, unicode.IsControl) {
		return "", ErrName
	}
	return name, nil
}

// cleanScopes checks that every scope is one the site offers and returns
// them once each, in the order the site lists them.
func (s *Service) cleanScopes(scopes []string) ([]string, error) {
	out := make([]string, 0, len(scopes))
	for _, name := range scopes {
		if _, offered := s.scopes[name]; !offered {
			return nil, ErrUnknownScope
		}
		if !slices.Contains(out, name) {
			out = append(out, name)
		}
	}
	sort.Slice(out, func(i, j int) bool { return s.scopes[out[i]] < s.scopes[out[j]] })
	return out, nil
}

// Create makes a token for an account and returns it. This is the only time
// the token itself exists outside its owner's hands: show it once and do
// not keep it. It is returned as a config.Secret so that logging it by
// accident prints nothing; call Reveal where it is shown.
//
// name is the owner's name for the token. scopes must come from the scopes
// the site offers. expires is when the token stops working; the zero time
// means never.
//
// It returns ErrName, ErrUnknownScope or ErrExpiry for input it cannot
// accept, ErrTooMany when the account already holds Options.MaxPerUser
// working tokens, and ErrNoAccount when the account does not exist.
func (s *Service) Create(ctx context.Context, userID int64, name string, scopes []string, expires time.Time) (config.Secret, *Token, error) {
	name, err := cleanName(name)
	if err != nil {
		return "", nil, err
	}
	scopes, err = s.cleanScopes(scopes)
	if err != nil {
		return "", nil, err
	}
	now := s.now()
	var expiresAt *time.Time
	if !expires.IsZero() {
		expires = expires.Truncate(time.Microsecond)
		if !expires.After(now) {
			return "", nil, ErrExpiry
		}
		expiresAt = &expires
	}

	raw := newToken()
	t := &Token{UserID: userID, Name: name, Prefix: raw[:shownLen], Scopes: scopes, CreatedAt: now, ExpiresAt: expires}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The account's row is locked while its tokens are counted, so two
		// requests at once cannot both take the last place.
		var found int
		err := tx.QueryRow(ctx, `select 1 from keel.users where id = $1 for update`, userID).Scan(&found)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoAccount
		}
		if err != nil {
			return err
		}
		var working int
		err = tx.QueryRow(ctx, `
			select count(*) from keel.api_tokens
			where user_id = $1 and revoked_at is null and (expires_at is null or expires_at > $2)`, userID, now).Scan(&working)
		if err != nil {
			return err
		}
		if working >= s.opts.MaxPerUser {
			return ErrTooMany
		}
		return tx.QueryRow(ctx, `
			insert into keel.api_tokens (user_id, name, token_hash, prefix, scopes, expires_at, created_at)
			values ($1, $2, $3, $4, $5, $6, $7)
			returning id`, userID, name, hashToken(raw), t.Prefix, scopes, expiresAt, now).Scan(&t.ID)
	})
	switch {
	case errors.Is(err, ErrNoAccount), errors.Is(err, ErrTooMany):
		return "", nil, err
	case err != nil:
		return "", nil, fmt.Errorf("api: create token: %w", err)
	}
	s.log.Info("access token created", "user_id", userID, "token_id", t.ID)
	return config.Secret(raw), t, nil
}

// tokenColumns are the columns scanToken reads, in order.
const tokenColumns = `id, user_id, name, prefix, scopes, created_at, last_used_at, expires_at`

// scanToken reads one row of tokenColumns.
func scanToken(row pgx.Row) (Token, error) {
	var t Token
	var lastUsed, expires *time.Time
	if err := row.Scan(&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Scopes, &t.CreatedAt, &lastUsed, &expires); err != nil {
		return Token{}, err
	}
	if lastUsed != nil {
		t.LastUsedAt = *lastUsed
	}
	if expires != nil {
		t.ExpiresAt = *expires
	}
	return t, nil
}

// List returns the account's tokens that have not been revoked, newest
// first. A token that has expired stays in the list, so its owner can see
// why it stopped working, until Cleanup removes it.
func (s *Service) List(ctx context.Context, userID int64) ([]Token, error) {
	rows, err := s.pool.Query(ctx, `
		select `+tokenColumns+` from keel.api_tokens
		where user_id = $1 and revoked_at is null
		order by created_at desc, id desc`, userID)
	if err != nil {
		return nil, fmt.Errorf("api: list tokens: %w", err)
	}
	list, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Token, error) { return scanToken(row) })
	if err != nil {
		return nil, fmt.Errorf("api: list tokens: %w", err)
	}
	return list, nil
}

// Revoke ends one of the account's tokens, by the ID from List. It stops
// working at once. An id that is not one of this account's working tokens
// returns ErrNotFound and changes nothing, so one account can never revoke
// another's token.
func (s *Service) Revoke(ctx context.Context, userID, id int64) error {
	tag, err := s.pool.Exec(ctx, `
		update keel.api_tokens set revoked_at = $3
		where id = $1 and user_id = $2 and revoked_at is null`, id, userID, s.now())
	if err != nil {
		return fmt.Errorf("api: revoke token: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	s.log.Info("access token revoked", "user_id", userID, "token_id", id)
	return nil
}

// RevokeAll ends every token of the account and returns how many there
// were. Use it when an account may have been taken over.
func (s *Service) RevokeAll(ctx context.Context, userID int64) (int64, error) {
	tag, err := s.pool.Exec(ctx, `
		update keel.api_tokens set revoked_at = $2
		where user_id = $1 and revoked_at is null`, userID, s.now())
	if err != nil {
		return 0, fmt.Errorf("api: revoke tokens: %w", err)
	}
	if n := tag.RowsAffected(); n > 0 {
		s.log.Info("access tokens revoked", "user_id", userID, "count", n)
	}
	return tag.RowsAffected(), nil
}

// Cleanup removes the rows of tokens that were revoked, or that expired,
// more than 30 days ago, and returns how many it removed. Run it once a
// day; nothing depends on it but the size of the table.
func (s *Service) Cleanup(ctx context.Context) (int64, error) {
	tag, err := s.pool.Exec(ctx, `delete from keel.api_tokens where revoked_at < $1 or expires_at < $1`, s.now().Add(-keepDead))
	if err != nil {
		return 0, fmt.Errorf("api: clean up tokens: %w", err)
	}
	return tag.RowsAffected(), nil
}
