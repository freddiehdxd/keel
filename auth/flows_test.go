package auth

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/ratelimit"
)

// sent is one call to the Notifier.
type sent struct {
	kind, to, token string
}

// inbox records what the flows asked to send.
type inbox struct {
	mu    sync.Mutex
	calls []sent
}

func (i *inbox) add(kind, to, token string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.calls = append(i.calls, sent{kind, to, token})
}
func (i *inbox) VerifySignUp(_ context.Context, to, token string)  { i.add("verify", to, token) }
func (i *inbox) AccountExists(_ context.Context, to string)        { i.add("exists", to, "") }
func (i *inbox) PasswordReset(_ context.Context, to, token string) { i.add("reset", to, token) }
func (i *inbox) PasswordChanged(_ context.Context, to string)      { i.add("changed", to, "") }
func (i *inbox) NewLogin(_ context.Context, to string, _ Meta, _ time.Time) {
	i.add("newlogin", to, "")
}
func (i *inbox) ConfirmEmailChange(_ context.Context, to, token string) {
	i.add("confirm-email", to, token)
}
func (i *inbox) EmailChanged(_ context.Context, to string) { i.add("email-changed", to, "") }
func (i *inbox) GoogleLinked(_ context.Context, to string) { i.add("google-linked", to, "") }
func (i *inbox) TwoFactorEnabled(_ context.Context, to string) {
	i.add("twofactor-enabled", to, "")
}
func (i *inbox) TwoFactorDisabled(_ context.Context, to string) {
	i.add("twofactor-disabled", to, "")
}
func (i *inbox) RecoveryCodesRegenerated(_ context.Context, to string) {
	i.add("recovery-regenerated", to, "")
}
func (i *inbox) RecoveryCodeUsed(_ context.Context, to string, left int) {
	i.add("recovery-used", to, fmt.Sprint(left))
}

// all returns every call so far.
func (i *inbox) all() []sent {
	i.mu.Lock()
	defer i.mu.Unlock()
	return append([]sent(nil), i.calls...)
}

// kinds lists the kinds of the calls so far, in order.
func (i *inbox) kinds() string {
	var ks []string
	for _, c := range i.all() {
		ks = append(ks, c.kind)
	}
	return strings.Join(ks, ",")
}

// last returns the newest call of a kind and fails the test if there is none.
func (i *inbox) last(t *testing.T, kind string) sent {
	t.Helper()
	calls := i.all()
	for n := len(calls) - 1; n >= 0; n-- {
		if calls[n].kind == kind {
			return calls[n]
		}
	}
	t.Fatalf("no %q email was sent (sent: %s)", kind, i.kinds())
	return sent{}
}

// world is a Service with everything behind it.
type world struct {
	t     *testing.T
	s     *Service
	mail  *inbox
	pool  *pgxpool.Pool
	redis *kredis.Client
	clock *time.Time
}

func newWorld(t *testing.T, opts ...func(*Options)) *world {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations)
	r := keeltest.NewRedis(t)
	now := time.Now().UTC().Truncate(time.Second)
	o := Options{Password: fastParams, Now: func() time.Time { return now }}
	w := &world{t: t, mail: &inbox{}, pool: pool, redis: r, clock: &now}
	o.Now = func() time.Time { return *w.clock }
	for _, f := range opts {
		f(&o)
	}
	w.s = New(pool, r, ratelimit.New(r), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)), o)
	return w
}

// advance moves the test clock forward.
func (w *world) advance(d time.Duration) { *w.clock = w.clock.Add(d) }

var meta = Meta{IP: "203.0.113.9", UserAgent: "TestBrowser/1.0"}

const goodPassword = "correct horse battery"

// signUp registers and verifies an account, and returns it logged out.
func (w *world) signUp(email string) {
	w.t.Helper()
	ctx := context.Background()
	if err := w.s.SignUp(ctx, email, meta); err != nil {
		w.t.Fatal(err)
	}
	if err := w.s.VerifySignUp(ctx, w.mail.last(w.t, "verify").token, goodPassword, meta); err != nil {
		w.t.Fatal(err)
	}
}

// login logs in and returns the result.
func (w *world) login(email string, m Meta) LoginResult {
	w.t.Helper()
	res, err := w.s.Login(context.Background(), email, goodPassword, m)
	if err != nil {
		w.t.Fatalf("login as %s: %v", email, err)
	}
	return res
}

func (w *world) count(query string, args ...any) int {
	w.t.Helper()
	var n int
	if err := w.pool.QueryRow(context.Background(), query, args...).Scan(&n); err != nil {
		w.t.Fatal(err)
	}
	return n
}

// ---- sign up and verification

func TestSignUpDoesNotRevealWhetherAnAddressHasAnAccount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("known@example.com")
	before := len(w.mail.all())

	errUnknown := w.s.SignUp(ctx, "new@example.com", meta)
	errKnown := w.s.SignUp(ctx, "known@example.com", meta)
	if errUnknown != nil || errKnown != nil {
		t.Fatalf("sign up returned %v for a new address and %v for a known one; both must be nil", errUnknown, errKnown)
	}
	calls := w.mail.all()[before:]
	if len(calls) != 2 || calls[0].kind != "verify" || calls[0].to != "new@example.com" || calls[1].kind != "exists" || calls[1].to != "known@example.com" {
		t.Fatalf("emails = %+v", calls)
	}
	// Nothing exists for the new address until its link is used.
	if n := w.count(`select count(*) from keel.users where email_normalized = 'new@example.com'`); n != 0 {
		t.Fatalf("a user row exists before verification")
	}
}

func TestSignUpValidatesInput(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.s.SignUp(ctx, "not-an-address", meta); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("err = %v", err)
	}
	if len(w.mail.all()) != 0 {
		t.Fatalf("emails were sent for invalid input: %s", w.mail.kinds())
	}
	// The password is chosen on the page the emailed link opens. A refused
	// password does not use the link up.
	if err := w.s.SignUp(ctx, "p@example.com", meta); err != nil {
		t.Fatal(err)
	}
	token := w.mail.last(t, "verify").token
	if err := w.s.VerifySignUp(ctx, token, "short", meta); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password at verification: %v", err)
	}
	if err := w.s.VerifySignUp(ctx, token, "p@example.com", meta); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("the address as password: %v", err)
	}
	if err := w.s.VerifySignUp(ctx, token, goodPassword, meta); err != nil {
		t.Fatalf("the link was used up by a refused password: %v", err)
	}
}

