// Package ratelimit limits how often something may happen, by client IP, by
// account or by any other key, using counters in Redis so the limit holds
// across restarts and across processes.
//
// Every operation is one atomic Lua script. Keys are stored hashed, carry the
// site's prefix and always expire. When Redis cannot be reached every method
// returns ErrUnavailable, and callers refuse the request: rate limiting never
// switches itself off because something is wrong.
package ratelimit

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"math"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"

	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/web"
)

// ErrUnavailable means Redis could not be reached, so the limit could not be
// checked. Treat it as "refuse".
var ErrUnavailable = errors.New("rate limiting is unavailable")

// Limiter counts events in Redis.
type Limiter struct {
	c *kredis.Client
}

// New returns a Limiter that keeps its counters in c.
func New(c *kredis.Client) *Limiter { return &Limiter{c: c} }

// Result is the outcome of Allow.
type Result struct {
	// Allowed reports whether this event is within the limit.
	Allowed bool
	// Remaining is how many more events fit in the current window.
	Remaining int
	// RetryAfter is how long until the window ends. It is set when Allowed
	// is false.
	RetryAfter time.Duration
}

// redisKey builds the Redis key for a counter. The caller's key (an IP
// address, an email address) is hashed so it cannot be read back from Redis.
func (l *Limiter) redisKey(kind, name, key string) string {
	sum := sha256.Sum256([]byte(key))
	return l.c.Key(kind, name, hex.EncodeToString(sum[:16]))
}

// allowScript counts one event and returns the count and the time left in
// the window, in milliseconds. The window starts at the first event.
var allowScript = redis.NewScript(`
local n = redis.call('INCR', KEYS[1])
if n == 1 then
	redis.call('PEXPIRE', KEYS[1], ARGV[1])
end
local ttl = redis.call('PTTL', KEYS[1])
if ttl < 0 then
	redis.call('PEXPIRE', KEYS[1], ARGV[1])
	ttl = tonumber(ARGV[1])
end
return {n, ttl}
`)

// Allow records one event for key under the limit called name and reports
// whether it is within limit events per window. Windows are fixed: one
// starts at the first event and ends window later.
func (l *Limiter) Allow(ctx context.Context, name, key string, limit int, window time.Duration) (Result, error) {
	raw, err := allowScript.Run(ctx, l.c, []string{l.redisKey("rl", name, key)}, window.Milliseconds()).Int64Slice()
	if err != nil || len(raw) != 2 {
		return Result{}, ErrUnavailable
	}
	count, ttl := int(raw[0]), time.Duration(raw[1])*time.Millisecond
	res := Result{Allowed: count <= limit, Remaining: max(0, limit-count)}
	if !res.Allowed {
		res.RetryAfter = ttl
	}
	return res, nil
}

// Peek reports where key stands against limit under name without recording
// an event. Allowed is true while another event would still fit. Use it when
// only failures should count: Peek before the attempt, Allow when it fails.
func (l *Limiter) Peek(ctx context.Context, name, key string, limit int) (Result, error) {
	k := l.redisKey("rl", name, key)
	pipe := l.c.Pipeline()
	count := pipe.Get(ctx, k)
	ttl := pipe.PTTL(ctx, k)
	if _, err := pipe.Exec(ctx); err != nil && !errors.Is(err, redis.Nil) {
		return Result{}, ErrUnavailable
	}
	n, err := count.Int()
	if err != nil && !errors.Is(err, redis.Nil) {
		return Result{}, ErrUnavailable
	}
	res := Result{Allowed: n < limit, Remaining: max(0, limit-n)}
	if !res.Allowed {
		res.RetryAfter = max(ttl.Val(), time.Second)
	}
	return res, nil
}

// Reset clears the counter and the backoff state for key under name.
func (l *Limiter) Reset(ctx context.Context, name, key string) error {
	if err := l.c.Del(ctx, l.redisKey("rl", name, key), l.redisKey("bo", name, key)).Err(); err != nil {
		return ErrUnavailable
	}
	return nil
}

// Backoff describes waits that grow with repeated failures, used to slow
// password guessing without locking anyone out for good.
type Backoff struct {
	// Free is how many failures in a row start the first wait. With Free 5,
	// four failures cost nothing and the fifth starts a wait of Base.
	Free int
	// Base is the first wait. Each further failure doubles it.
	Base time.Duration
	// Max caps the wait.
	Max time.Duration
	// Forget is how long without a failure until the count starts over.
	Forget time.Duration
}

// failScript records one failure and returns the wait it causes, in
// milliseconds. It uses the Redis server's clock so that several app
// processes agree.
var failScript = redis.NewScript(`
local n = redis.call('HINCRBY', KEYS[1], 'n', 1)
local free, base, cap, forget = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
local wait = 0
if n >= free then
	local doublings = n - free
	if doublings > 40 then doublings = 40 end
	wait = base * (2 ^ doublings)
	if wait > cap then wait = cap end
	local t = redis.call('TIME')
	local now = t[1] * 1000 + math.floor(t[2] / 1000)
	redis.call('HSET', KEYS[1], 'until', now + wait)
end
redis.call('PEXPIRE', KEYS[1], forget)
return wait
`)

// waitScript returns how long is left of the current wait, in milliseconds.
var waitScript = redis.NewScript(`
local till = redis.call('HGET', KEYS[1], 'until')
if not till then return 0 end
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local left = tonumber(till) - now
if left < 0 then return 0 end
return left
`)

