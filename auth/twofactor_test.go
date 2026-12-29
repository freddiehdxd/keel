package auth

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/ratelimit"
)

// testKey is the key two-factor secrets are sealed with in tests.
var testKey = bytes.Repeat([]byte{9}, 32)

// withKey gives the test site the key two-factor needs.
func withKey(o *Options) { o.SecretKey = testKey }

// codeAt returns the code the authenticator app would show offset steps
// from the test clock's now.
func (w *world) codeAt(secret string, offset int) string {
	w.t.Helper()
	code, err := TOTPCode(secret, w.clock.Add(time.Duration(offset)*totpPeriod))
	if err != nil {
		w.t.Fatal(err)
	}
	return code
}

// enable switches two-factor on for the session and returns the secret, the
// session's new token and the recovery codes. It then moves the clock one
// step on, because the code that confirmed the set-up cannot be used again.
func (w *world) enable(session string) (secret, fresh string, codes []string) {
	w.t.Helper()
	ctx := context.Background()
	setup, err := w.s.SetUpTwoFactor(ctx, session, meta)
	if err != nil {
		w.t.Fatalf("set up two-factor: %v", err)
	}
	fresh, codes, err = w.s.ConfirmTwoFactor(ctx, session, w.codeAt(setup.Secret, 0), meta)
	if err != nil {
		w.t.Fatalf("confirm two-factor: %v", err)
	}
	w.advance(totpPeriod)
	return setup.Secret, fresh, codes
}

// member signs up an address, logs in and switches two-factor on.
func (w *world) member(email string) (secret, session string, codes []string) {
	w.t.Helper()
	w.signUp(email)
	return w.enable(w.login(email, meta).SessionToken)
}

// firstStep logs in with the password and expects to be asked for a code.
func (w *world) firstStep(email string, m Meta) string {
	w.t.Helper()
	res, err := w.s.Login(context.Background(), email, goodPassword, m)
	if err != nil {
		w.t.Fatalf("first step for %s: %v", email, err)
	}
	if res.PendingToken == "" || res.SessionToken != "" || res.User != nil {
		w.t.Fatalf("first step for a two-factor account returned %+v", res)
	}
	return res.PendingToken
}

// redisKeys counts the Redis keys of one kind.
func (w *world) redisKeys(kind string) int {
	w.t.Helper()
	keys, err := w.redis.Keys(context.Background(), w.redis.Key(kind, "*")).Result()
	if err != nil {
		w.t.Fatal(err)
	}
	return len(keys)
}

// events counts the security events of a type.
func (w *world) events(typ string) int {
	return w.count(`select count(*) from keel.security_events where type = $1`, typ)
}

func TestWithoutTheKeyTwoFactorIsOffAndNothingElseChanges(t *testing.T) {
	w := newWorld(t)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	if res.SessionToken == "" || res.PendingToken != "" {
		t.Fatalf("login = %+v", res)
	}
	if w.s.TwoFactorAvailable() {
		t.Fatal("two-factor is available without a key")
	}
	if _, err := w.s.SetUpTwoFactor(ctx, res.SessionToken, meta); !errors.Is(err, ErrTwoFactorUnavailable) {
		t.Fatalf("SetUpTwoFactor without a key: %v", err)
	}
	if _, _, err := w.s.ConfirmTwoFactor(ctx, res.SessionToken, "123456", meta); !errors.Is(err, ErrTwoFactorUnavailable) {
		t.Fatalf("ConfirmTwoFactor without a key: %v", err)
	}
	sess, u, err := w.s.Authenticate(ctx, res.SessionToken)
	if err != nil || sess.TwoFactor || u.TwoFactor {
		t.Fatalf("session = %+v, user = %+v, %v", sess, u, err)
	}
}

func TestAWrongKeyLengthIsRefusedAtStartup(t *testing.T) {
	defer func() {
		if r := recover(); r == nil {
			t.Fatal("a 5-byte key was accepted")
		} else if strings.Contains(r.(string), "\x01\x02") {
			t.Fatal("the panic message holds the key")
		}
	}()
	New(nil, nil, nil, nil, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{SecretKey: []byte{1, 2, 3, 4, 5}, Password: fastParams})
}

