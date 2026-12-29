package ratelimit_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/ratelimit"
	"github.com/freddiehdxd/keel/web"
)

func TestAllowUpToTheLimitThenRefuse(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	for i := 1; i <= 3; i++ {
		res, err := l.Allow(ctx, "login", "203.0.113.9", 3, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		if !res.Allowed || res.Remaining != 3-i {
			t.Fatalf("call %d: %+v", i, res)
		}
	}
	res, err := l.Allow(ctx, "login", "203.0.113.9", 3, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if res.Allowed || res.Remaining != 0 {
		t.Fatalf("fourth call: %+v", res)
	}
	if res.RetryAfter <= 0 || res.RetryAfter > time.Minute {
		t.Fatalf("RetryAfter = %v", res.RetryAfter)
	}
}

func TestKeysAndNamesAreIndependent(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	if res, _ := l.Allow(ctx, "login", "a", 1, time.Minute); !res.Allowed {
		t.Fatal("first call refused")
	}
	if res, _ := l.Allow(ctx, "login", "a", 1, time.Minute); res.Allowed {
		t.Fatal("limit not enforced")
	}
	if res, _ := l.Allow(ctx, "login", "b", 1, time.Minute); !res.Allowed {
		t.Fatal("another key shared the counter")
	}
	if res, _ := l.Allow(ctx, "signup", "a", 1, time.Minute); !res.Allowed {
		t.Fatal("another limit name shared the counter")
	}
}

func TestWindowExpiryAllowsAgain(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	l.Allow(ctx, "x", "k", 1, 300*time.Millisecond)
	if res, _ := l.Allow(ctx, "x", "k", 1, 300*time.Millisecond); res.Allowed {
		t.Fatal("limit not enforced")
	}
	time.Sleep(400 * time.Millisecond)
	if res, _ := l.Allow(ctx, "x", "k", 1, 300*time.Millisecond); !res.Allowed {
		t.Fatal("still refused after the window passed")
	}
}

func TestConcurrentCallersNeverExceedTheLimit(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := l.Allow(ctx, "burst", "k", 10, time.Minute)
			if err != nil {
				t.Error(err)
				return
			}
			if res.Allowed {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != 10 {
		t.Fatalf("%d calls were allowed, want exactly 10", allowed)
	}
}

func TestResetClearsTheCounter(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	l.Allow(ctx, "x", "k", 1, time.Minute)
	if err := l.Reset(ctx, "x", "k"); err != nil {
		t.Fatal(err)
	}
	if res, _ := l.Allow(ctx, "x", "k", 1, time.Minute); !res.Allowed {
		t.Fatal("still refused after Reset")
	}
}

// Keys are things like email addresses and IP addresses. They must not be
// readable in Redis, and every key must expire.
func TestKeysAreHashedPrefixedAndExpire(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	l.Allow(ctx, "login", "person@example.com", 5, time.Minute)
	l.Fail(ctx, "login-fail", "person@example.com", ratelimit.Backoff{Free: 1, Base: time.Second, Max: time.Minute, Forget: time.Hour})

	keys, err := c.Keys(ctx, c.Prefix()+":*").Result()
	if err != nil {
		t.Fatal(err)
	}
	if len(keys) != 2 {
		t.Fatalf("keys = %v, want 2", keys)
	}
	for _, k := range keys {
		if strings.Contains(k, "person") || strings.Contains(k, "example.com") {
			t.Errorf("the raw key text is stored in Redis: %s", k)
		}
		if !strings.HasPrefix(k, c.Prefix()+":") {
			t.Errorf("key without the site prefix: %s", k)
		}
		ttl, err := c.PTTL(ctx, k).Result()
		if err != nil || ttl <= 0 {
			t.Errorf("key %s has no expiry (ttl %v, err %v)", k, ttl, err)
		}
	}
}

func TestBackoffDoublesAndCaps(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	b := ratelimit.Backoff{Free: 3, Base: 2 * time.Second, Max: 10 * time.Second, Forget: time.Hour}

	if wait, err := l.Wait(ctx, "login", "k"); err != nil || wait != 0 {
		t.Fatalf("Wait before any failure = %v, %v", wait, err)
	}
	// The third failure in a row starts the first wait; each one after
	// doubles it, up to Max.
	want := []time.Duration{0, 0, 2 * time.Second, 4 * time.Second, 8 * time.Second, 10 * time.Second, 10 * time.Second}
	for i, w := range want {
		got, err := l.Fail(ctx, "login", "k", b)
		if err != nil {
			t.Fatal(err)
		}
		if got != w {
			t.Fatalf("failure %d: wait = %v, want %v", i+1, got, w)
		}
	}
	wait, err := l.Wait(ctx, "login", "k")
	if err != nil {
		t.Fatal(err)
	}
	if wait <= 9*time.Second || wait > 10*time.Second {
		t.Fatalf("Wait = %v, want just under 10s", wait)
	}
	if other, _ := l.Wait(ctx, "login", "someone-else"); other != 0 {
		t.Fatalf("another key is waiting: %v", other)
	}
	if err := l.Reset(ctx, "login", "k"); err != nil {
		t.Fatal(err)
	}
	if wait, _ := l.Wait(ctx, "login", "k"); wait != 0 {
		t.Fatalf("Wait after Reset = %v", wait)
	}
}

func TestBackoffWaitCountsDown(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	b := ratelimit.Backoff{Free: 1, Base: 400 * time.Millisecond, Max: time.Second, Forget: time.Minute}
	if _, err := l.Fail(ctx, "x", "k", b); err != nil {
		t.Fatal(err)
	}
	first, _ := l.Wait(ctx, "x", "k")
	if first <= 0 {
		t.Fatalf("no wait after a failure past the free count: %v", first)
	}
	time.Sleep(500 * time.Millisecond)
	if later, _ := l.Wait(ctx, "x", "k"); later != 0 {
		t.Fatalf("Wait = %v after the wait passed", later)
	}
}

// When Redis cannot be reached the limiter must say so, and the middleware
// must refuse the request. Letting it through would turn off rate limiting
// exactly when something is wrong.
func TestRedisUnavailableFailsClosed(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := l.Allow(ctx, "x", "k", 5, time.Minute); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("Allow err = %v, want ErrUnavailable", err)
	}
	if _, err := l.Wait(ctx, "x", "k"); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("Wait err = %v", err)
	}
	if _, err := l.Fail(ctx, "x", "k", ratelimit.Backoff{Free: 1, Base: time.Second, Max: time.Second, Forget: time.Minute}); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("Fail err = %v", err)
	}
	if err := l.Reset(ctx, "x", "k"); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("Reset err = %v", err)
	}

	called := false
	h := web.ClientIP(l.ByIP("x", 5, time.Minute)(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true })))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("POST", "/login", nil))
	if rec.Code != http.StatusServiceUnavailable || called {
		t.Fatalf("with Redis down: status %d, handler called %v; want 503 and not called", rec.Code, called)
	}
}