func TestSignUpIsCaseAndSpaceInsensitive(t *testing.T) {
	w := newWorld(t)
	w.signUp("  Person@Example.COM ")
	res := w.login("person@example.com", meta)
	if res.User.Email != "Person@Example.COM" {
		t.Fatalf("stored email = %q, want it as typed without the spaces", res.User.Email)
	}
	// The same address in another case is the same account.
	if err := w.s.SignUp(context.Background(), "PERSON@example.com", meta); err != nil {
		t.Fatal(err)
	}
	if w.mail.all()[len(w.mail.all())-1].kind != "exists" {
		t.Fatalf("a second account was started for the same address in another case: %s", w.mail.kinds())
	}
}

func TestTokensAreStoredHashed(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if err := w.s.SignUp(ctx, "p@example.com", meta); err != nil {
		t.Fatal(err)
	}
	token := w.mail.last(t, "verify").token
	if len(token) < 43 {
		t.Fatalf("token %q is shorter than 32 random bytes", token)
	}
	var dump string
	if err := w.pool.QueryRow(ctx, `select string_agg(t::text, ' ') from keel.auth_tokens t`).Scan(&dump); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(dump, token) {
		t.Fatal("the token is stored as it was sent; only its hash may be stored")
	}
	if strings.Contains(dump, goodPassword) {
		t.Fatal("the pending sign-up stores the password in the clear")
	}
}

// Someone who signs up with another person's address must gain nothing from
// it, whichever email the real owner ends up opening: the password is chosen
// by whoever opens the link, and only the owner of the mailbox can.
func TestWhoeverOpensTheLinkChoosesThePassword(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	// The attacker starts a sign-up for the victim's address.
	if err := w.s.SignUp(ctx, "victim@example.com", Meta{IP: "192.0.2.66"}); err != nil {
		t.Fatal(err)
	}
	attackerStarted := w.mail.last(t, "verify").token
	// The victim opens that very email and chooses a password.
	if err := w.s.VerifySignUp(ctx, attackerStarted, goodPassword, meta); err != nil {
		t.Fatal(err)
	}
	w.login("victim@example.com", Meta{IP: "198.51.100.1"})
	// Nothing the attacker knows logs in.
	for _, guess := range []string{"attacker's password!", "", "victim@example.com"} {
		if _, err := w.s.Login(ctx, "victim@example.com", guess, Meta{IP: "192.0.2.66"}); err != ErrInvalidCredentials {
			t.Fatalf("the attacker logged in with %q: %v", guess, err)
		}
	}
	// A sign-up holds no password, so there is nothing to pre-set.
	if n := w.count(`select count(*) from information_schema.columns where table_schema = 'keel' and table_name = 'auth_tokens' and column_name = 'password_hash'`); n != 0 {
		t.Fatal("pending sign-ups still have somewhere to store a password")
	}
	// A second link for the same address is dead once the account exists.
	w.s.SignUp(ctx, "other@example.com", meta)
	other := w.mail.last(t, "verify").token
	if err := w.s.VerifySignUp(ctx, other, goodPassword, meta); err != nil {
		t.Fatal(err)
	}
	if err := w.s.VerifySignUp(ctx, other, "another long password", meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a used link: %v", err)
	}
}

func TestVerifyLinkRules(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, bad := range []string{"", "nope", strings.Repeat("A", 43), strings.Repeat("x", 5000)} {
		if err := w.s.VerifySignUp(ctx, bad, goodPassword, meta); !errors.Is(err, ErrInvalidToken) {
			t.Errorf("VerifySignUp(%d chars) = %v", len(bad), err)
		}
	}

	// Expired after 24 hours.
	w.s.SignUp(ctx, "late@example.com", meta)
	late := w.mail.last(t, "verify").token
	w.advance(24*time.Hour + time.Minute)
	if err := w.s.VerifySignUp(ctx, late, goodPassword, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("an expired link worked: %v", err)
	}

	// Single use.
	w.s.SignUp(ctx, "once@example.com", meta)
	once := w.mail.last(t, "verify").token
	if err := w.s.VerifySignUp(ctx, once, goodPassword, meta); err != nil {
		t.Fatal(err)
	}
	if err := w.s.VerifySignUp(ctx, once, goodPassword, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a link worked twice: %v", err)
	}
}

func TestALinkUsedTwiceAtTheSameMomentWorksOnce(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.s.SignUp(ctx, "race@example.com", meta)
	token := w.mail.last(t, "verify").token
	var wg sync.WaitGroup
	results := make([]error, 8)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = w.s.VerifySignUp(ctx, token, goodPassword, meta)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrInvalidToken) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d of 8 simultaneous uses succeeded, want exactly 1", ok)
	}
	if n := w.count(`select count(*) from keel.users where email_normalized = 'race@example.com'`); n != 1 {
		t.Fatalf("%d user rows", n)
	}
}

func TestSignUpEmailsToOneAddressAreCapped(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for i := 0; i < 6; i++ {
		if err := w.s.SignUp(ctx, "flood@example.com", Meta{IP: fmt.Sprintf("198.51.100.%d", i)}); err != nil {
			t.Fatalf("sign up %d returned %v; the cap must be silent", i, err)
		}
	}
	if n := len(w.mail.all()); n != 3 {
		t.Fatalf("%d emails went to one address in an hour, want at most 3", n)
	}
}

// ---- login