func TestSetUpAndConfirm(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	w.signUp("p@example.com")
	first := w.login("p@example.com", meta)
	other := w.login("p@example.com", Meta{IP: "198.51.100.2", UserAgent: "Phone", Device: first.DeviceToken})

	setup, err := w.s.SetUpTwoFactor(ctx, first.SessionToken, meta)
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`^[A-Z2-7]{32}$`).MatchString(setup.Secret) || setup.Account != "p@example.com" {
		t.Fatalf("setup = %+v", setup)
	}
	link, err := url.Parse(setup.URL("Test Site"))
	if err != nil || link.Scheme != "otpauth" || link.Host != "totp" || link.Path != "/Test Site:p@example.com" ||
		link.Query().Get("secret") != setup.Secret || link.Query().Get("issuer") != "Test Site" {
		t.Fatalf("link = %s, %v", setup.URL("Test Site"), err)
	}
	// Reloading the set-up page shows the same secret.
	again, err := w.s.SetUpTwoFactor(ctx, first.SessionToken, meta)
	if err != nil || again.Secret != setup.Secret {
		t.Fatalf("second SetUpTwoFactor: %+v, %v", again, err)
	}
	// Starting a set-up changes nothing for the account.
	if _, u, _ := w.s.Authenticate(ctx, first.SessionToken); u.TwoFactor {
		t.Fatal("two-factor is on before a code was entered")
	}
	if res := w.login("p@example.com", Meta{IP: "198.51.100.3", Device: first.DeviceToken}); res.SessionToken == "" {
		t.Fatal("a login was asked for a code before two-factor was confirmed")
	}

	// A wrong code leaves the set-up open.
	wrong := "000000"
	if wrong == w.codeAt(setup.Secret, 0) {
		wrong = "000001"
	}
	if _, _, err := w.s.ConfirmTwoFactor(ctx, first.SessionToken, wrong, meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a wrong code: %v", err)
	}
	fresh, codes, err := w.s.ConfirmTwoFactor(ctx, first.SessionToken, " "+w.codeAt(setup.Secret, 0)[:3]+" "+w.codeAt(setup.Secret, 0)[3:], meta)
	if err != nil {
		t.Fatalf("the right code, typed with spaces: %v", err)
	}
	if fresh == "" || fresh == first.SessionToken {
		t.Fatal("switching two-factor on did not issue a new session ID")
	}
	for name, token := range map[string]string{"the old ID": first.SessionToken, "another session": other.SessionToken} {
		if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
			t.Errorf("%s still works after two-factor was switched on: %v", name, err)
		}
	}
	sess, u, err := w.s.Authenticate(ctx, fresh)
	if err != nil || !sess.TwoFactor || !u.TwoFactor {
		t.Fatalf("after confirming: session %+v, user %+v, %v", sess, u, err)
	}

	// Ten different readable codes.
	if len(codes) != 10 {
		t.Fatalf("%d recovery codes", len(codes))
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if !regexp.MustCompile(`^[0-9a-hjkmnp-tv-z]{5}-[0-9a-hjkmnp-tv-z]{5}$`).MatchString(c) || seen[c] {
			t.Fatalf("recovery code %q", c)
		}
		seen[c] = true
	}
	if left, err := w.s.RecoveryCodesLeft(ctx, u); err != nil || left != 10 {
		t.Fatalf("RecoveryCodesLeft = %d, %v", left, err)
	}
	if w.mail.last(t, "twofactor-enabled").to != "p@example.com" {
		t.Fatal("the owner was not told")
	}
	if w.events("twofactor_enabled") != 1 || w.events("twofactor_failed") != 1 {
		t.Fatalf("events: enabled %d, failed %d", w.events("twofactor_enabled"), w.events("twofactor_failed"))
	}

	// Doing it twice is refused.
	if _, err := w.s.SetUpTwoFactor(ctx, fresh, meta); !errors.Is(err, ErrTwoFactorOn) {
		t.Fatalf("SetUpTwoFactor when on: %v", err)
	}
	if _, _, err := w.s.ConfirmTwoFactor(ctx, fresh, w.codeAt(setup.Secret, 1), meta); !errors.Is(err, ErrTwoFactorOn) {
		t.Fatalf("ConfirmTwoFactor when on: %v", err)
	}
}