func request(remote, realIP string) *http.Request {
	r := httptest.NewRequest("POST", "/login", nil)
	r.RemoteAddr = remote
	if realIP != "" {
		r.Header.Set("X-Real-IP", realIP)
	}
	return r
}

func TestByIPMiddleware(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	calls := 0
	h := web.ClientIP(l.ByIP("login", 2, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		w.WriteHeader(204)
	})))

	for i := 0; i < 2; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, request("127.0.0.1:1000", "203.0.113.9"))
		if rec.Code != 204 {
			t.Fatalf("request %d: %d", i+1, rec.Code)
		}
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, request("127.0.0.1:1000", "203.0.113.9"))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("third request: %d, want 429", rec.Code)
	}
	secs, err := strconv.Atoi(rec.Header().Get("Retry-After"))
	if err != nil || secs < 1 || secs > 60 {
		t.Fatalf("Retry-After = %q", rec.Header().Get("Retry-After"))
	}
	if calls != 2 {
		t.Fatalf("the handler ran %d times", calls)
	}

	// Another visitor is not affected.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, request("127.0.0.1:1000", "198.51.100.7"))
	if rec.Code != 204 {
		t.Fatalf("another visitor: %d", rec.Code)
	}

	// A visitor cannot get a fresh allowance by sending their own header
	// from outside: only a loopback peer's header is believed.
	for i := 0; i < 3; i++ {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, request("192.0.2.50:1000", "1.2.3."+strconv.Itoa(i)))
	}
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("a forged X-Real-IP reset the limit: %d", rec.Code)
	}
}

func TestPeekDoesNotCount(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	for i := 0; i < 5; i++ {
		res, err := l.Peek(ctx, "fails", "k", 2)
		if err != nil || !res.Allowed || res.Remaining != 2 {
			t.Fatalf("Peek %d on an untouched key: %+v, %v", i, res, err)
		}
	}
	l.Allow(ctx, "fails", "k", 2, time.Minute)
	if res, _ := l.Peek(ctx, "fails", "k", 2); !res.Allowed || res.Remaining != 1 {
		t.Fatalf("after one event: %+v", res)
	}
	l.Allow(ctx, "fails", "k", 2, time.Minute)
	res, err := l.Peek(ctx, "fails", "k", 2)
	if err != nil || res.Allowed || res.RetryAfter <= 0 || res.RetryAfter > time.Minute {
		t.Fatalf("at the limit: %+v, %v", res, err)
	}
	c.Close()
	if _, err := l.Peek(ctx, "fails", "k", 2); !errors.Is(err, ratelimit.ErrUnavailable) {
		t.Fatalf("Peek with Redis down: %v", err)
	}
}