// attemptScript refuses while a wait is running; otherwise it counts the
// attempt and, from the Free-th attempt on, starts the next wait. Checking
// and counting happen in one step, so attempts arriving together cannot all
// be let through before any of them is counted.
var attemptScript = redis.NewScript(`
local t = redis.call('TIME')
local now = t[1] * 1000 + math.floor(t[2] / 1000)
local till = redis.call('HGET', KEYS[1], 'until')
if till and tonumber(till) > now then
	return tonumber(till) - now
end
local n = redis.call('HINCRBY', KEYS[1], 'n', 1)
local free, base, cap, forget = tonumber(ARGV[1]), tonumber(ARGV[2]), tonumber(ARGV[3]), tonumber(ARGV[4])
if n >= free then
	local doublings = n - free
	if doublings > 40 then doublings = 40 end
	local wait = base * (2 ^ doublings)
	if wait > cap then wait = cap end
	redis.call('HSET', KEYS[1], 'until', now + wait)
end
redis.call('PEXPIRE', KEYS[1], forget)
return 0
`)

// Attempt asks whether key may try now under the backoff called name, and
// counts the try if so. It returns zero when the attempt may go ahead, or
// how long is left to wait. The Free-th attempt in a row is allowed and
// starts a wait of Base; each attempt allowed after a wait doubles the next
// one, up to Max. Call Reset when an attempt succeeds.
//
// Use it before the work being protected, such as checking a password:
// because the check and the count are one atomic step, a burst of
// simultaneous attempts cannot get more than Free of them through.
func (l *Limiter) Attempt(ctx context.Context, name, key string, b Backoff) (time.Duration, error) {
	ms, err := attemptScript.Run(ctx, l.c, []string{l.redisKey("bo", name, key)},
		max(1, b.Free), b.Base.Milliseconds(), b.Max.Milliseconds(), b.Forget.Milliseconds()).Int64()
	if err != nil {
		return 0, ErrUnavailable
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// refundScript takes one event back off a counter, never below zero, and
// never creates a key.
var refundScript = redis.NewScript(`
local n = redis.call('GET', KEYS[1])
if n and tonumber(n) > 0 then
	return redis.call('DECR', KEYS[1])
end
return 0
`)

// Refund gives back one event recorded by Allow for key under name. Use it
// when an event was counted up front and turned out not to deserve
// counting, such as a login attempt that succeeded.
func (l *Limiter) Refund(ctx context.Context, name, key string) error {
	if err := refundScript.Run(ctx, l.c, []string{l.redisKey("rl", name, key)}).Err(); err != nil {
		return ErrUnavailable
	}
	return nil
}

// IPKey returns the key to count a client IP under. An IPv4 address is
// counted by itself. An IPv6 address is counted by its /64 network, because
// one customer normally holds a whole /64 and could otherwise use a new
// address for every request. Text that is not an IP address is returned
// unchanged.
func IPKey(ip string) string {
	addr, err := netip.ParseAddr(ip)
	if err != nil {
		return ip
	}
	addr = addr.Unmap()
	if addr.Is4() {
		return addr.String()
	}
	prefix, err := addr.Prefix(64)
	if err != nil {
		return addr.String()
	}
	return prefix.Masked().String()
}

// Fail records a failure for key under name and returns the wait that now
// applies (zero while still within the free failures).
func (l *Limiter) Fail(ctx context.Context, name, key string, b Backoff) (time.Duration, error) {
	ms, err := failScript.Run(ctx, l.c, []string{l.redisKey("bo", name, key)},
		max(1, b.Free), b.Base.Milliseconds(), b.Max.Milliseconds(), b.Forget.Milliseconds()).Int64()
	if err != nil {
		return 0, ErrUnavailable
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// Wait returns how much of key's current wait is left, or zero if it may try
// now. Check it before doing the work a failure would be recorded for.
func (l *Limiter) Wait(ctx context.Context, name, key string) (time.Duration, error) {
	ms, err := waitScript.Run(ctx, l.c, []string{l.redisKey("bo", name, key)}).Int64()
	if err != nil {
		return 0, ErrUnavailable
	}
	return time.Duration(ms) * time.Millisecond, nil
}

// ByIP returns middleware that allows each client limit requests per window
// on the routes it wraps. A client is one IPv4 address or one IPv6 /64
// network (see IPKey). name tells limits apart; use a different
// one for each group of routes. A request over the limit gets 429 with a
// Retry-After header. If Redis cannot be reached the request gets 503.
//
// It reads the address stored by web.ClientIP, which must run first.
func (l *Limiter) ByIP(name string, limit int, window time.Duration) func(http.Handler) http.Handler {
	return l.ByKey(name, limit, window, func(r *http.Request) string {
		return IPKey(web.ClientIPFrom(r.Context()))
	})
}

// ByKey is ByIP with a caller-chosen key, for example the current user's ID.
// Requests for which key returns "" share one counter.
func (l *Limiter) ByKey(name string, limit int, window time.Duration, key func(*http.Request) string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			res, err := l.Allow(r.Context(), name, key(r), limit, window)
			if err != nil {
				Unavailable(w)
				return
			}
			if !res.Allowed {
				TooMany(w, res.RetryAfter)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// TooMany writes a 429 response with a Retry-After header.
func TooMany(w http.ResponseWriter, retryAfter time.Duration) {
	seconds := int(math.Ceil(retryAfter.Seconds()))
	if seconds < 1 {
		seconds = 1
	}
	h := w.Header()
	h.Set("Retry-After", strconv.Itoa(seconds))
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusTooManyRequests)
	_, _ = io.WriteString(w, "Too many requests. Please wait and try again.\n")
}

// Unavailable writes the 503 response used when a limit cannot be checked.
func Unavailable(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Retry-After", "5")
	h.Set("Content-Type", "text/plain; charset=utf-8")
	h.Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, "The service is temporarily unavailable. Please try again shortly.\n")
}
