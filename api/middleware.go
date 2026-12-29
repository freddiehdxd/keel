package api

import (
	"context"
	"crypto/subtle"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/auth"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/ui"
	"github.com/freddiehdxd/keel/web"
)

// touchEvery is how often a token's last-used time is written. Writing on
// every request would turn each read into a write; a minute is fine for
// "last used".
const touchEvery = time.Minute

// errNoToken means the request carries no token that works. Why is never
// told apart: unknown, revoked, expired and suspended all look the same.
var errNoToken = errors.New("api: no working token")

// tokenKey is the context key for the request's token.
type tokenKey struct{}

// TokenFrom returns the access token the request was made with, or nil when
// Authenticate did not run or let nothing through.
func TokenFrom(ctx context.Context) *Token {
	t, _ := ctx.Value(tokenKey{}).(*Token)
	return t
}

// bearerToken returns the token in the request's Authorization header. It
// accepts exactly one header of the form "Bearer <token>" whose token has
// the shape of a Keel token; anything else is no token at all. A token in
// the query string is never read: addresses end up in logs.
func bearerToken(r *http.Request) (string, bool) {
	values := r.Header.Values("Authorization")
	if len(values) != 1 {
		return "", false
	}
	scheme, token, found := strings.Cut(values[0], " ")
	if !found || !strings.EqualFold(scheme, "Bearer") || !validToken(token) {
		return "", false
	}
	return token, true
}

// lookup returns the token and its account for a token a request sent. It
// returns errNoToken when the token is unknown, revoked or expired, or its
// account is suspended; any other error means the database could not be
// asked.
func (s *Service) lookup(ctx context.Context, raw string) (*Token, *auth.User, error) {
	hash := hashToken(raw)
	var (
		t         Token
		u         auth.User
		role      string
		stored    []byte
		lastUsed  *time.Time
		expires   *time.Time
		revoked   *time.Time
		suspended bool
	)
	// The account is read from auth's table with the columns auth.User is
	// made of, so that what a handler sees is what a session would give it.
	err := s.pool.QueryRow(ctx, `
		select t.id, t.user_id, t.name, t.prefix, t.scopes, t.created_at, t.last_used_at, t.expires_at, t.revoked_at, t.token_hash,
		       u.email, u.role, u.suspended_at is not null, u.password_hash is not null, u.google_sub is not null, u.created_at,
		       exists (select 1 from keel.two_factor f where f.user_id = u.id and f.confirmed_at is not null)
		from keel.api_tokens t
		join keel.users u on u.id = t.user_id
		where t.token_hash = $1`, hash).Scan(
		&t.ID, &t.UserID, &t.Name, &t.Prefix, &t.Scopes, &t.CreatedAt, &lastUsed, &expires, &revoked, &stored,
		&u.Email, &role, &suspended, &u.HasPassword, &u.GoogleLinked, &u.CreatedAt, &u.TwoFactor)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, errNoToken
	}
	if err != nil {
		return nil, nil, err
	}
	// The index found the row; the hashes are compared again in constant
	// time, so nothing about a near miss can be learned from how long the
	// answer takes.
	if subtle.ConstantTimeCompare(stored, hash) != 1 {
		return nil, nil, errNoToken
	}
	if lastUsed != nil {
		t.LastUsedAt = *lastUsed
	}
	if expires != nil {
		t.ExpiresAt = *expires
	}
	now := s.now()
	if revoked != nil || t.Expired(now) || suspended {
		return nil, nil, errNoToken
	}
	u.ID, u.Role, u.Suspended = t.UserID, auth.Role(role), suspended

	// Note the use, at most once a minute for each token. The condition in
	// the statement keeps requests that arrive together from all writing.
	if lastUsed == nil || now.Sub(*lastUsed) >= touchEvery {
		_, err := s.pool.Exec(ctx, `
			update keel.api_tokens set last_used_at = $2
			where id = $1 and (last_used_at is null or last_used_at <= $3)`, t.ID, now, now.Add(-touchEvery))
		if err != nil {
			// The token is good; a missed note of its use is not worth
			// failing the request for.
			s.log.Warn("could not note that an access token was used", "token_id", t.ID, "error", err.Error())
		} else {
			t.LastUsedAt = now
		}
	}
	return &t, &u, nil
}