func TestNothingSecretIsStoredReadable(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, codes := w.member("p@example.com")
	raw, err := secretBytes(secret)
	if err != nil {
		t.Fatal(err)
	}
	var sealed []byte
	if err := w.pool.QueryRow(ctx, `select secret from keel.two_factor`).Scan(&sealed); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(sealed, raw) || bytes.Contains(sealed, []byte(secret)) {
		t.Fatal("the shared secret is stored unencrypted")
	}
	if got, err := w.s.box.open(sealed, 1); err != nil || !bytes.Equal(got, raw) {
		t.Fatalf("the stored secret does not open with the key: %v", err)
	}
	rows, err := w.pool.Query(ctx, `select code_hash from keel.recovery_codes`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	n := 0
	for rows.Next() {
		var hash []byte
		if err := rows.Scan(&hash); err != nil {
			t.Fatal(err)
		}
		n++
		if len(hash) != 32 {
			t.Fatalf("a recovery code is stored as %d bytes, not a SHA-256", len(hash))
		}
		for _, c := range codes {
			if bytes.Contains(hash, []byte(c)) || bytes.Contains(hash, []byte(strings.ReplaceAll(c, "-", ""))) {
				t.Fatal("a recovery code is stored readable")
			}
		}
	}
	if n != 10 {
		t.Fatalf("%d recovery codes stored", n)
	}
	// Nothing about a code or the secret reaches the event log.
	var leaked int
	needle := "%" + secret + "%"
	if err := w.pool.QueryRow(ctx, `select count(*) from keel.security_events where detail::text like $1 or detail::text like $2`, needle, "%"+codes[0]+"%").Scan(&leaked); err != nil || leaked != 0 {
		t.Fatalf("a secret is in the event log (%d rows, %v)", leaked, err)
	}
}

// secretBytes decodes a secret shown as text.
func secretBytes(text string) ([]byte, error) {
	return secretEncoding.DecodeString(text)
}

func TestSetUpSecretIsReplacedAfterAnHour(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	w.signUp("p@example.com")
	res := w.login("p@example.com", meta)
	first, err := w.s.SetUpTwoFactor(ctx, res.SessionToken, meta)
	if err != nil {
		t.Fatal(err)
	}
	w.advance(61 * time.Minute)
	fresh, err := w.s.ConfirmIdentity(ctx, res.SessionToken, goodPassword, meta)
	if err != nil {
		t.Fatal(err)
	}
	// The old set-up has run out: its code confirms nothing.
	if _, _, err := w.s.ConfirmTwoFactor(ctx, fresh, w.codeAt(first.Secret, 0), meta); !errors.Is(err, ErrTwoFactorOff) {
		t.Fatalf("confirming a set-up from over an hour ago: %v", err)
	}
	second, err := w.s.SetUpTwoFactor(ctx, fresh, meta)
	if err != nil || second.Secret == first.Secret {
		t.Fatalf("a set-up from over an hour ago was reused: %v", err)
	}
	if w.count(`select count(*) from keel.two_factor`) != 1 {
		t.Fatal("the old set-up row was not replaced")
	}
}

func TestTwoFactorChangesNeedARecentLogin(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	_, session, _ := w.member("p@example.com")
	w.signUp("q@example.com")
	plain := w.login("q@example.com", meta).SessionToken
	w.advance(11 * time.Minute)

	if _, err := w.s.SetUpTwoFactor(ctx, plain, meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Errorf("SetUpTwoFactor with an old login: %v", err)
	}
	if _, _, err := w.s.ConfirmTwoFactor(ctx, plain, "123456", meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Errorf("ConfirmTwoFactor with an old login: %v", err)
	}
	if _, err := w.s.TurnOffTwoFactor(ctx, session, meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Errorf("TurnOffTwoFactor with an old login: %v", err)
	}
	if _, err := w.s.NewRecoveryCodes(ctx, session, meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Errorf("NewRecoveryCodes with an old login: %v", err)
	}
	if _, err := w.s.SetUpTwoFactor(ctx, "not-a-session", meta); !errors.Is(err, ErrNoSession) {
		t.Errorf("SetUpTwoFactor logged out: %v", err)
	}
	// Confirming identity keeps the session's two-factor mark.
	fresh, err := w.s.ConfirmIdentity(ctx, session, goodPassword, meta)
	if err != nil {
		t.Fatal(err)
	}
	if sess, _, err := w.s.Authenticate(ctx, fresh); err != nil || !sess.TwoFactor {
		t.Fatalf("after confirming identity: %+v, %v", sess, err)
	}
	if _, err := w.s.NewRecoveryCodes(ctx, fresh, meta); err != nil {
		t.Fatalf("NewRecoveryCodes after confirming: %v", err)
	}
}

func TestLoginAsksForTheCodeAndTheSessionIsNewAfterIt(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, session, _ := w.member("p@example.com")
	if err := w.s.Logout(ctx, session, meta); err != nil {
		t.Fatal(err)
	}
	if w.redisKeys("sess") != 0 {
		t.Fatal("a session is left over")
	}

	pending := w.firstStep("p@example.com", meta)
	// After the password, before the code: no session exists anywhere.
	if w.redisKeys("sess") != 0 {
		t.Fatal("a session exists before the second step")
	}
	// The pending token is not a session and opens nothing.
	if _, _, err := w.s.Authenticate(ctx, pending); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the pending token works as a session: %v", err)
	}
	if _, err := w.s.SetUpTwoFactor(ctx, pending, meta); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the pending token passes for a login: %v", err)
	}
	if err := w.s.PendingLogin(ctx, pending); err != nil {
		t.Fatalf("PendingLogin: %v", err)
	}
	// It is stored under its hash, like a session.
	if n, _ := w.redis.Exists(ctx, w.redis.Key("login2", pending)).Result(); n != 0 {
		t.Fatal("the pending login is stored under its token")
	}
	if ttl, _ := w.redis.TTL(ctx, w.s.pendingKey(pending)).Result(); ttl <= 0 || ttl > 5*time.Minute {
		t.Fatalf("the pending login lives %s in Redis", ttl)
	}

	res, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), meta)
	if err != nil {
		t.Fatal(err)
	}
	if res.SessionToken == "" || res.PendingToken != "" || res.User == nil || res.User.Email != "p@example.com" {
		t.Fatalf("CompleteLogin = %+v", res)
	}
	if res.SessionToken == pending || sessionID(res.SessionToken) == sessionID(pending) || res.SessionToken == session {
		t.Fatal("the session ID is not new at the second step")
	}
	sess, u, err := w.s.Authenticate(ctx, res.SessionToken)
	if err != nil || !sess.TwoFactor || !u.TwoFactor {
		t.Fatalf("the session after the second step: %+v, %v", sess, err)
	}
	if !sess.CreatedAt.Equal(*w.clock) || !sess.AuthAt.Equal(*w.clock) {
		t.Fatalf("the session's times: created %s, confirmed %s, now %s", sess.CreatedAt, sess.AuthAt, *w.clock)
	}
	// The pending token is used up.
	if _, _, err := w.s.Authenticate(ctx, pending); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the pending token became a session: %v", err)
	}
	w.advance(totpPeriod)
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), meta); !errors.Is(err, ErrLoginExpired) {
		t.Fatalf("a used pending token: %v", err)
	}
	if err := w.s.PendingLogin(ctx, pending); !errors.Is(err, ErrLoginExpired) {
		t.Fatalf("PendingLogin for a used token: %v", err)
	}
	var twoFactor bool
	if err := w.pool.QueryRow(ctx, `select (detail->>'two_factor')::bool from keel.security_events where type = 'login' order by id desc limit 1`).Scan(&twoFactor); err != nil || !twoFactor {
		t.Fatalf("the login event does not record the second step: %v", err)
	}
}

