package api

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/web"
)

func TestABearerTokenPutsTheAccountInTheContext(t *testing.T) {
	h := newHarness(t)
	u := h.user("Ana@Example.com")
	raw, tok := h.token(u.ID, "profile", "files:read")

	var seen *auth.User
	var seenToken *Token
	handler := h.tokens.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen, seenToken = auth.CurrentUser(r.Context()), TokenFrom(r.Context())
		whoami(w, r)
	}))
	a := call(t, handler, "GET", "/api/v1/me", "", bearer(raw)...)
	if a.status != 200 {
		t.Fatalf("status %d: %s", a.status, a.body)
	}
	// It is the same account, field for field, that a session would give.
	if seen == nil || *seen != *u {
		t.Errorf("the account in the context is %+v, want %+v", seen, u)
	}
	if seenToken == nil || seenToken.ID != tok.ID || seenToken.UserID != u.ID || strings.Join(seenToken.Scopes, ",") != "files:read,profile" {
		t.Errorf("the token in the context is %+v", seenToken)
	}
	if a.header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", a.header.Get("Cache-Control"))
	}
	// The scheme's name may be in any case.
	if a := call(t, handler, "GET", "/", "", "Authorization", "bearer "+raw); a.status != 200 {
		t.Errorf("a lower-case scheme got %d", a.status)
	}
	// Outside the middleware there is no token.
	if TokenFrom(context.Background()) != nil {
		t.Error("TokenFrom found a token in an empty context")
	}
}

func TestUnknownRevokedAndExpiredTokensGetTheSameAnswer(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	u := h.user("ana@example.com")
	good, _ := h.token(u.ID)
	revokedRaw, revoked := h.token(u.ID)
	if err := h.tokens.Revoke(ctx, u.ID, revoked.ID); err != nil {
		t.Fatal(err)
	}
	expiring, _, err := h.tokens.Create(ctx, u.ID, "short", nil, h.now.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	reached := 0
	handler := h.tokens.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		reached++
		whoami(w, r)
	}))
	// Before it expires the short token works.
	if a := call(t, handler, "GET", "/", "", bearer(expiring.Reveal())...); a.status != 200 {
		t.Fatalf("a token an hour from expiry got %d", a.status)
	}
	h.advance(time.Hour) // exactly at its expiry it is dead
	reached = 0

	unknown := "kpat_" + strings.Repeat("A", 43)
	cases := map[string][]string{
		"unknown":             bearer(unknown),
		"revoked":             bearer(revokedRaw),
		"expired":             bearer(expiring.Reveal()),
		"no header":           nil,
		"empty token":         {"Authorization", "Bearer "},
		"another scheme":      {"Authorization", "Basic " + good},
		"no scheme":           {"Authorization", good},
		"not a Keel token":    bearer("ghp_" + strings.Repeat("A", 43)),
		"too short":           bearer(good[:40]),
		"too long":            bearer(good + "A"),
		"a character changed": bearer(good[:20] + "." + good[21:]),
		"spaces around":       {"Authorization", "Bearer  " + good},
		"two headers":         {"Authorization", "Bearer " + good, "Authorization", "Bearer " + good},
		"in the address only": nil,
	}
	var first *answer
	for name, headers := range cases {
		path := "/"
		if name == "in the address only" {
			path = "/?access_token=" + good
		}
		a := call(t, handler, "GET", path, "", headers...)
		if a.status != 401 || a.Error.Code != "unauthorized" || a.Error.Message == "" {
			t.Errorf("%s: %d %s", name, a.status, a.body)
			continue
		}
		if a.header.Get("WWW-Authenticate") != "Bearer" {
			t.Errorf("%s: WWW-Authenticate = %q", name, a.header.Get("WWW-Authenticate"))
		}
		if first == nil {
			first = &a
			continue
		}
		// Nothing tells the cases apart: not the body, not a header.
		if a.body != first.body {
			t.Errorf("%s: the body differs:\n%s\n%s", name, a.body, first.body)
		}
		for key := range first.header {
			if strings.Join(a.header.Values(key), "|") != strings.Join(first.header.Values(key), "|") {
				t.Errorf("%s: header %s differs", name, key)
			}
		}
		if len(a.header) != len(first.header) {
			t.Errorf("%s: %d headers, want %d", name, len(a.header), len(first.header))
		}
	}
	if reached != 0 {
		t.Errorf("the handler ran %d times for requests that were refused", reached)
	}
	if !strings.Contains(first.body, `{"error":{"code":"unauthorized","message":"`) {
		t.Errorf("the error does not have the shape: %s", first.body)
	}
	// The good token still works after all that.
	if a := call(t, handler, "GET", "/", "", bearer(good)...); a.status != 200 {
		t.Errorf("the good token got %d", a.status)
	}
}