func TestLoginSucceeds(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	res := w.login("P@Example.com ", meta)
	if res.SessionToken == "" || res.DeviceToken == "" || res.User == nil || res.User.Email != "p@example.com" || res.User.Role != RoleUser {
		t.Fatalf("res = %+v", res)
	}
	sess, user, err := w.s.Authenticate(context.Background(), res.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if user.ID != res.User.ID || sess.UserID != user.ID || sess.IP != meta.IP || sess.UserAgent != meta.UserAgent || !sess.AuthAt.Equal(*w.clock) {
		t.Fatalf("session = %+v", sess)
	}
	if !user.HasPassword || user.GoogleLinked || user.Suspended {
		t.Fatalf("user = %+v", user)
	}
	if n := w.count(`select count(*) from keel.security_events where type = 'login' and user_id = $1`, user.ID); n != 1 {
		t.Fatalf("%d login events", n)
	}
}

func TestWrongPasswordAndUnknownAddressLookTheSame(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("known@example.com")
	_, wrongPassword := w.s.Login(ctx, "known@example.com", "not the password!", meta)
	_, unknown := w.s.Login(ctx, "nobody@example.com", "not the password!", meta)
	_, malformed := w.s.Login(ctx, "not an address", "not the password!", meta)
	for name, err := range map[string]error{"wrong password": wrongPassword, "unknown address": unknown, "malformed address": malformed} {
		if err != ErrInvalidCredentials {
			t.Errorf("%s: err = %v, want exactly ErrInvalidCredentials", name, err)
		}
	}
}

func TestRepeatedFailuresSlowAnAttackerWithoutLockingOutTheOwner(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	attacker := Meta{IP: "192.0.2.66", UserAgent: "x"}
	for i := 0; i < 5; i++ {
		if _, err := w.s.Login(ctx, "p@example.com", "wrong password!!", attacker); err != ErrInvalidCredentials {
			t.Fatalf("failure %d: %v", i+1, err)
		}
	}
	// From the attacker's address even the right password is refused now.
	_, err := w.s.Login(ctx, "p@example.com", goodPassword, attacker)
	var tooMany *TooManyAttemptsError
	if !errors.As(err, &tooMany) || tooMany.RetryAfter <= 0 {
		t.Fatalf("after 5 failures: %v", err)
	}
	// The owner, somewhere else, is not affected.
	w.login("p@example.com", Meta{IP: "198.51.100.20", UserAgent: "y"})

	// An address with no account is slowed in exactly the same way.
	for i := 0; i < 5; i++ {
		w.s.Login(ctx, "nobody@example.com", "wrong password!!", attacker)
	}
	_, err = w.s.Login(ctx, "nobody@example.com", "wrong password!!", attacker)
	if !errors.As(err, &tooMany) {
		t.Fatalf("an unknown address is not slowed the same way: %v", err)
	}
}

func TestSpreadOutGuessingIsStoppedButTheOwnersBrowserStillGetsIn(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	owner := w.login("p@example.com", Meta{IP: "198.51.100.20", UserAgent: "owner"})
	if owner.DeviceToken == "" {
		t.Fatal("no device cookie was issued at the first login")
	}
	// Twenty failures, each from a different machine.
	for i := 0; i < 20; i++ {
		w.s.Login(ctx, "p@example.com", "wrong password!!", Meta{IP: fmt.Sprintf("192.0.2.%d", i+1)})
	}
	// A machine never seen before is refused even with the right password.
	_, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "192.0.2.200"})
	var tooMany *TooManyAttemptsError
	if !errors.As(err, &tooMany) {
		t.Fatalf("a new machine during the attack: %v", err)
	}
	// The owner's browser, which carries the device cookie, still gets in.
	res, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "198.51.100.99", UserAgent: "owner", Device: owner.DeviceToken})
	if err != nil {
		t.Fatalf("the owner was locked out of their own account: %v", err)
	}
	if res.DeviceToken != "" {
		t.Error("a known browser was given a new device cookie")
	}
	// Someone else's device cookie does not help.
	w.signUp("other@example.com")
	other := w.login("other@example.com", Meta{IP: "203.0.113.50"})
	if _, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "192.0.2.201", Device: other.DeviceToken}); !errors.As(err, &tooMany) {
		t.Fatalf("another account's device cookie bypassed the limit: %v", err)
	}
}

func TestNewLoginEmailOnlyForABrowserNotSeenBefore(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	first := w.login("p@example.com", meta)
	if strings.Contains(w.mail.kinds(), "newlogin") {
		t.Fatal("the very first login after signing up sent a 'new login' warning")
	}
	w.login("p@example.com", Meta{IP: meta.IP, UserAgent: meta.UserAgent, Device: first.DeviceToken})
	if strings.Contains(w.mail.kinds(), "newlogin") {
		t.Fatal("a login from a known browser sent a warning")
	}
	w.login("p@example.com", Meta{IP: "192.0.2.5", UserAgent: "Other/2"})
	if got := w.mail.last(t, "newlogin"); got.to != "p@example.com" {
		t.Fatalf("warning went to %q", got.to)
	}
}

func TestLoginReplacesAWeakerHash(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	var before string
	w.pool.QueryRow(ctx, `select password_hash from keel.users`).Scan(&before)

	stronger := New(w.pool, w.redis, ratelimit.New(w.redis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Password: PasswordParams{Memory: 128, Time: 1, Threads: 1, Concurrent: 2}})
	if _, err := stronger.Login(ctx, "p@example.com", goodPassword, meta); err != nil {
		t.Fatal(err)
	}
	var after string
	w.pool.QueryRow(ctx, `select password_hash from keel.users`).Scan(&after)
	if after == before || !strings.Contains(after, "m=128,") {
		t.Fatalf("hash was not upgraded: %s", after)
	}
	if _, err := stronger.Login(ctx, "p@example.com", goodPassword, Meta{IP: "198.51.100.3"}); err != nil {
		t.Fatalf("login with the upgraded hash: %v", err)
	}
}

