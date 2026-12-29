package api

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/auth"
)

// dump returns every row of every table in schema keel as text.
func (h *harness) dump() string {
	h.t.Helper()
	ctx := context.Background()
	rows, err := h.pool.Query(ctx, `select tablename from pg_tables where schemaname = 'keel' order by tablename`)
	if err != nil {
		h.t.Fatal(err)
	}
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		h.t.Fatal(err)
	}
	var b strings.Builder
	for _, table := range tables {
		rows, err := h.pool.Query(ctx, `select t::text from `+pgx.Identifier{"keel", table}.Sanitize()+` t`)
		if err != nil {
			h.t.Fatal(err)
		}
		lines, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			h.t.Fatal(err)
		}
		b.WriteString(table + "\n" + strings.Join(lines, "\n") + "\n")
	}
	return b.String()
}

func TestATokenIsReturnedOnceAndOnlyItsHashIsStored(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	expires := h.now.Add(30 * 24 * time.Hour)
	secret, tok, err := h.tokens.Create(context.Background(), u.ID, "  Laptop script ", []string{"files:write", "files:read", "files:read"}, expires)
	if err != nil {
		t.Fatal(err)
	}
	raw := secret.Reveal()
	if !regexp.MustCompile(`^kpat_[A-Za-z0-9_-]{43}$`).MatchString(raw) {
		t.Fatalf("the token does not look like kpat_ and 32 random bytes: %d characters", len(raw))
	}
	// Printing the value any way but Reveal gives nothing away.
	if s := secret.String(); strings.Contains(s, raw[5:]) {
		t.Error("the token prints itself")
	}
	if tok.Name != "Laptop script" || tok.UserID != u.ID || tok.Prefix != raw[:11] || !tok.ExpiresAt.Equal(expires) || !tok.LastUsedAt.IsZero() || !tok.CreatedAt.Equal(*h.now) {
		t.Errorf("token = %+v", tok)
	}
	// Scopes are stored once each, in the order the site offers them.
	if strings.Join(tok.Scopes, ",") != "files:read,files:write" {
		t.Errorf("scopes = %v", tok.Scopes)
	}

	// The database holds the hash and the first characters, and nothing
	// that leads back to the token.
	var hash []byte
	var prefix string
	if err := h.pool.QueryRow(context.Background(), `select token_hash, prefix from keel.api_tokens where id = $1`, tok.ID).Scan(&hash, &prefix); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(raw))
	if hex.EncodeToString(hash) != hex.EncodeToString(sum[:]) {
		t.Error("the stored hash is not the SHA-256 of the token")
	}
	if prefix != raw[:11] {
		t.Errorf("stored prefix %q", prefix)
	}
	all := h.dump()
	if !strings.Contains(all, prefix) {
		t.Fatal("the dump does not include the token table")
	}
	for name, needle := range map[string]string{
		"the token":            raw,
		"its random part":      raw[5:],
		"most of it":           raw[5:30],
		"the token as hex":     hex.EncodeToString([]byte(raw)),
		"its random part, hex": hex.EncodeToString([]byte(raw[5:])),
	} {
		if strings.Contains(all, needle) {
			t.Errorf("the database holds %s", name)
		}
	}
	if logged := h.logged.String(); strings.Contains(logged, raw[5:]) || strings.Contains(logged, raw[5:20]) {
		t.Errorf("the log holds the token: %s", logged)
	}

	// Listing gives the same token back without its secret.
	list, err := h.tokens.List(context.Background(), u.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("list: %v %v", list, err)
	}
	if got := list[0]; got.ID != tok.ID || got.Name != "Laptop script" || got.Prefix != raw[:11] || !got.ExpiresAt.Equal(expires) || strings.Join(got.Scopes, ",") != "files:read,files:write" {
		t.Errorf("listed token = %+v", got)
	}

	// Two tokens never share a value.
	other, _ := h.token(u.ID)
	if other == raw {
		t.Error("two tokens are the same")
	}
}