func TestACodeIsAcceptedOnlyOnce(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	code := w.codeAt(secret, 0)
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), code, meta); err != nil {
		t.Fatal(err)
	}
	// Someone who saw that code typed cannot use it, even within its 30
	// seconds and its one step of grace.
	second := w.firstStep("p@example.com", meta)
	if _, err := w.s.CompleteLogin(ctx, second, code, meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a reused code: %v", err)
	}
	w.advance(totpPeriod)
	if _, err := w.s.CompleteLogin(ctx, second, code, meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a reused code one step later: %v", err)
	}
	// The pending login survives wrong codes; the next code finishes it.
	if _, err := w.s.CompleteLogin(ctx, second, w.codeAt(secret, 0), meta); err != nil {
		t.Fatalf("the next code: %v", err)
	}
	// Once a code is accepted, older ones are dead too, though their step
	// would still be in the window.
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), w.codeAt(secret, -1), meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a code older than the last one accepted: %v", err)
	}
}

func TestCodeWindowIsOneStepEitherSide(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	w.advance(5 * totpPeriod) // clear of the step that confirmed the set-up
	pending := w.firstStep("p@example.com", meta)
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, -2), meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a code from two steps ago: %v", err)
	}
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 2), meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a code from two steps ahead: %v", err)
	}
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, -1), meta); err != nil {
		t.Fatalf("a code from one step ago: %v", err)
	}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), w.codeAt(secret, 1), meta); err != nil {
		t.Fatalf("a code from one step ahead: %v", err)
	}
	for _, junk := range []string{"", "12345", "1234567", "abcdef", "'; drop table keel.users; --"} {
		if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", Meta{IP: "198.51.100.77"}), junk, Meta{IP: "198.51.100.77"}); !errors.Is(err, ErrInvalidCode) {
			var tooMany *TooManyAttemptsError
			if !errors.As(err, &tooMany) {
				t.Fatalf("%q as a code: %v", junk, err)
			}
		}
	}
}

func TestARecoveryCodeWorksOnce(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	_, _, codes := w.member("p@example.com")
	// Typed the way people type: capitals, spaces, no dash.
	typed := " " + strings.ToUpper(strings.ReplaceAll(codes[3], "-", " ")) + " "
	res, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), typed, meta)
	if err != nil {
		t.Fatalf("a recovery code: %v", err)
	}
	sess, u, err := w.s.Authenticate(ctx, res.SessionToken)
	if err != nil || !sess.TwoFactor {
		t.Fatalf("the session after a recovery code: %+v, %v", sess, err)
	}
	if left, _ := w.s.RecoveryCodesLeft(ctx, u); left != 9 {
		t.Fatalf("%d codes left, want 9", left)
	}
	if m := w.mail.last(t, "recovery-used"); m.to != "p@example.com" || m.token != "9" {
		t.Fatalf("the owner was told %+v", m)
	}
	if w.events("recovery_code_used") != 1 {
		t.Fatal("no recovery_code_used event")
	}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), codes[3], meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a recovery code used twice: %v", err)
	}
	// Another one still works, and a made-up one does not.
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), "zzzzz-zzzzz", meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("a made-up recovery code: %v", err)
	}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), codes[0], meta); err != nil {
		t.Fatalf("a second recovery code: %v", err)
	}
}

func TestARecoveryCodeOfAnotherAccountIsRefused(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	_, _, mine := w.member("p@example.com")
	secret, _, _ := w.member("q@example.com")
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("q@example.com", meta), mine[0], meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("another account's recovery code: %v", err)
	}
	// Neither does another account's app code open it.
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), w.codeAt(secret, 0), meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("another account's app code: %v", err)
	}
}

func TestNewRecoveryCodesReplaceTheOldOnes(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	_, session, old := w.member("p@example.com")
	fresh, err := w.s.NewRecoveryCodes(ctx, session, meta)
	if err != nil {
		t.Fatal(err)
	}
	if len(fresh) != 10 || fresh[0] == old[0] {
		t.Fatalf("new codes: %v", fresh)
	}
	if w.count(`select count(*) from keel.recovery_codes`) != 10 {
		t.Fatal("the old codes were not removed")
	}
	if w.mail.last(t, "recovery-regenerated").to != "p@example.com" || w.events("recovery_codes_regenerated") != 1 {
		t.Fatal("the owner was not told, or no event was written")
	}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), old[0], meta); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("an old recovery code after new ones were made: %v", err)
	}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), fresh[0], meta); err != nil {
		t.Fatalf("a new recovery code: %v", err)
	}
	// Without two-factor there are no codes to make.
	w.signUp("q@example.com")
	if _, err := w.s.NewRecoveryCodes(ctx, w.login("q@example.com", meta).SessionToken, meta); !errors.Is(err, ErrTwoFactorOff) {
		t.Fatalf("NewRecoveryCodes without two-factor: %v", err)
	}
}