func TestSuspendedAccount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	if _, err := w.pool.Exec(ctx, `update keel.users set suspended_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "198.51.100.3"}); !errors.Is(err, ErrSuspended) {
		t.Fatalf("right password: %v", err)
	}
	// A wrong password must not reveal the suspension.
	if _, err := w.s.Login(ctx, "p@example.com", "wrong password!!", Meta{IP: "198.51.100.4"}); err != ErrInvalidCredentials {
		t.Fatalf("wrong password: %v", err)
	}
	// Existing sessions stop working at once.
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a suspended account's session still works: %v", err)
	}
}

// ---- sessions

func TestSessionLifetimes(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)

	// Used every 10 days it stays alive past the idle limit...
	for i := 0; i < 5; i++ {
		w.advance(10 * 24 * time.Hour)
		if _, _, err := w.s.Authenticate(ctx, res.SessionToken); err != nil {
			t.Fatalf("day %d: %v", (i+1)*10, err)
		}
	}
	// ...but not past 60 days in total.
	w.advance(11 * 24 * time.Hour)
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a session outlived 60 days: %v", err)
	}

	// Unused for more than 14 days it ends.
	res = w.login("p@example.com", meta)
	w.advance(14*24*time.Hour + time.Minute)
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("an idle session survived: %v", err)
	}
}

func TestEachLoginGetsANewSessionAndLogoutEndsOnlyItsOwn(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	a := w.login("p@example.com", meta)
	b := w.login("p@example.com", Meta{IP: "198.51.100.3", UserAgent: "Other", Device: a.DeviceToken})
	if a.SessionToken == b.SessionToken {
		t.Fatal("two logins share a session token")
	}
	if err := w.s.Logout(ctx, a.SessionToken, meta); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, a.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a logged-out session still works: %v", err)
	}
	if _, _, err := w.s.Authenticate(ctx, b.SessionToken); err != nil {
		t.Fatalf("logging out one session ended another: %v", err)
	}
	if err := w.s.Logout(ctx, "garbage", meta); err != nil {
		t.Fatalf("logging out a session that does not exist: %v", err)
	}
}

func TestSessionListEndOneAndEndOthers(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	a := w.login("p@example.com", Meta{IP: "198.51.100.1", UserAgent: "Laptop"})
	w.advance(time.Minute)
	b := w.login("p@example.com", Meta{IP: "198.51.100.2", UserAgent: "Phone", Device: a.DeviceToken})
	w.advance(time.Minute)
	c := w.login("p@example.com", Meta{IP: "198.51.100.3", UserAgent: "Tablet", Device: a.DeviceToken})

	list, err := w.s.Sessions(ctx, a.User, b.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("%d sessions listed", len(list))
	}
	current := 0
	var phoneID, tabletID string
	for _, s := range list {
		if s.Current {
			current++
			if s.UserAgent != "Phone" {
				t.Errorf("the wrong session is marked current: %+v", s)
			}
		}
		switch s.UserAgent {
		case "Phone":
			phoneID = s.ID
		case "Tablet":
			tabletID = s.ID
		}
		if strings.Contains(s.ID, a.SessionToken) || strings.Contains(s.ID, b.SessionToken) || strings.Contains(s.ID, c.SessionToken) {
			t.Fatal("a session's public ID contains its secret token")
		}
	}
	if current != 1 || list[0].UserAgent != "Tablet" {
		t.Fatalf("current = %d, newest first = %q", current, list[0].UserAgent)
	}

	// Another account cannot end this account's session.
	w.signUp("other@example.com")
	other := w.login("other@example.com", Meta{IP: "203.0.113.50"})
	if err := w.s.EndSession(ctx, other.User, tabletID, meta); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, c.SessionToken); err != nil {
		t.Fatalf("another account ended this account's session: %v", err)
	}

	if err := w.s.EndSession(ctx, a.User, tabletID, meta); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, c.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("EndSession did not end it: %v", err)
	}
	_ = phoneID

	if err := w.s.EndOtherSessions(ctx, a.User, b.SessionToken, meta); err != nil {
		t.Fatal(err)
	}
	if _, _, err := w.s.Authenticate(ctx, a.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("EndOtherSessions left another session: %v", err)
	}
	if _, _, err := w.s.Authenticate(ctx, b.SessionToken); err != nil {
		t.Fatalf("EndOtherSessions ended the current session: %v", err)
	}
	if _, _, err := w.s.Authenticate(ctx, other.SessionToken); err != nil {
		t.Fatalf("EndOtherSessions touched another account: %v", err)
	}
}

func TestMalformedSessionTokensMeanLoggedOut(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	for _, bad := range []string{"", "x", "../../etc/passwd", strings.Repeat("A", 43), strings.Repeat("A", 100000), "has spaces and\nnewlines", "*", "sess:*", "\x00\x01"} {
		_, _, err := w.s.Authenticate(ctx, bad)
		if !errors.Is(err, ErrNoSession) {
			t.Errorf("Authenticate(%d chars) = %v, want ErrNoSession", len(bad), err)
		}
	}
}

func TestSessionsAreNotStoredUnderTheirToken(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	keys, err := w.redis.Keys(ctx, w.redis.Prefix()+":*").Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if strings.Contains(k, res.SessionToken) {
			t.Fatalf("a Redis key contains the session token: %s", k)
		}
		ttl, _ := w.redis.PTTL(ctx, k).Result()
		if ttl <= 0 {
			t.Errorf("key %s has no expiry", k)
		}
	}
}

func TestRedisDownMeansUnavailableNotLoggedInOrOut(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	w.redis.Close()
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Authenticate with Redis down: %v", err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "198.51.100.9"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Login with Redis down: %v", err)
	}
}

// ---- password reset

func TestPasswordReset(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	old := w.login("p@example.com", meta)
	before := len(w.mail.all())

	if err := w.s.RequestPasswordReset(ctx, "nobody@example.com", meta); err != nil {
		t.Fatalf("reset for an unknown address returned %v; it must be nil", err)
	}
	if err := w.s.RequestPasswordReset(ctx, "not an address", meta); err != nil {
		t.Fatalf("reset for a malformed address returned %v; it must be nil", err)
	}
	if n := len(w.mail.all()) - before; n != 0 {
		t.Fatalf("%d emails were sent for addresses without an account", n)
	}
	if err := w.s.RequestPasswordReset(ctx, " P@EXAMPLE.com", meta); err != nil {
		t.Fatal(err)
	}
	token := w.mail.last(t, "reset").token

	if err := w.s.ResetPassword(ctx, token, "short", meta); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak new password: %v", err)
	}
	// A refused password must not use the link up.
	if err := w.s.ResetPassword(ctx, token, "a brand new password", meta); err != nil {
		t.Fatalf("the link was used up by the refused attempt: %v", err)
	}
	if err := w.s.ResetPassword(ctx, token, "another new password", meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a reset link worked twice: %v", err)
	}
	if _, _, err := w.s.Authenticate(ctx, old.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a session survived a password reset: %v", err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: "198.51.100.8"}); err != ErrInvalidCredentials {
		t.Fatalf("the old password still works: %v", err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", "a brand new password", Meta{IP: "198.51.100.9"}); err != nil {
		t.Fatalf("the new password does not work: %v", err)
	}
	if w.mail.last(t, "changed").to != "p@example.com" {
		t.Fatal("the owner was not told the password changed")
	}
}

func TestResetLinkExpiresAfterAnHour(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	token := w.mail.last(t, "reset").token
	w.advance(time.Hour + time.Minute)
	if err := w.s.ResetPassword(ctx, token, "a brand new password", meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestResetClearsTheLoginBackoffForItsOwner(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	for i := 0; i < 20; i++ {
		w.s.Login(ctx, "p@example.com", "wrong password!!", Meta{IP: fmt.Sprintf("192.0.2.%d", i+1)})
	}
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	if err := w.s.ResetPassword(ctx, w.mail.last(t, "reset").token, "a brand new password", meta); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", "a brand new password", Meta{IP: "198.51.100.77"}); err != nil {
		t.Fatalf("after a reset the owner is still locked out: %v", err)
	}
}

func TestResetEmailsToOneAddressAreCapped(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	before := len(w.mail.all())
	for i := 0; i < 6; i++ {
		if err := w.s.RequestPasswordReset(ctx, "p@example.com", Meta{IP: fmt.Sprintf("198.51.100.%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(w.mail.all()) - before; n != 3 {
		t.Fatalf("%d reset emails in an hour, want at most 3", n)
	}
}

// ---- sensitive actions

func TestSensitiveActionsNeedARecentLogin(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	w.advance(11 * time.Minute)

	if _, err := w.s.ChangePassword(ctx, res.SessionToken, "a brand new password", meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Fatalf("ChangePassword with an old login: %v", err)
	}
	if err := w.s.RequestEmailChange(ctx, res.SessionToken, "new@example.com", meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Fatalf("RequestEmailChange with an old login: %v", err)
	}
	if err := w.s.DeleteAccount(ctx, res.SessionToken, meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Fatalf("DeleteAccount with an old login: %v", err)
	}

	if _, err := w.s.ConfirmIdentity(ctx, res.SessionToken, "wrong password!!", meta); err != ErrInvalidCredentials {
		t.Fatalf("ConfirmIdentity with a wrong password: %v", err)
	}
	fresh, err := w.s.ConfirmIdentity(ctx, res.SessionToken, goodPassword, meta)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == res.SessionToken {
		t.Fatal("confirming did not issue a new session ID")
	}
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the old session ID still works after confirming: %v", err)
	}
	if _, err := w.s.ChangePassword(ctx, fresh, "a brand new password", meta); err != nil {
		t.Fatalf("ChangePassword after confirming: %v", err)
	}
}

func TestConfirmIdentityIsRateLimitedLikeLogin(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	for i := 0; i < 5; i++ {
		w.s.ConfirmIdentity(ctx, res.SessionToken, "wrong password!!", meta)
	}
	_, err := w.s.ConfirmIdentity(ctx, res.SessionToken, goodPassword, meta)
	var tooMany *TooManyAttemptsError
	if !errors.As(err, &tooMany) {
		t.Fatalf("a stolen session can guess the password without limit: %v", err)
	}
}

func TestChangePassword(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	first := w.login("p@example.com", meta)
	other := w.login("p@example.com", Meta{IP: "198.51.100.2", UserAgent: "Phone", Device: first.DeviceToken})

	if _, err := w.s.ChangePassword(ctx, first.SessionToken, "short", meta); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password: %v", err)
	}
	fresh, err := w.s.ChangePassword(ctx, first.SessionToken, "a brand new password", meta)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == "" || fresh == first.SessionToken {
		t.Fatal("changing the password did not issue a new session ID")
	}
	for name, token := range map[string]string{"the old ID": first.SessionToken, "another session": other.SessionToken} {
		if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
			t.Errorf("%s still works after a password change: %v", name, err)
		}
	}
	if _, _, err := w.s.Authenticate(ctx, fresh); err != nil {
		t.Fatalf("the new session ID does not work: %v", err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", "a brand new password", Meta{IP: "198.51.100.9", Device: first.DeviceToken}); err != nil {
		t.Fatal(err)
	}
	if w.mail.last(t, "changed").to != "p@example.com" {
		t.Fatal("the owner was not told")
	}
}

func TestChangeEmail(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("old@example.com")
	w.signUp("taken@example.com")
	res := w.login("old@example.com", meta)

	if err := w.s.RequestEmailChange(ctx, res.SessionToken, "not an address", meta); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("malformed: %v", err)
	}
	// An address that belongs to someone else: same answer, and the owner of
	// that address is told instead of being sent a working link.
	if err := w.s.RequestEmailChange(ctx, res.SessionToken, "Taken@example.com", meta); err != nil {
		t.Fatalf("taken address returned %v; it must look the same as a free one", err)
	}
	if got := w.mail.all()[len(w.mail.all())-1]; got.kind != "exists" || got.to != "taken@example.com" {
		t.Fatalf("for a taken address: %+v", got)
	}

	if err := w.s.RequestEmailChange(ctx, res.SessionToken, "New@Example.com", meta); err != nil {
		t.Fatal(err)
	}
	link := w.mail.last(t, "confirm-email")
	if link.to != "New@Example.com" {
		t.Fatalf("confirmation went to %q, want the new address", link.to)
	}
	// Nothing changes until the new address confirms.
	if _, user, _ := w.s.Authenticate(ctx, res.SessionToken); user.Email != "old@example.com" {
		t.Fatalf("email changed before confirmation: %q", user.Email)
	}
	if err := w.s.ConfirmEmailChange(ctx, res.SessionToken, link.token, meta); err != nil {
		t.Fatal(err)
	}
	if err := w.s.ConfirmEmailChange(ctx, res.SessionToken, link.token, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("the link worked twice: %v", err)
	}
	if _, user, _ := w.s.Authenticate(ctx, res.SessionToken); user.Email != "New@Example.com" {
		t.Fatalf("email after confirmation: %q", user.Email)
	}
	if w.mail.last(t, "email-changed").to != "old@example.com" {
		t.Fatal("the old address was not told")
	}
	if _, err := w.s.Login(ctx, "old@example.com", goodPassword, Meta{IP: "198.51.100.5"}); err != ErrInvalidCredentials {
		t.Fatalf("the old address still logs in: %v", err)
	}
	w.login("new@example.com", Meta{IP: "198.51.100.6", Device: res.DeviceToken})
}

func TestEmailChangeLinkFailsIfTheAddressWasTakenMeanwhile(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("a@example.com")
	res := w.login("a@example.com", meta)
	w.s.RequestEmailChange(ctx, res.SessionToken, "wanted@example.com", meta)
	link := w.mail.last(t, "confirm-email").token
	w.signUp("wanted@example.com")
	if err := w.s.ConfirmEmailChange(ctx, res.SessionToken, link, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("err = %v", err)
	}
}

func TestDeleteAccount(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	w.signUp("keep@example.com")
	res := w.login("p@example.com", meta)
	second := w.login("p@example.com", Meta{IP: "198.51.100.2", Device: res.DeviceToken})

	if _, err := w.pool.Exec(ctx, `create table notes (id serial primary key, user_id bigint not null, body text)`); err != nil {
		t.Fatal(err)
	}
	w.pool.Exec(ctx, `insert into notes (user_id, body) values ($1, 'mine')`, res.User.ID)
	var hookSaw int64
	w.s.OnDelete(func(ctx context.Context, tx pgx.Tx, userID int64) error {
		hookSaw = userID
		_, err := tx.Exec(ctx, `delete from notes where user_id = $1`, userID)
		return err
	})

	if err := w.s.DeleteAccount(ctx, res.SessionToken, meta); err != nil {
		t.Fatal(err)
	}
	if hookSaw != res.User.ID {
		t.Fatalf("the site's hook saw user %d", hookSaw)
	}
	if n := w.count(`select count(*) from notes`); n != 0 {
		t.Fatal("the site's data was not removed")
	}
	if n := w.count(`select count(*) from keel.users where email_normalized = 'p@example.com'`); n != 0 {
		t.Fatal("the user row is still there")
	}
	if n := w.count(`select count(*) from keel.users`); n != 1 {
		t.Fatalf("%d users left, want the other account untouched", n)
	}
	for _, token := range []string{res.SessionToken, second.SessionToken} {
		if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
			t.Fatalf("a deleted account's session still works: %v", err)
		}
	}
	// The event log keeps its rows, without the user.
	if n := w.count(`select count(*) from keel.security_events where type = 'account_deleted' and user_id is null`); n != 1 {
		t.Fatalf("%d account_deleted events", n)
	}
	// The address is free again.
	w.signUp("p@example.com")
}

func TestDeleteIsUndoneIfTheSitesHookFails(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	w.s.OnDelete(func(context.Context, pgx.Tx, int64) error { return errors.New("order history must be kept") })
	if err := w.s.DeleteAccount(ctx, res.SessionToken, meta); err == nil {
		t.Fatal("the account was deleted although the site's hook refused")
	}
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); err != nil {
		t.Fatalf("after a failed delete the session is gone: %v", err)
	}
}

// ---- the event log

func TestSecurityEventsRecordTheFlowsWithoutSecrets(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	w.s.Login(ctx, "p@example.com", "wrong password!!", meta)
	res := w.login("p@example.com", meta)
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	resetToken := w.mail.last(t, "reset").token
	fresh, _ := w.s.ChangePassword(ctx, res.SessionToken, "a brand new password", meta)
	w.s.RequestEmailChange(ctx, fresh, "new@example.com", meta)
	w.s.Logout(ctx, fresh, meta)

	rows, err := w.pool.Query(ctx, `select type, coalesce(ip, ''), coalesce(user_agent, ''), detail::text from keel.security_events order by id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var types []string
	var dump strings.Builder
	for rows.Next() {
		var typ, ip, ua, detail string
		if err := rows.Scan(&typ, &ip, &ua, &detail); err != nil {
			t.Fatal(err)
		}
		types = append(types, typ)
		dump.WriteString(typ + " " + ip + " " + ua + " " + detail + "\n")
	}
	got := strings.Join(types, ",")
	for _, want := range []string{"signup_requested", "signup_verified", "login_failed", "login", "password_reset_requested", "password_changed", "email_change_requested", "logout"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q event (have %s)", want, got)
		}
	}
	for _, secret := range []string{goodPassword, "wrong password!!", "a brand new password", resetToken, res.SessionToken, fresh, res.DeviceToken, w.mail.last(t, "verify").token} {
		if secret != "" && strings.Contains(dump.String(), secret) {
			t.Fatalf("a secret is in the event log:\n%s", dump.String())
		}
	}
	if !strings.Contains(dump.String(), meta.IP) || !strings.Contains(dump.String(), meta.UserAgent) {
		t.Fatalf("events lack the IP or user agent:\n%s", dump.String())
	}
}