func TestCreateRefusesWhatItCannotAccept(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.MaxPerUser = 3 })
	u := h.user("ana@example.com")
	ctx := context.Background()
	cases := []struct {
		what    string
		name    string
		scopes  []string
		expires time.Time
		want    error
	}{
		{"no name", "   ", nil, time.Time{}, ErrName},
		{"a long name", strings.Repeat("n", 81), nil, time.Time{}, ErrName},
		{"a name with a line break", "one\ntwo", nil, time.Time{}, ErrName},
		{"a scope the site does not offer", "ok", []string{"files:read", "admin"}, time.Time{}, ErrUnknownScope},
		{"an expiry in the past", "ok", nil, h.now.Add(-time.Minute), ErrExpiry},
		{"an expiry that is now", "ok", nil, *h.now, ErrExpiry},
	}
	for _, c := range cases {
		if _, _, err := h.tokens.Create(ctx, u.ID, c.name, c.scopes, c.expires); !errors.Is(err, c.want) {
			t.Errorf("%s: %v, want %v", c.what, err, c.want)
		}
	}
	if _, _, err := h.tokens.Create(ctx, 987654, "ok", nil, time.Time{}); !errors.Is(err, ErrNoAccount) {
		t.Errorf("a token for an account that does not exist: %v", err)
	}
	if list, _ := h.tokens.List(ctx, u.ID); len(list) != 0 {
		t.Fatalf("refused tokens were stored: %v", list)
	}

	// An account may hold MaxPerUser tokens that work. Revoked and expired
	// ones do not count.
	h.token(u.ID)
	_, second := h.token(u.ID)
	if _, _, err := h.tokens.Create(ctx, u.ID, "short", nil, h.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.tokens.Create(ctx, u.ID, "fourth", nil, time.Time{}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("a fourth token: %v, want ErrTooMany", err)
	}
	if err := h.tokens.Revoke(ctx, u.ID, second.ID); err != nil {
		t.Fatal(err)
	}
	h.token(u.ID)
	if _, _, err := h.tokens.Create(ctx, u.ID, "fifth", nil, time.Time{}); !errors.Is(err, ErrTooMany) {
		t.Fatalf("still full: %v", err)
	}
	h.advance(2 * time.Hour) // the short one has expired
	if _, _, err := h.tokens.Create(ctx, u.ID, "after expiry", nil, time.Time{}); err != nil {
		t.Errorf("an expired token still counts: %v", err)
	}
	// Another account has its own count.
	other := h.user("ben@example.com")
	h.token(other.ID)
}

func TestTheDefaultLimitIsTwentyTokens(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	for i := 0; i < 20; i++ {
		h.token(u.ID)
	}
	if _, _, err := h.tokens.Create(context.Background(), u.ID, "one too many", nil, time.Time{}); !errors.Is(err, ErrTooMany) {
		t.Errorf("token 21: %v", err)
	}
}

func TestOneAccountCannotSeeOrRevokeAnothersTokens(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	ana, ben := h.user("ana@example.com"), h.user("ben@example.com")
	anaRaw, anaTok := h.token(ana.ID, "profile")
	_, benTok := h.token(ben.ID)

	list, err := h.tokens.List(ctx, ben.ID)
	if err != nil || len(list) != 1 || list[0].ID != benTok.ID {
		t.Fatalf("ben's list: %+v %v", list, err)
	}
	if err := h.tokens.Revoke(ctx, ben.ID, anaTok.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("ben revoking ana's token: %v, want ErrNotFound", err)
	}
	if err := h.tokens.Revoke(ctx, ben.ID, 424242); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking a token that does not exist: %v", err)
	}
	// Ana's token still works.
	if a := call(t, h.tokens.Authenticate(testHandler), "GET", "/", "", bearer(anaRaw)...); a.status != 200 {
		t.Fatalf("ana's token after ben tried to revoke it: %d", a.status)
	}
	// Revoking every token of one account leaves the other's alone.
	if n, err := h.tokens.RevokeAll(ctx, ben.ID); err != nil || n != 1 {
		t.Fatalf("revoke all: %d %v", n, err)
	}
	if list, _ := h.tokens.List(ctx, ben.ID); len(list) != 0 {
		t.Errorf("ben still has %d tokens", len(list))
	}
	if list, _ := h.tokens.List(ctx, ana.ID); len(list) != 1 {
		t.Errorf("ana has %d tokens", len(list))
	}

	// The owner can revoke, once.
	if err := h.tokens.Revoke(ctx, ana.ID, anaTok.ID); err != nil {
		t.Fatal(err)
	}
	if err := h.tokens.Revoke(ctx, ana.ID, anaTok.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("revoking twice: %v", err)
	}
	if a := call(t, h.tokens.Authenticate(testHandler), "GET", "/", "", bearer(anaRaw)...); a.status != 401 {
		t.Errorf("a revoked token got %d", a.status)
	}
}