func TestThePendingLoginExpiresAfterFiveMinutes(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	pending := w.firstStep("p@example.com", meta)
	w.advance(5*time.Minute - time.Second)
	if err := w.s.PendingLogin(ctx, pending); err != nil {
		t.Fatalf("just inside five minutes: %v", err)
	}
	w.advance(time.Second)
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), meta); !errors.Is(err, ErrLoginExpired) {
		t.Fatalf("after five minutes: %v", err)
	}
	if err := w.s.PendingLogin(ctx, pending); !errors.Is(err, ErrLoginExpired) {
		t.Fatalf("PendingLogin after five minutes: %v", err)
	}
	for _, junk := range []string{"", "short", strings.Repeat("a", 43), strings.Repeat("!", 43)} {
		if _, err := w.s.CompleteLogin(ctx, junk, w.codeAt(secret, 0), meta); !errors.Is(err, ErrLoginExpired) {
			t.Fatalf("pending token %q: %v", junk, err)
		}
	}
}

func TestTooManyWrongCodesLockTheSecondStep(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	w.signUp("p@example.com")
	first := w.login("p@example.com", meta)
	secret, _, _ := w.enable(first.SessionToken)
	attacker := Meta{IP: "192.0.2.66", UserAgent: "x"}

	wrong := "000000"
	if wrong == w.codeAt(secret, 0) || wrong == w.codeAt(secret, 1) || wrong == w.codeAt(secret, -1) {
		wrong = "000001"
	}
	pending := w.firstStep("p@example.com", attacker)
	for i := 0; i < 5; i++ {
		if _, err := w.s.CompleteLogin(ctx, pending, wrong, attacker); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("wrong code %d: %v", i+1, err)
		}
	}
	if w.events("twofactor_failed") != 5 {
		t.Fatalf("%d twofactor_failed events, want 5", w.events("twofactor_failed"))
	}
	// Now even the right code is refused, with a wait.
	var tooMany *TooManyAttemptsError
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), attacker); !errors.As(err, &tooMany) || tooMany.RetryAfter <= 0 || tooMany.RetryAfter > 30*time.Second {
		t.Fatalf("after 5 wrong codes: %v", err)
	}
	// The count is the account's: logging in again, or from another
	// address, does not get more guesses.
	elsewhere := Meta{IP: "198.51.100.200", UserAgent: "y"}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", elsewhere), w.codeAt(secret, 0), elsewhere); !errors.As(err, &tooMany) {
		t.Fatalf("a new login from another address after 5 wrong codes: %v", err)
	}
	// A recovery code is held to the same count.
	if _, err := w.s.CompleteLogin(ctx, pending, "zzzzz-zzzzz", attacker); !errors.As(err, &tooMany) {
		t.Fatalf("a recovery code guess during the wait: %v", err)
	}
	// The owner's own browser is counted apart, so the guesser cannot lock
	// them out of it.
	own := Meta{IP: "203.0.113.50", UserAgent: "z", Device: first.DeviceToken}
	if _, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", own), w.codeAt(secret, 0), own); err != nil {
		t.Fatalf("the owner's own browser during the wait: %v", err)
	}
}

func TestTheWaitDoublesAndASuccessClearsIt(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	m := Meta{IP: "192.0.2.66"}
	limits := ratelimit.New(w.redis)
	key := twoFactorLimitKey(1, false)
	wrong := func() string {
		c := "000000"
		for c == w.codeAt(secret, 0) || c == w.codeAt(secret, 1) || c == w.codeAt(secret, -1) {
			c = "000001"
		}
		return c
	}
	pending := w.firstStep("p@example.com", m)
	for i := 0; i < 5; i++ {
		w.s.CompleteLogin(ctx, pending, wrong(), m)
	}
	first, err := limits.Wait(ctx, limitTwoFactor, key)
	if err != nil || first <= 20*time.Second || first > 30*time.Second {
		t.Fatalf("the first wait is %s, %v", first, err)
	}
	// Pretend the wait passed: the next attempt is allowed and doubles it.
	clearWait(t, w)
	if _, err := w.s.CompleteLogin(ctx, pending, wrong(), m); !errors.Is(err, ErrInvalidCode) {
		t.Fatalf("the attempt after the wait: %v", err)
	}
	second, err := limits.Wait(ctx, limitTwoFactor, key)
	if err != nil || second <= 50*time.Second || second > 60*time.Second {
		t.Fatalf("the second wait is %s, want about a minute", second)
	}
	// A success clears the count.
	clearWait(t, w)
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), m); err != nil {
		t.Fatalf("the right code after the wait: %v", err)
	}
	if left, _ := limits.Wait(ctx, limitTwoFactor, key); left != 0 {
		t.Fatalf("a wait of %s is left after a success", left)
	}
	next := w.firstStep("p@example.com", m)
	for i := 0; i < 4; i++ {
		if _, err := w.s.CompleteLogin(ctx, next, wrong(), m); !errors.Is(err, ErrInvalidCode) {
			t.Fatalf("after a success, wrong code %d: %v", i+1, err)
		}
	}
}