// unauthorized answers a request that has no working token. The answer is
// the same in every case.
func unauthorized(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	Error(w, r, http.StatusUnauthorized, "unauthorized", "")
}

// unavailable answers a request that could not be checked.
func unavailable(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Retry-After", "5")
	Error(w, r, http.StatusServiceUnavailable, "unavailable", "")
}

// Authenticate lets a request through only when it carries a working token
// in its Authorization header ("Authorization: Bearer kpat_..."). The
// token's account is put in the request context where the HTML site keeps
// the logged-in account, so auth.CurrentUser returns it, and the token is
// there for TokenFrom.
//
// Any other request gets 401 with "WWW-Authenticate: Bearer" and an error
// in the usual shape. The answer is the same whether the token is missing,
// malformed, unknown, revoked or expired, or its account is suspended. If
// the database cannot be asked the answer is 503: a failure on the site's
// side is never reported as a bad token.
//
// Routes behind it are bearer only. A session cookie does not count, even
// when auth's LoadUser ran first; and a request that came in with a token
// has no session, so auth.CurrentSession returns nil for it.
//
// The token is never logged, and it is read from the header only, never
// from the address.
func (s *Service) Authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Whatever is answered here is about one account.
		w.Header().Set("Cache-Control", "no-store")
		raw, ok := bearerToken(r)
		if !ok {
			unauthorized(w, r)
			return
		}
		t, u, err := s.lookup(r.Context(), raw)
		switch {
		case errors.Is(err, errNoToken):
			unauthorized(w, r)
			return
		case errors.Is(err, context.Canceled):
			// The client went away; there is nobody to answer.
			return
		case err != nil:
			s.log.Error("could not check an access token", "error", err.Error())
			unavailable(w, r)
			return
		}
		ctx := context.WithValue(auth.WithUser(r.Context(), u), tokenKey{}, t)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// RequireScope lets a request through only when its token carries scope.
// Any other token gets 403 with the code "insufficient_scope". Use it
// inside Authenticate; without a token in the context the answer is 401.
func RequireScope(scope string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			t := TokenFrom(r.Context())
			if t == nil {
				unauthorized(w, r)
				return
			}
			if !t.Has(scope) {
				w.Header().Set("WWW-Authenticate", `Bearer error="insufficient_scope", scope="`+scope+`"`)
				Error(w, r, http.StatusForbidden, "insufficient_scope", ui.T(r.Context(), "api.error.insufficient_scope.named", scope))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// Limit returns middleware that allows perMinute requests a minute (zero or
// less means 60). What is counted depends on where it sits:
//
//   - inside Authenticate, each token has its own count;
//   - outside Authenticate, where no token is known yet, each client
//     address has its own count (one IPv4 address or one IPv6 /64 network),
//     which caps how fast anyone can try tokens. This reads the address
//     stored by web.ClientIP, which must run first.
//
// A site normally uses it in both places, with a higher number outside. A
// request over the limit gets 429 with a Retry-After header and an error in
// the usual shape. If the limit cannot be checked the request gets 503:
// the limit never switches itself off.
func (s *Service) Limit(limiter *ratelimit.Limiter, perMinute int) func(http.Handler) http.Handler {
	if limiter == nil {
		panic("api: Limit needs a limiter")
	}
	if perMinute <= 0 {
		perMinute = 60
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			name, key := "api-address", ratelimit.IPKey(web.ClientIPFrom(r.Context()))
			if t := TokenFrom(r.Context()); t != nil {
				name, key = "api-token", strconv.FormatInt(t.ID, 10)
			}
			res, err := limiter.Allow(r.Context(), name, key, perMinute, time.Minute)
			if err != nil {
				s.log.Error("the API rate limit could not be checked", "error", err.Error())
				unavailable(w, r)
				return
			}
			if !res.Allowed {
				w.Header().Set("Retry-After", strconv.Itoa(max(1, int(math.Ceil(res.RetryAfter.Seconds())))))
				Error(w, r, http.StatusTooManyRequests, "rate_limited", "")
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}