func TestDeletingTheAccountRemovesItsTokens(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	ana, ben := h.user("ana@example.com"), h.user("ben@example.com")
	raw, _ := h.token(ana.ID)
	h.token(ana.ID)
	benRaw, _ := h.token(ben.ID)

	login, err := h.auth.Login(ctx, "ana@example.com", password, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.auth.DeleteAccount(ctx, login.SessionToken, auth.Meta{}); err != nil {
		t.Fatal(err)
	}
	var left int
	if err := h.pool.QueryRow(ctx, `select count(*) from keel.api_tokens where user_id = $1`, ana.ID).Scan(&left); err != nil || left != 0 {
		t.Errorf("%d of the deleted account's tokens are left (%v)", left, err)
	}
	if a := call(t, h.tokens.Authenticate(testHandler), "GET", "/", "", bearer(raw)...); a.status != 401 {
		t.Errorf("a deleted account's token got %d", a.status)
	}
	if a := call(t, h.tokens.Authenticate(testHandler), "GET", "/", "", bearer(benRaw)...); a.status != 200 {
		t.Errorf("another account's token got %d", a.status)
	}
}

func TestCleanupRemovesTokensThatHaveBeenDeadForAMonth(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	u := h.user("ana@example.com")
	_, keep := h.token(u.ID)
	_, revoked := h.token(u.ID)
	if _, _, err := h.tokens.Create(ctx, u.ID, "short", nil, h.now.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := h.tokens.Revoke(ctx, u.ID, revoked.ID); err != nil {
		t.Fatal(err)
	}
	count := func() (n int) {
		if err := h.pool.QueryRow(ctx, `select count(*) from keel.api_tokens`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	h.advance(29 * 24 * time.Hour)
	if n, err := h.tokens.Cleanup(ctx); err != nil || n != 0 || count() != 3 {
		t.Fatalf("after 29 days: removed %d (%v), %d rows", n, err, count())
	}
	h.advance(2 * 24 * time.Hour)
	if n, err := h.tokens.Cleanup(ctx); err != nil || n != 2 || count() != 1 {
		t.Fatalf("after 31 days: removed %d (%v), %d rows", n, err, count())
	}
	if list, _ := h.tokens.List(ctx, u.ID); len(list) != 1 || list[0].ID != keep.ID {
		t.Errorf("what is left: %+v", list)
	}
}

func TestScopeNamesAreChecked(t *testing.T) {
	for _, bad := range [][]Scope{
		{{Name: "Files:Read"}},
		{{Name: ""}},
		{{Name: "has space"}},
		{{Name: "files:read"}, {Name: "files:read"}},
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("New accepted the scopes %v", bad)
				}
			}()
			New(nil, nil, Options{Scopes: bad})
		}()
	}
	s := New(nil, nil, Options{Scopes: []Scope{{Name: "a", Description: "A"}, {Name: "b.c:d-e_f"}}})
	if got := s.Scopes(); len(got) != 2 || got[0].Description != "A" {
		t.Errorf("Scopes() = %v", got)
	}
}

func TestTokenHasAndExpired(t *testing.T) {
	now := time.Now()
	tok := &Token{Scopes: []string{"a", "b"}, ExpiresAt: now.Add(time.Minute)}
	if !tok.Has("a") || tok.Has("c") || tok.Has("") {
		t.Error("Has is wrong")
	}
	if tok.Expired(now) || !tok.Expired(now.Add(time.Minute)) || (&Token{}).Expired(now) {
		t.Error("Expired is wrong")
	}
}