func TestVeryLongUserAgentIsTruncated(t *testing.T) {
	w := newWorld(t)
	w.signUp("p@example.com")
	w.login("p@example.com", Meta{IP: "198.51.100.1", UserAgent: strings.Repeat("A", 5000)})
	if n := w.count(`select max(length(user_agent)) from keel.security_events`); n > 300 {
		t.Fatalf("a %d-character user agent was stored", n)
	}
}

func TestCreateVerifiedUser(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	u, err := w.s.CreateVerifiedUser(ctx, " Admin@Example.com ", goodPassword, RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	if u.Email != "Admin@Example.com" || u.Role != RoleAdmin || !u.HasPassword {
		t.Fatalf("user = %+v", u)
	}
	res := w.login("admin@example.com", meta)
	if res.User.Role != RoleAdmin {
		t.Fatalf("role after login = %q", res.User.Role)
	}
	// Running a seed twice must not fail or change the password.
	again, err := w.s.CreateVerifiedUser(ctx, "admin@example.com", "a different password", RoleUser)
	if err != nil || again.ID != u.ID || again.Role != RoleAdmin {
		t.Fatalf("second call: %+v, %v", again, err)
	}
	if _, err := w.s.Login(ctx, "admin@example.com", "a different password", Meta{IP: "198.51.100.2"}); err != ErrInvalidCredentials {
		t.Fatalf("a second call changed the password: %v", err)
	}
	if _, err := w.s.CreateVerifiedUser(ctx, "x@example.com", "short", RoleUser); !errors.Is(err, ErrWeakPassword) {
		t.Fatalf("weak password: %v", err)
	}
	if _, err := w.s.CreateVerifiedUser(ctx, "not an address", goodPassword, RoleUser); !errors.Is(err, ErrInvalidEmail) {
		t.Fatalf("bad address: %v", err)
	}
	if _, err := w.s.CreateVerifiedUser(ctx, "y@example.com", goodPassword, Role("root")); err == nil {
		t.Fatal("an unknown role was accepted")
	}
	if len(w.mail.all()) != 0 {
		t.Fatalf("creating a user directly sent email: %s", w.mail.kinds())
	}
}

// ---- findings from the phase 2 review

// An attacker who knows the password asks to move the account to their own
// address. The owner resets the password. The attacker's link must be dead.
func TestPendingEmailChangeDiesWithAPasswordReset(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("victim@example.com")
	attacker := w.login("victim@example.com", Meta{IP: "192.0.2.66"})
	if err := w.s.RequestEmailChange(ctx, attacker.SessionToken, "attacker@evil.example", Meta{IP: "192.0.2.66"}); err != nil {
		t.Fatal(err)
	}
	link := w.mail.last(t, "confirm-email").token

	w.s.RequestPasswordReset(ctx, "victim@example.com", meta)
	if err := w.s.ResetPassword(ctx, w.mail.last(t, "reset").token, "the owner's new password", meta); err != nil {
		t.Fatal(err)
	}
	owner, err := w.s.Login(ctx, "victim@example.com", "the owner's new password", meta)
	if err != nil {
		t.Fatal(err)
	}
	// Even presented with the owner's own live session, the old link fails.
	if err := w.s.ConfirmEmailChange(ctx, owner.SessionToken, link, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("an email-change link survived a password reset: %v", err)
	}
	if _, user, _ := w.s.Authenticate(ctx, owner.SessionToken); user.Email != "victim@example.com" {
		t.Fatalf("the account's address is now %q", user.Email)
	}
}

func TestPendingLinksDieWithAPasswordChange(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	w.s.RequestEmailChange(ctx, res.SessionToken, "new@example.com", meta)
	emailLink := w.mail.last(t, "confirm-email").token
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	resetLink := w.mail.last(t, "reset").token

	fresh, err := w.s.ChangePassword(ctx, res.SessionToken, "a brand new password", meta)
	if err != nil {
		t.Fatal(err)
	}
	if err := w.s.ConfirmEmailChange(ctx, fresh, emailLink, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("an email-change link survived a password change: %v", err)
	}
	if err := w.s.ResetPassword(ctx, resetLink, "yet another password", meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a reset link survived a password change: %v", err)
	}
}

func TestEmailChangeLinkNeedsTheAccountsOwnSession(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	w.signUp("other@example.com")
	res := w.login("p@example.com", meta)
	other := w.login("other@example.com", Meta{IP: "198.51.100.7"})
	w.s.RequestEmailChange(ctx, res.SessionToken, "new@example.com", meta)
	link := w.mail.last(t, "confirm-email").token

	if err := w.s.ConfirmEmailChange(ctx, "", link, meta); !errors.Is(err, ErrNoSession) {
		t.Fatalf("with nobody logged in: %v", err)
	}
	if err := w.s.ConfirmEmailChange(ctx, other.SessionToken, link, meta); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("with another account logged in: %v", err)
	}
	// Neither attempt used the link up.
	if err := w.s.ConfirmEmailChange(ctx, res.SessionToken, link, meta); err != nil {
		t.Fatalf("the account's own session: %v", err)
	}
}