func TestASuspendedAccountsTokenIsRefused(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	u := h.user("ana@example.com")
	raw, _ := h.token(u.ID)
	handler := h.tokens.Authenticate(testHandler)
	if a := call(t, handler, "GET", "/", "", bearer(raw)...); a.status != 200 {
		t.Fatalf("before suspension: %d", a.status)
	}
	if _, err := h.pool.Exec(ctx, `update keel.users set suspended_at = now() where id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	a := call(t, handler, "GET", "/", "", bearer(raw)...)
	unknown := call(t, handler, "GET", "/", "", bearer("kpat_"+strings.Repeat("B", 43))...)
	if a.status != 401 || a.body != unknown.body {
		t.Errorf("a suspended account's token: %d %s", a.status, a.body)
	}
	// Lifting the suspension brings the token back; nothing was revoked.
	if _, err := h.pool.Exec(ctx, `update keel.users set suspended_at = null where id = $1`, u.ID); err != nil {
		t.Fatal(err)
	}
	if a := call(t, handler, "GET", "/", "", bearer(raw)...); a.status != 200 {
		t.Errorf("after the suspension was lifted: %d", a.status)
	}
}

func TestASessionCookieDoesNotAuthenticateAnAPIRoute(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	ana, ben := h.user("ana@example.com"), h.user("ben@example.com")
	login, err := h.auth.Login(ctx, "ana@example.com", password, auth.Meta{})
	if err != nil {
		t.Fatal(err)
	}
	cookie := []string{"Cookie", h.auth.SessionCookieName() + "=" + login.SessionToken}

	// The site loads the session for every route, as the example does, and
	// the API sits behind the bearer check.
	mux := http.NewServeMux()
	mux.Handle("GET /api/v1/me", h.tokens.Authenticate(testHandler))
	mux.Handle("GET /page", testHandler)
	site := h.auth.LoadUser(mux)

	// The cookie is a login for the HTML site.
	page := call(t, site, "GET", "/page", "", cookie...)
	if page.status != 200 || !strings.Contains(page.body, `"user":`+strconv.FormatInt(ana.ID, 10)) || !strings.Contains(page.body, `"session":true`) {
		t.Fatalf("the HTML page with a session: %d %s", page.status, page.body)
	}
	// It is nothing to the API.
	a := call(t, site, "GET", "/api/v1/me", "", cookie...)
	if a.status != 401 || a.Error.Code != "unauthorized" || a.header.Get("WWW-Authenticate") != "Bearer" {
		t.Errorf("a session cookie on an API route: %d %s", a.status, a.body)
	}
	// With a token as well, the token decides who is asking, and the
	// request has no session: it cannot pass for a recent login.
	benRaw, benTok := h.token(ben.ID)
	both := call(t, site, "GET", "/api/v1/me", "", append(cookie, bearer(benRaw)...)...)
	if both.status != 200 || !strings.Contains(both.body, `"user":`+strconv.FormatInt(ben.ID, 10)) || !strings.Contains(both.body, `"token":`+strconv.FormatInt(benTok.ID, 10)) {
		t.Errorf("a cookie and another account's token: %d %s", both.status, both.body)
	}
	if !strings.Contains(both.body, `"session":false`) {
		t.Errorf("a request with a token still has a session: %s", both.body)
	}
	// A bad token is refused even when the cookie is good.
	bad := call(t, site, "GET", "/api/v1/me", "", append(cookie, bearer("kpat_"+strings.Repeat("C", 43))...)...)
	if bad.status != 401 {
		t.Errorf("a good cookie with a bad token: %d", bad.status)
	}
}

func TestRequireScope(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	reader, _ := h.token(u.ID, "files:read")
	writer, _ := h.token(u.ID, "files:read", "files:write")
	none, _ := h.token(u.ID)

	handler := h.tokens.Authenticate(RequireScope("files:write")(testHandler))
	if a := call(t, handler, "POST", "/", "", bearer(writer)...); a.status != 200 {
		t.Errorf("a token with the scope: %d %s", a.status, a.body)
	}
	for name, raw := range map[string]string{"another scope": reader, "no scopes": none} {
		a := call(t, handler, "POST", "/", "", bearer(raw)...)
		if a.status != 403 || a.Error.Code != "insufficient_scope" || !strings.Contains(a.Error.Message, "files:write") {
			t.Errorf("a token with %s: %d %s", name, a.status, a.body)
		}
		if got := a.header.Get("WWW-Authenticate"); got != `Bearer error="insufficient_scope", scope="files:write"` {
			t.Errorf("WWW-Authenticate = %q", got)
		}
	}
	// A token without scopes still reaches routes that ask for none.
	if a := call(t, h.tokens.Authenticate(testHandler), "GET", "/", "", bearer(none)...); a.status != 200 {
		t.Errorf("a token with no scopes on a route that needs none: %d", a.status)
	}
	// Used without the bearer check in front, it lets nobody in.
	if a := call(t, RequireScope("files:read")(testHandler), "GET", "/", ""); a.status != 401 || a.Error.Code != "unauthorized" {
		t.Errorf("RequireScope without a token: %d %s", a.status, a.body)
	}
}

func TestRequestsAreLimitedPerToken(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	first, _ := h.token(u.ID)
	second, _ := h.token(u.ID)
	handler := web.ClientIP(h.tokens.Authenticate(h.tokens.Limit(h.limiter, 3)(testHandler)))
	for i := 0; i < 3; i++ {
		if a := call(t, handler, "GET", "/", "", bearer(first)...); a.status != 200 {
			t.Fatalf("request %d: %d", i+1, a.status)
		}
	}
	a := call(t, handler, "GET", "/", "", bearer(first)...)
	if a.status != 429 || a.Error.Code != "rate_limited" || a.Error.Message == "" {
		t.Fatalf("the fourth request in a minute: %d %s", a.status, a.body)
	}
	if n, err := strconv.Atoi(a.header.Get("Retry-After")); err != nil || n < 1 || n > 60 {
		t.Errorf("Retry-After = %q", a.header.Get("Retry-After"))
	}
	// The limit belongs to the token: another token of the same account,
	// from the same address, has its own.
	if a := call(t, handler, "GET", "/", "", bearer(second)...); a.status != 200 {
		t.Errorf("another token: %d", a.status)
	}
}

func TestRequestsAreLimitedByAddressBeforeATokenIsKnown(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	raw, _ := h.token(u.ID)
	lookups := 0
	// Outside the bearer check there is no token yet, so the address counts.
	handler := web.ClientIP(h.tokens.Limit(h.limiter, 2)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lookups++
		h.tokens.Authenticate(testHandler).ServeHTTP(w, r)
	})))
	guess := func(n int) []string { return bearer("kpat_" + strings.Repeat(strconv.Itoa(n), 43)) }
	for i := 0; i < 2; i++ {
		if a := call(t, handler, "GET", "/", "", guess(i)...); a.status != 401 {
			t.Fatalf("guess %d: %d", i+1, a.status)
		}
	}
	// A third request from the address is turned away before any token is
	// looked up, whatever it carries.
	for name, headers := range map[string][]string{"another guess": guess(7), "a good token": bearer(raw), "nothing": nil} {
		a := call(t, handler, "GET", "/", "", headers...)
		if a.status != 429 || a.Error.Code != "rate_limited" || a.header.Get("Retry-After") == "" {
			t.Errorf("%s over the limit: %d %s", name, a.status, a.body)
		}
	}
	if lookups != 2 {
		t.Errorf("%d requests reached the token check, want 2", lookups)
	}
}

func TestTheLimitRefusesWhenItCannotBeChecked(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	raw, _ := h.token(u.ID)
	handler := h.tokens.Authenticate(h.tokens.Limit(h.limiter, 3)(testHandler))
	_ = h.redis.Close()
	a := call(t, handler, "GET", "/", "", bearer(raw)...)
	if a.status != 503 || a.Error.Code != "unavailable" || a.header.Get("Retry-After") == "" {
		t.Errorf("with Redis gone: %d %s", a.status, a.body)
	}
}

func TestLastUsedIsWrittenAtMostOnceAMinute(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	u := h.user("ana@example.com")
	raw, tok := h.token(u.ID)
	handler := h.tokens.Authenticate(testHandler)
	stored := func() (at *time.Time) {
		if err := h.pool.QueryRow(ctx, `select last_used_at from keel.api_tokens where id = $1`, tok.ID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	// Each write to the row gives it a new version; xmin shows whether a
	// request wrote at all.
	version := func() (v string) {
		if err := h.pool.QueryRow(ctx, `select xmin::text from keel.api_tokens where id = $1`, tok.ID).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	if stored() != nil {
		t.Fatal("a new token has a last-used time")
	}
	start := *h.now
	call(t, handler, "GET", "/", "", bearer(raw)...)
	if at := stored(); at == nil || !at.Equal(start) {
		t.Fatalf("after the first request last_used_at = %v, want %v", at, start)
	}
	v := version()
	for i := 0; i < 5; i++ {
		h.advance(10 * time.Second)
		if a := call(t, handler, "GET", "/", "", bearer(raw)...); a.status != 200 {
			t.Fatal(a.status)
		}
	}
	if at := stored(); !at.Equal(start) || version() != v {
		t.Errorf("requests within the minute wrote to the row: last_used_at %v", at)
	}
	h.advance(10 * time.Second) // a full minute since the first
	var seen time.Time
	call(t, h.tokens.Authenticate(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = TokenFrom(r.Context()).LastUsedAt
	})), "GET", "/", "", bearer(raw)...)
	if at := stored(); !at.Equal(start.Add(time.Minute)) || version() == v {
		t.Errorf("after a minute last_used_at = %v, want %v", at, start.Add(time.Minute))
	}
	if !seen.Equal(start.Add(time.Minute)) {
		t.Errorf("the token in the context says it was last used at %v", seen)
	}
	// A refused request never counts as use.
	_, other := h.token(u.ID)
	if err := h.tokens.Revoke(ctx, u.ID, other.ID); err != nil {
		t.Fatal(err)
	}
	list, _ := h.tokens.List(ctx, u.ID)
	if len(list) != 1 || !list[0].LastUsedAt.Equal(start.Add(time.Minute)) {
		t.Errorf("the list shows %+v", list)
	}
}

func TestTheDatabaseBeingAwayIsNotALogout(t *testing.T) {
	h := newHarness(t)
	u := h.user("ana@example.com")
	raw, _ := h.token(u.ID)
	// A second pool to the same database, closed: every query fails.
	gone, err := pgxpool.New(context.Background(), keeltest.DatabaseURL(t, h.pool))
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	broken := New(gone, h.log, Options{})
	a := call(t, broken.Authenticate(testHandler), "GET", "/", "", bearer(raw)...)
	if a.status != 503 || a.Error.Code != "unavailable" || a.header.Get("Retry-After") == "" {
		t.Errorf("with the database gone: %d %s", a.status, a.body)
	}
	if a.header.Get("WWW-Authenticate") != "" {
		t.Error("a failure on our side was answered as a bad token")
	}
	if !strings.Contains(h.logged.String(), "level=ERROR") {
		t.Error("the failure was not logged")
	}
}

func TestATokenIsNeverLogged(t *testing.T) {
	h := newHarness(t)
	ctx := context.Background()
	u := h.user("ana@example.com")
	good, tok := h.token(u.ID, "profile")
	revokedRaw, revoked := h.token(u.ID)
	_ = h.tokens.Revoke(ctx, u.ID, revoked.ID)
	unknown := "kpat_" + strings.Repeat("Z", 43)

	handler := web.ClientIP(h.tokens.Authenticate(h.tokens.Limit(h.limiter, 2)(RequireScope("files:write")(testHandler))))
	for _, raw := range []string{good, good, good, revokedRaw, unknown} {
		call(t, handler, "GET", "/", "", bearer(raw)...)
	}
	gone, err := pgxpool.New(ctx, keeltest.DatabaseURL(t, h.pool))
	if err != nil {
		t.Fatal(err)
	}
	gone.Close()
	call(t, New(gone, h.log, Options{}).Authenticate(testHandler), "GET", "/", "", bearer(good)...)
	_, _ = h.tokens.RevokeAll(ctx, u.ID)

	logged := h.logged.String()
	if logged == "" {
		t.Fatal("nothing was logged, so the test proves nothing")
	}
	for _, raw := range []string{good, revokedRaw, unknown} {
		if strings.Contains(logged, raw) || strings.Contains(logged, raw[5:]) || strings.Contains(logged, raw[5:25]) {
			t.Errorf("the log holds a token:\n%s", logged)
		}
	}
	// What is logged names the token by its number.
	if !strings.Contains(logged, "token_id="+strconv.FormatInt(tok.ID, 10)) {
		t.Errorf("the log does not name the token by id:\n%s", logged)
	}
}

func TestLimitNeedsALimiter(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("Limit accepted a nil limiter")
		}
	}()
	New(nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{}).Limit(nil, 10)
}