// clearWait ends every running backoff wait, as if the time had passed,
// without touching the failure counts. The limiter uses the Redis server's
// clock, which a test cannot move.
func clearWait(t *testing.T, w *world) {
	t.Helper()
	ctx := context.Background()
	keys, err := w.redis.Keys(ctx, w.redis.Key("bo", "*")).Result()
	if err != nil {
		t.Fatal(err)
	}
	for _, k := range keys {
		if ok, _ := w.redis.HExists(ctx, k, "until").Result(); ok {
			if err := w.redis.HSet(ctx, k, "until", 0).Err(); err != nil {
				t.Fatal(err)
			}
		}
	}
}

func TestNothingRevealsTwoFactorBeforeThePasswordIsRight(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	w.member("with@example.com")
	w.signUp("without@example.com")
	before := w.redisKeys("login2")
	for _, email := range []string{"with@example.com", "without@example.com", "nobody@example.com"} {
		res, err := w.s.Login(ctx, email, "wrong password!!", Meta{IP: "192.0.2.1"})
		if err != ErrInvalidCredentials {
			t.Errorf("%s with a wrong password: %v", email, err)
		}
		if res != (LoginResult{}) {
			t.Errorf("%s with a wrong password returned %+v", email, res)
		}
	}
	if w.redisKeys("login2") != before {
		t.Fatal("a wrong password started a pending login")
	}
	if w.events("login_second_step_required") != 0 {
		t.Fatal("a wrong password was recorded as reaching the second step")
	}
	// The limits bite in the same way for all three.
	for _, email := range []string{"with@example.com", "without@example.com", "nobody@example.com"} {
		m := Meta{IP: "192.0.2.9"}
		for i := 0; i < 5; i++ {
			w.s.Login(ctx, email, "wrong password!!", m)
		}
		var tooMany *TooManyAttemptsError
		if _, err := w.s.Login(ctx, email, goodPassword, m); !errors.As(err, &tooMany) {
			t.Errorf("%s after 5 failures: %v", email, err)
		}
	}
}