// Many wrong guesses arriving at the same moment must not all be checked
// before the first one is counted.
func TestSimultaneousGuessesCannotOutrunTheLimits(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	var mu sync.Mutex
	checks := 0
	w.s.hasher.onStart = func() { mu.Lock(); checks++; mu.Unlock() }
	run := func(n int, m func(i int) Meta) int {
		mu.Lock()
		checks = 0
		mu.Unlock()
		var wg sync.WaitGroup
		for i := 0; i < n; i++ {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				w.s.Login(ctx, "p@example.com", "the wrong password", m(i))
			}(i)
		}
		wg.Wait()
		mu.Lock()
		defer mu.Unlock()
		return checks
	}

	// One client, 60 guesses at once: only the free attempts are checked.
	if got := run(60, func(int) Meta { return Meta{IP: "192.0.2.66"} }); got > 5 {
		t.Fatalf("%d passwords were checked for one client in one burst; the limit is 5", got)
	}
	// 200 clients, one guess each, at once: the per-address cap holds.
	if got := run(200, func(i int) Meta { return Meta{IP: fmt.Sprintf("198.18.%d.%d", i/250, i%250+1)} }); got > addressFailureLimit {
		t.Fatalf("%d passwords were checked across 200 clients in one burst; the cap is %d an hour", got, addressFailureLimit)
	}
	// The same holds for the "confirm it is you" step on a stolen session.
	w2 := newWorld(t)
	w2.signUp("q@example.com")
	res := w2.login("q@example.com", meta)
	n := 0
	w2.s.hasher.onStart = func() { mu.Lock(); n++; mu.Unlock() }
	var wg sync.WaitGroup
	for i := 0; i < 40; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w2.s.ConfirmIdentity(ctx, res.SessionToken, "the wrong password", meta)
		}()
	}
	wg.Wait()
	if n > 5 {
		t.Fatalf("%d passwords were checked on the confirm step in one burst", n)
	}
}