// Attempt checks and counts in one step, so many requests arriving at the
// same moment cannot all slip through before any of them is counted.
func TestAttemptReservesAtomically(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	b := ratelimit.Backoff{Free: 5, Base: 30 * time.Second, Max: time.Minute, Forget: time.Hour}
	var allowed int64
	var wg sync.WaitGroup
	for i := 0; i < 60; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			wait, err := l.Attempt(ctx, "login", "k", b)
			if err != nil {
				t.Error(err)
				return
			}
			if wait == 0 {
				atomic.AddInt64(&allowed, 1)
			}
		}()
	}
	wg.Wait()
	if allowed != 5 {
		t.Fatalf("%d of 60 simultaneous attempts were let through, want exactly 5", allowed)
	}
	wait, err := l.Attempt(ctx, "login", "k", b)
	if err != nil || wait <= 0 || wait > 30*time.Second {
		t.Fatalf("after the free attempts: wait %v, err %v", wait, err)
	}
	// A refused attempt does not lengthen the wait.
	if again, _ := l.Attempt(ctx, "login", "k", b); again > wait {
		t.Fatalf("a refused attempt extended the wait from %v to %v", wait, again)
	}
	if err := l.Reset(ctx, "login", "k"); err != nil {
		t.Fatal(err)
	}
	if wait, _ := l.Attempt(ctx, "login", "k", b); wait != 0 {
		t.Fatalf("after Reset: wait %v", wait)
	}
}

func TestAttemptDoublesAfterEachWait(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	b := ratelimit.Backoff{Free: 2, Base: 200 * time.Millisecond, Max: time.Second, Forget: time.Minute}
	l.Attempt(ctx, "x", "k", b)
	l.Attempt(ctx, "x", "k", b) // the second starts a 200ms wait
	first, _ := l.Attempt(ctx, "x", "k", b)
	if first <= 0 || first > 200*time.Millisecond {
		t.Fatalf("first wait = %v", first)
	}
	time.Sleep(250 * time.Millisecond)
	if wait, _ := l.Attempt(ctx, "x", "k", b); wait != 0 {
		t.Fatalf("an attempt after the wait passed was refused: %v", wait)
	}
	second, _ := l.Attempt(ctx, "x", "k", b)
	if second <= 200*time.Millisecond || second > 400*time.Millisecond {
		t.Fatalf("second wait = %v, want it doubled to about 400ms", second)
	}
}

func TestRefundGivesBackOneEvent(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	ctx := context.Background()
	l.Allow(ctx, "x", "k", 2, time.Minute)
	l.Allow(ctx, "x", "k", 2, time.Minute)
	if res, _ := l.Peek(ctx, "x", "k", 2); res.Allowed {
		t.Fatal("limit not reached")
	}
	if err := l.Refund(ctx, "x", "k"); err != nil {
		t.Fatal(err)
	}
	if res, _ := l.Peek(ctx, "x", "k", 2); !res.Allowed || res.Remaining != 1 {
		t.Fatalf("after one refund: %+v", res)
	}
	// Refunding more than was taken never goes below zero, and a refund on
	// a key that does not exist creates nothing.
	for i := 0; i < 5; i++ {
		l.Refund(ctx, "x", "k")
	}
	if res, _ := l.Peek(ctx, "x", "k", 2); res.Remaining != 2 {
		t.Fatalf("after extra refunds: %+v", res)
	}
	l.Refund(ctx, "x", "never-used")
	if n, _ := c.Exists(ctx, c.Key("rl", "x")).Result(); n != 0 {
		t.Fatal("a refund created a key")
	}
	if res, _ := l.Allow(ctx, "x", "never-used", 1, time.Minute); !res.Allowed {
		t.Fatal("a refund on an unused key left it over the limit")
	}
}

// One customer usually holds a whole /64 of IPv6 addresses. Counting each
// address separately would let them step around every per-client limit.
func TestIPKeyGroupsIPv6ByNetwork(t *testing.T) {
	same := []string{"2001:db8:1:2::1", "2001:db8:1:2::ffff", "2001:db8:1:2:aaaa:bbbb:cccc:dddd"}
	for _, ip := range same[1:] {
		if ratelimit.IPKey(ip) != ratelimit.IPKey(same[0]) {
			t.Errorf("%s and %s are in one /64 but got different keys", same[0], ip)
		}
	}
	if ratelimit.IPKey("2001:db8:1:3::1") == ratelimit.IPKey(same[0]) {
		t.Error("addresses in different /64 networks share a key")
	}
	if ratelimit.IPKey("203.0.113.9") != "203.0.113.9" || ratelimit.IPKey("203.0.113.9") == ratelimit.IPKey("203.0.113.10") {
		t.Error("IPv4 addresses must be counted one by one")
	}
	if ratelimit.IPKey("::ffff:203.0.113.9") != "203.0.113.9" {
		t.Errorf("an IPv4-mapped address: %q", ratelimit.IPKey("::ffff:203.0.113.9"))
	}
	for _, odd := range []string{"", "not-an-ip"} {
		if ratelimit.IPKey(odd) != odd {
			t.Errorf("IPKey(%q) = %q", odd, ratelimit.IPKey(odd))
		}
	}
}

func TestByIPCountsAnIPv6NetworkAsOneClient(t *testing.T) {
	c := keeltest.NewRedis(t)
	l := ratelimit.New(c)
	h := web.ClientIP(l.ByIP("signup", 2, time.Minute)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })))
	var last int
	for i := 0; i < 3; i++ {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, request("127.0.0.1:1000", "2001:db8:9:9::"+strconv.Itoa(i+1)))
		last = rec.Code
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("three addresses in one /64 were treated as three clients: %d", last)
	}
}