func TestGoogleLoginAlsoAsksForTheCode(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	g := newFakeGoogle(t)
	g.enable(w)
	g.set(map[string]any{"sub": "g-1", "email": "p@gmail.com", "email_verified": true})
	// The account is made through Google, then two-factor is switched on.
	created, err := g.finish(t, w, meta, "")
	if err != nil || created.SessionToken == "" {
		t.Fatalf("first Google login: %+v, %v", created, err)
	}
	secret, session, _ := w.enable(created.SessionToken)
	if err := w.s.Logout(ctx, session, meta); err != nil {
		t.Fatal(err)
	}

	res, err := g.finish(t, w, meta, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.PendingToken == "" || res.SessionToken != "" || res.User != nil {
		t.Fatalf("Google login for a two-factor account returned %+v", res)
	}
	if w.redisKeys("sess") != 0 {
		t.Fatal("a session exists before the second step")
	}
	done, err := w.s.CompleteLogin(ctx, res.PendingToken, w.codeAt(secret, 0), meta)
	if err != nil {
		t.Fatal(err)
	}
	sess, _, err := w.s.Authenticate(ctx, done.SessionToken)
	if err != nil || !sess.TwoFactor {
		t.Fatalf("the session: %+v, %v", sess, err)
	}
	var method string
	if err := w.pool.QueryRow(ctx, `select detail->>'method' from keel.security_events where type = 'login' order by id desc limit 1`).Scan(&method); err != nil || method != "google" {
		t.Fatalf("login method = %q, %v", method, err)
	}

	// Going through Google again while logged in confirms identity and keeps
	// the two-factor mark; it does not ask for a code again.
	w.advance(11 * time.Minute)
	confirmed, err := g.finish(t, w, meta, done.SessionToken)
	if err != nil || confirmed.SessionToken == "" || confirmed.PendingToken != "" {
		t.Fatalf("Google round trip while logged in: %+v, %v", confirmed, err)
	}
	if sess, _, err := w.s.Authenticate(ctx, confirmed.SessionToken); err != nil || !sess.TwoFactor {
		t.Fatalf("the session after confirming with Google: %+v, %v", sess, err)
	}
}

func TestTurningTwoFactorOff(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, session, codes := w.member("p@example.com")
	otherRes, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", meta), w.codeAt(secret, 0), meta)
	if err != nil {
		t.Fatal(err)
	}
	stale := w.firstStep("p@example.com", meta)

	fresh, err := w.s.TurnOffTwoFactor(ctx, session, meta)
	if err != nil {
		t.Fatal(err)
	}
	if fresh == "" || fresh == session {
		t.Fatal("switching two-factor off did not issue a new session ID")
	}
	for name, token := range map[string]string{"the old ID": session, "another session": otherRes.SessionToken} {
		if _, _, err := w.s.Authenticate(ctx, token); !errors.Is(err, ErrNoSession) {
			t.Errorf("%s still works after two-factor was switched off: %v", name, err)
		}
	}
	sess, u, err := w.s.Authenticate(ctx, fresh)
	if err != nil || sess.TwoFactor || u.TwoFactor {
		t.Fatalf("after switching off: session %+v, user %+v, %v", sess, u, err)
	}
	if w.count(`select count(*) from keel.two_factor`)+w.count(`select count(*) from keel.recovery_codes`) != 0 {
		t.Fatal("the secret or the recovery codes were kept")
	}
	if w.mail.last(t, "twofactor-disabled").to != "p@example.com" || w.events("twofactor_disabled") != 1 {
		t.Fatal("the owner was not told, or no event was written")
	}
	// A first step from before no longer leads anywhere, with any code.
	w.advance(totpPeriod)
	for _, code := range []string{w.codeAt(secret, 0), codes[0]} {
		if _, err := w.s.CompleteLogin(ctx, stale, code, meta); !errors.Is(err, ErrLoginExpired) {
			t.Fatalf("a pending login from before two-factor was switched off: %v", err)
		}
	}
	// Logging in is one step again.
	if res := w.login("p@example.com", meta); res.SessionToken == "" || res.PendingToken != "" {
		t.Fatalf("login after switching off: %+v", res)
	}
	if _, err := w.s.TurnOffTwoFactor(ctx, fresh, meta); !errors.Is(err, ErrTwoFactorOff) {
		t.Fatalf("switching off twice: %v", err)
	}
}

func TestAPasswordChangeVoidsAPendingLogin(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	// Someone who knows the password starts a login...
	pending := w.firstStep("p@example.com", Meta{IP: "192.0.2.66"})
	// ...and the owner resets the password meanwhile.
	w.advance(time.Second)
	if err := w.s.RequestPasswordReset(ctx, "p@example.com", meta); err != nil {
		t.Fatal(err)
	}
	if err := w.s.ResetPassword(ctx, w.mail.last(t, "reset").token, "a brand new password", meta); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), meta); !errors.Is(err, ErrLoginExpired) {
		t.Fatalf("a first step made under the old password: %v", err)
	}
	// A reset does not switch two-factor off.
	res, err := w.s.Login(ctx, "p@example.com", "a brand new password", meta)
	if err != nil || res.PendingToken == "" || res.SessionToken != "" {
		t.Fatalf("login after a reset: %+v, %v", res, err)
	}
}

func TestSuspendedBetweenTheTwoSteps(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, _ := w.member("p@example.com")
	pending := w.firstStep("p@example.com", meta)
	sessions := w.redisKeys("sess")
	if _, err := w.pool.Exec(ctx, `update keel.users set suspended_at = now()`); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), meta); !errors.Is(err, ErrSuspended) {
		t.Fatalf("second step for a suspended account: %v", err)
	}
	if w.redisKeys("sess") != sessions || w.redisKeys("login2") != 0 {
		t.Fatal("a suspended account got a session, or its pending login was kept")
	}
}

func TestNewLoginEmailAndDeviceCookieStillWorkWithTwoFactor(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	w.signUp("p@example.com")
	first := w.login("p@example.com", meta)
	if first.DeviceToken == "" {
		t.Fatal("no device cookie on the first login")
	}
	secret, _, _ := w.enable(first.SessionToken)
	mails := len(w.mail.all())

	// The same browser: no new device cookie, no warning.
	known := Meta{IP: "203.0.113.9", UserAgent: "TestBrowser/1.0", Device: first.DeviceToken}
	res, err := w.s.CompleteLogin(ctx, w.firstStep("p@example.com", known), w.codeAt(secret, 0), known)
	if err != nil || res.DeviceToken != "" {
		t.Fatalf("known browser: %+v, %v", res, err)
	}
	if len(w.mail.all()) != mails {
		t.Fatalf("a known browser caused an email: %s", w.mail.kinds())
	}
	// A new browser: the first step alone sends nothing...
	w.advance(totpPeriod)
	stranger := Meta{IP: "198.51.100.99", UserAgent: "Other/2.0"}
	pending := w.firstStep("p@example.com", stranger)
	if len(w.mail.all()) != mails {
		t.Fatalf("the first step alone caused an email: %s", w.mail.kinds())
	}
	// ...and finishing it sets a device cookie and warns the owner.
	res, err = w.s.CompleteLogin(ctx, pending, w.codeAt(secret, 0), stranger)
	if err != nil || res.DeviceToken == "" {
		t.Fatalf("new browser: %+v, %v", res, err)
	}
	if w.mail.last(t, "newlogin").to != "p@example.com" || len(w.mail.all()) != mails+1 {
		t.Fatalf("emails after a login from a new browser: %s", w.mail.kinds())
	}
	// That browser is known from now on.
	w.advance(totpPeriod)
	stranger.Device = res.DeviceToken
	res, err = w.s.CompleteLogin(ctx, w.firstStep("p@example.com", stranger), w.codeAt(secret, 0), stranger)
	if err != nil || res.DeviceToken != "" || len(w.mail.all()) != mails+1 {
		t.Fatalf("the new browser's second login: %+v, %v, %s", res, err, w.mail.kinds())
	}
}