// A successful login must not be counted against the address.
func TestSuccessfulLoginsDoNotUseUpTheAddressAllowance(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	for i := 0; i < 30; i++ {
		if _, err := w.s.Login(ctx, "p@example.com", goodPassword, Meta{IP: fmt.Sprintf("198.51.100.%d", i+1)}); err != nil {
			t.Fatalf("login %d from a new browser: %v", i+1, err)
		}
	}
}

func TestOddUserAgentsDoNotSilenceTheEventLog(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	odd := []string{
		"Mozilla \xff\xfe broken",               // not valid UTF-8
		strings.Repeat("a", 299) + "é" + "tail", // a two-byte letter straddling the cut
		"has a NUL \x00 in it",
		strings.Repeat("日本語", 400),
	}
	for i, ua := range odd {
		email := fmt.Sprintf("p%d@example.com", i)
		m := Meta{IP: "198.51.100.1", UserAgent: ua}
		if err := w.s.SignUp(ctx, email, m); err != nil {
			t.Fatalf("user agent %d: sign up: %v", i, err)
		}
		if err := w.s.VerifySignUp(ctx, w.mail.last(t, "verify").token, goodPassword, m); err != nil {
			t.Fatalf("user agent %d: verification failed because of the user agent: %v", i, err)
		}
		w.s.Login(ctx, email, "the wrong password", m)
		res, err := w.s.Login(ctx, email, goodPassword, m)
		if err != nil {
			t.Fatalf("user agent %d: login: %v", i, err)
		}
		for _, typ := range []string{"signup_verified", "login_failed", "login"} {
			if n := w.count(`select count(*) from keel.security_events where type = $1 and user_id = $2`, typ, res.User.ID); n != 1 {
				t.Errorf("user agent %d: %d %q events, want 1", i, n, typ)
			}
		}
		if _, _, err := w.s.Authenticate(ctx, res.SessionToken); err != nil {
			t.Errorf("user agent %d: the session is unusable: %v", i, err)
		}
	}
	if n := w.count(`select coalesce(max(char_length(user_agent)), 0) from keel.security_events`); n > 300 {
		t.Fatalf("a %d-character user agent was stored", n)
	}
}

// If Redis is unreachable at the moment of a reset, the old sessions cannot
// be deleted. They must still stop working.
func TestResetEndsSessionsEvenWhenRedisFails(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	stolen := w.login("p@example.com", Meta{IP: "192.0.2.66"})
	w.advance(time.Minute)
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	token := w.mail.last(t, "reset").token

	// A second service on the same database whose Redis is gone.
	deadRedis := keeltest.NewRedis(t)
	deadRedis.Close()
	broken := New(w.pool, deadRedis, ratelimit.New(deadRedis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Password: fastParams, Now: func() time.Time { return *w.clock }})
	w.advance(time.Minute)
	if err := broken.ResetPassword(ctx, token, "the owner's new password", meta); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("reset with Redis down: %v", err)
	}
	// The password did change...
	if n := w.count(`select count(*) from keel.auth_tokens where purpose = 'reset' and used_at is null`); n != 0 {
		t.Fatal("the link was not spent")
	}
	// ...so the session from before must be dead, although Redis still has it.
	w.advance(time.Minute)
	if _, _, err := w.s.Authenticate(ctx, stolen.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("a session from before the reset still works: %v", err)
	}
	if _, err := w.s.Login(ctx, "p@example.com", "the owner's new password", meta); err != nil {
		t.Fatalf("login with the new password: %v", err)
	}
}

func TestDeviceCookiesDieWithAPasswordResetAndChange(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	attacker := w.login("p@example.com", Meta{IP: "192.0.2.66"})
	if attacker.DeviceToken == "" {
		t.Fatal("no device cookie")
	}
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	if err := w.s.ResetPassword(ctx, w.mail.last(t, "reset").token, "the owner's new password", meta); err != nil {
		t.Fatal(err)
	}
	if n := w.count(`select count(*) from keel.devices`); n != 0 {
		t.Fatalf("%d device cookies survived a password reset", n)
	}
	// With the cap reached, the attacker's old device cookie no longer helps.
	for i := 0; i < addressFailureLimit; i++ {
		w.s.Login(ctx, "p@example.com", "the wrong password", Meta{IP: fmt.Sprintf("192.0.2.%d", i+100)})
	}
	_, err := w.s.Login(ctx, "p@example.com", "the owner's new password", Meta{IP: "192.0.2.250", Device: attacker.DeviceToken})
	var tooMany *TooManyAttemptsError
	if !errors.As(err, &tooMany) {
		t.Fatalf("a device cookie from before the reset still bypasses the cap: %v", err)
	}

	// Changing the password keeps only the browser that made the change.
	w2 := newWorld(t)
	w2.signUp("q@example.com")
	mine := w2.login("q@example.com", meta)
	w2.login("q@example.com", Meta{IP: "192.0.2.66"}) // a second browser
	if _, err := w2.s.ChangePassword(ctx, mine.SessionToken, "a brand new password", Meta{IP: meta.IP, Device: mine.DeviceToken}); err != nil {
		t.Fatal(err)
	}
	if n := w2.count(`select count(*) from keel.devices`); n != 1 {
		t.Fatalf("%d device cookies after a password change, want only the current browser's", n)
	}
	if again := w2.login2("q@example.com", "a brand new password", Meta{IP: meta.IP, Device: mine.DeviceToken}); again.DeviceToken != "" {
		t.Fatal("the browser that changed the password is no longer recognised")
	}
}

// login2 logs in with a given password.
func (w *world) login2(email, password string, m Meta) LoginResult {
	w.t.Helper()
	res, err := w.s.Login(context.Background(), email, password, m)
	if err != nil {
		w.t.Fatalf("login as %s: %v", email, err)
	}
	return res
}

func TestLogoutAndSessionEventsCarryTheRequest(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	a := w.login("p@example.com", meta)
	b := w.login("p@example.com", Meta{IP: "198.51.100.2", Device: a.DeviceToken})
	list, _ := w.s.Sessions(ctx, a.User, a.SessionToken)
	var other string
	for _, s := range list {
		if !s.Current {
			other = s.ID
		}
	}
	m := Meta{IP: "203.0.113.77", UserAgent: "Auditor/1"}
	w.s.EndSession(ctx, a.User, other, m)
	w.s.EndOtherSessions(ctx, a.User, a.SessionToken, m)
	w.s.Logout(ctx, a.SessionToken, m)
	_ = b
	for _, typ := range []string{"session_ended", "sessions_ended", "logout"} {
		if n := w.count(`select count(*) from keel.security_events where type = $1 and ip = '203.0.113.77' and user_agent = 'Auditor/1'`, typ); n != 1 {
			t.Errorf("%d %q events carry the request's IP and user agent, want 1", n, typ)
		}
	}
}

func TestResetAndEmailChangeLinksWorkOnceUnderARace(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	w.s.RequestPasswordReset(ctx, "p@example.com", meta)
	token := w.mail.last(t, "reset").token
	var wg sync.WaitGroup
	results := make([]error, 6)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			results[i] = w.s.ResetPassword(ctx, token, fmt.Sprintf("new password number %d", i), meta)
		}(i)
	}
	wg.Wait()
	ok := 0
	for _, err := range results {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrInvalidToken) {
			t.Errorf("unexpected error: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d of 6 simultaneous resets succeeded, want exactly 1", ok)
	}
}

func TestImportedPasswordLogin(t *testing.T) {
	const email = "import@example.com"
	ctx := context.Background()
	calls := 0
	w := newWorld(t, func(o *Options) {
		o.VerifyLegacyPassword = func(_ context.Context, encoded, password string) bool {
			calls++
			return encoded == "example" && password == goodPassword
		}
	})
	w.signUp(email)
	if _, err := w.pool.Exec(ctx, `update keel.users set password_hash='$legacy$example' where email=$1`, email); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.Login(ctx, email, "wrong", meta); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("incorrect password: %v", err)
	}
	if w.count(`select count(*) from keel.users where password_hash='$legacy$example'`) != 1 {
		t.Fatal("changed after failure")
	}
	if res := w.login(email, Meta{IP: "203.0.113.10"}); res.SessionToken == "" {
		t.Fatal("no session")
	}
	if w.count(`select count(*) from keel.users where password_hash like '$argon2id$%'`) != 1 {
		t.Fatal("no upgrade")
	}
	w.login(email, meta)
	if calls != 2 {
		t.Fatalf("got %d legacy checks, want two", calls)
	}
}

func TestImportedPasswordRequiresVerifier(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	if ok, _, _ := w.s.verifyLoginPassword(ctx, "$legacy$example", goodPassword); ok {
		t.Fatal("accepted an imported password by default")
	}
}

func TestConcurrentPasswordChangeWinsOverUpgrade(t *testing.T) {
	ctx := context.Background()
	const email = "race@example.com"
	var w *world
	w = newWorld(t, func(o *Options) {
		o.VerifyLegacyPassword = func(context.Context, string, string) bool {
			if _, err := w.pool.Exec(ctx, `update keel.users set password_hash=null where email=$1`, email); err != nil {
				t.Fatal(err)
			}
			return true
		}
	})
	w.signUp(email)
	if _, err := w.pool.Exec(ctx, `update keel.users set password_hash='$legacy$example' where email=$1`, email); err != nil {
		t.Fatal(err)
	}
	res, err := w.s.Login(ctx, email, goodPassword, meta)
	if !errors.Is(err, ErrInvalidCredentials) || res.SessionToken != "" || res.PendingToken != "" {
		t.Fatalf("stale login: %v", err)
	}
	if w.count(`select count(*) from keel.users where password_hash is null`) != 1 {
		t.Fatal("overwrote a newer credential")
	}
}