func TestAccountsWithTwoFactorStayProtectedIfTheKeyIsLost(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, codes := w.member("p@example.com")
	// The same site, started without AUTH_SECRET_KEY.
	bare := New(w.pool, w.redis, ratelimit.New(w.redis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Password: fastParams, Now: func() time.Time { return *w.clock }})
	res, err := bare.Login(ctx, "p@example.com", goodPassword, meta)
	if err != nil || res.PendingToken == "" || res.SessionToken != "" {
		t.Fatalf("login without the key: %+v, %v", res, err)
	}
	// The app's code cannot be checked: that is an outage, never a pass.
	if _, err := bare.CompleteLogin(ctx, res.PendingToken, w.codeAt(secret, 0), meta); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an app code without the key: %v", err)
	}
	// A recovery code needs no key.
	done, err := bare.CompleteLogin(ctx, res.PendingToken, codes[0], meta)
	if err != nil || done.SessionToken == "" {
		t.Fatalf("a recovery code without the key: %+v, %v", done, err)
	}
	// And the owner can switch two-factor off to get out of the corner.
	if _, err := bare.TurnOffTwoFactor(ctx, done.SessionToken, meta); err != nil {
		t.Fatalf("switching off without the key: %v", err)
	}

	// A different key is the same outage.
	_, _, _ = w.member("q@example.com")
	other := New(w.pool, w.redis, ratelimit.New(w.redis), w.mail, slog.New(slog.NewTextHandler(io.Discard, nil)),
		Options{Password: fastParams, Now: func() time.Time { return *w.clock }, SecretKey: bytes.Repeat([]byte{1}, 32)})
	res, err = other.Login(ctx, "q@example.com", goodPassword, meta)
	if err != nil || res.PendingToken == "" {
		t.Fatalf("login under another key: %+v, %v", res, err)
	}
	if _, err := other.CompleteLogin(ctx, res.PendingToken, "123456", meta); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("an app code under another key: %v", err)
	}
}

func TestTheSameCodeSentTwiceAtOnceLetsOneIn(t *testing.T) {
	w := newWorld(t, withKey)
	ctx := context.Background()
	secret, _, codes := w.member("p@example.com")
	for name, code := range map[string]string{"app code": w.codeAt(secret, 0), "recovery code": codes[0]} {
		const n = 6
		pendings := make([]string, n)
		for i := range pendings {
			pendings[i] = w.firstStep("p@example.com", Meta{IP: "203.0.113.9", Device: ""})
		}
		var wg sync.WaitGroup
		var mu sync.Mutex
		won := 0
		for _, p := range pendings {
			wg.Add(1)
			go func() {
				defer wg.Done()
				// Each from its own known-device bucket would be ideal; here
				// they share one, so some may be told to wait. None of that
				// may let a second one in.
				if res, err := w.s.CompleteLogin(ctx, p, code, meta); err == nil && res.SessionToken != "" {
					mu.Lock()
					won++
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
		if won != 1 {
			t.Fatalf("%s sent %d times at once let %d in", name, n, won)
		}
		if err := w.s.clearTwoFactorLimits(ctx, 1); err != nil {
			t.Fatal(err)
		}
		w.advance(totpPeriod)
	}
}

func TestQRCodeForTheSetUpLink(t *testing.T) {
	setup := TwoFactorSetup{Secret: "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ", Account: "person@example.com"}
	code, err := QRCode(setup.URL("Example Site"))
	if err != nil {
		t.Fatal(err)
	}
	// A code is 17 + 4 x version modules wide, plus a border of four each
	// side. A link like this one needs version 8.
	if code.Size != 17+4*8+8 {
		t.Fatalf("size = %d", code.Size)
	}
	if !strings.HasPrefix(code.Path, "M4 4h7v1h-7z") {
		t.Fatalf("the path does not start with the top left finder pattern inside the border: %.40s", code.Path)
	}
	if regexp.MustCompile(`[^Mhvz0-9 -]`).MatchString(code.Path) {
		t.Fatal("the path holds something other than path commands")
	}
	if _, err := QRCode(strings.Repeat("x", 500)); err == nil {
		t.Fatal("500 bytes fitted in a QR code")
	}
	if (TwoFactorSetup{Secret: "not base32!"}).URL("x") != "" {
		t.Fatal("a broken secret made a link")
	}
}

func TestTOTPCodeHelper(t *testing.T) {
	// The secret of the RFC 6238 test vectors, in base32.
	got, err := TOTPCode("gezd gnbv gy3t qojq gezd gnbv gy3t qojq", time.Unix(59, 0))
	if err != nil || got != "287082" {
		t.Fatalf("TOTPCode = %q, %v", got, err)
	}
	if _, err := TOTPCode("!!!", time.Now()); err == nil {
		t.Fatal("a broken secret was accepted")
	}
}
