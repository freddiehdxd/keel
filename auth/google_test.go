package auth

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeGoogle stands in for Google's token and userinfo endpoints.
type fakeGoogle struct {
	srv *httptest.Server
	mu  sync.Mutex
	// challenge is the PKCE challenge from the last authorisation URL.
	challenge string
	// profile is what userinfo returns.
	profile    map[string]any
	tokenCalls int
	failToken  bool
}

func newFakeGoogle(t *testing.T) *fakeGoogle {
	t.Helper()
	g := &fakeGoogle{profile: map[string]any{"sub": "google-sub-1", "email": "Person@Gmail.com", "email_verified": true}}
	mux := http.NewServeMux()
	mux.HandleFunc("/token", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		g.tokenCalls++
		_ = r.ParseForm()
		if g.failToken {
			http.Error(w, `{"error":"server_error"}`, 500)
			return
		}
		// Google checks the PKCE verifier against the challenge it was sent.
		sum := sha256.Sum256([]byte(r.PostForm.Get("code_verifier")))
		if base64.RawURLEncoding.EncodeToString(sum[:]) != g.challenge || r.PostForm.Get("code") != "good-code" ||
			r.PostForm.Get("client_id") != "client-id" || r.PostForm.Get("client_secret") != "client-secret" {
			http.Error(w, `{"error":"invalid_grant"}`, 400)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": "access-123", "token_type": "Bearer", "expires_in": 3600})
	})
	mux.HandleFunc("/userinfo", func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		defer g.mu.Unlock()
		if r.Header.Get("Authorization") != "Bearer access-123" {
			http.Error(w, "unauthorized", 401)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(g.profile)
	})
	g.srv = httptest.NewServer(mux)
	t.Cleanup(g.srv.Close)
	return g
}

func (g *fakeGoogle) set(profile map[string]any) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.profile = profile
}

func (g *fakeGoogle) enable(w *world) {
	w.s.EnableGoogle(&GoogleConfig{
		ClientID:     "client-id",
		ClientSecret: "client-secret",
		AuthURL:      g.srv.URL + "/auth",
		TokenURL:     g.srv.URL + "/token",
		UserInfoURL:  g.srv.URL + "/userinfo",
	}, "https://example.com/auth/google/callback")
}

// begin starts a Google login and returns the state, remembering the
// challenge the way Google would.
func (g *fakeGoogle) begin(t *testing.T, w *world) string {
	t.Helper()
	authURL, state, err := w.s.GoogleStart(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(authURL)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("client_id") != "client-id" || q.Get("redirect_uri") != "https://example.com/auth/google/callback" ||
		q.Get("state") != state || q.Get("code_challenge_method") != "S256" || q.Get("response_type") != "code" ||
		!strings.Contains(q.Get("scope"), "openid") || !strings.Contains(q.Get("scope"), "email") {
		t.Fatalf("authorisation URL = %s", authURL)
	}
	if strings.Contains(authURL, "client-secret") {
		t.Fatal("the client secret is in the browser-visible URL")
	}
	g.mu.Lock()
	g.challenge = q.Get("code_challenge")
	g.mu.Unlock()
	if len(g.challenge) < 43 {
		t.Fatalf("no PKCE challenge in %s", authURL)
	}
	return state
}

func (g *fakeGoogle) finish(t *testing.T, w *world, m Meta, current string) (LoginResult, error) {
	t.Helper()
	state := g.begin(t, w)
	return w.s.GoogleCallback(context.Background(), state, state, "good-code", m, current)
}

func TestGoogleLoginCreatesAnAccount(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	if w.s.GoogleEnabled() {
		t.Fatal("Google login is on before it was configured")
	}
	g.enable(w)
	res, err := g.finish(t, w, meta, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.Email != "Person@Gmail.com" || res.User.HasPassword || !res.User.GoogleLinked || res.SessionToken == "" || res.DeviceToken == "" {
		t.Fatalf("res = %+v, user = %+v", res, res.User)
	}
	if _, _, err := w.s.Authenticate(context.Background(), res.SessionToken); err != nil {
		t.Fatal(err)
	}
	// A password login for an account that has no password fails like any
	// wrong password.
	if _, err := w.s.Login(context.Background(), "person@gmail.com", goodPassword, Meta{IP: "198.51.100.9"}); err != ErrInvalidCredentials {
		t.Fatalf("password login on a Google-only account: %v", err)
	}
	// Logging in again finds the same account.
	again, err := g.finish(t, w, Meta{IP: meta.IP, Device: res.DeviceToken}, "")
	if err != nil || again.User.ID != res.User.ID {
		t.Fatalf("second Google login: %+v, %v", again.User, err)
	}
}

func TestGoogleLoginLinksToAnExistingAccount(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	w.signUp("person@gmail.com")
	existing := w.login("person@gmail.com", meta)

	res, err := g.finish(t, w, Meta{IP: "198.51.100.3", Device: existing.DeviceToken}, "")
	if err != nil {
		t.Fatal(err)
	}
	if res.User.ID != existing.User.ID || !res.User.GoogleLinked || !res.User.HasPassword {
		t.Fatalf("user = %+v, want the existing account with Google linked", res.User)
	}
	if n := w.count(`select count(*) from keel.users`); n != 1 {
		t.Fatalf("%d accounts", n)
	}
	// The password still works.
	w.login("person@gmail.com", Meta{IP: "198.51.100.4", Device: existing.DeviceToken})

	// If the address at Google changes later, the same Google account still
	// reaches the same Keel account.
	g.set(map[string]any{"sub": "google-sub-1", "email": "renamed@example.com", "email_verified": true})
	res, err = g.finish(t, w, Meta{IP: "198.51.100.5", Device: existing.DeviceToken}, "")
	if err != nil || res.User.ID != existing.User.ID {
		t.Fatalf("after the Google address changed: %+v, %v", res.User, err)
	}
}

func TestGoogleLoginRefusals(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	ctx := context.Background()

	// The value in the browser's cookie must match the state in the URL.
	state := g.begin(t, w)
	if _, err := w.s.GoogleCallback(ctx, "another-browser", state, "good-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("state and cookie differ: %v", err)
	}
	if _, err := w.s.GoogleCallback(ctx, "", state, "good-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("no cookie: %v", err)
	}
	// A made-up state.
	made := strings.Repeat("A", 43)
	if _, err := w.s.GoogleCallback(ctx, made, made, "good-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("unknown state: %v", err)
	}
	// A state works once.
	state = g.begin(t, w)
	if _, err := w.s.GoogleCallback(ctx, state, state, "good-code", meta, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := w.s.GoogleCallback(ctx, state, state, "good-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a state was accepted twice: %v", err)
	}
	// A code Google rejects.
	state = g.begin(t, w)
	if _, err := w.s.GoogleCallback(ctx, state, state, "stolen-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("a bad code: %v", err)
	}
	// A state expires after ten minutes.
	state = g.begin(t, w)
	w.advance(11 * time.Minute)
	if _, err := w.s.GoogleCallback(ctx, state, state, "good-code", meta, ""); !errors.Is(err, ErrInvalidToken) {
		t.Fatalf("an old state: %v", err)
	}
}

func TestGoogleMustConfirmTheEmail(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	for name, profile := range map[string]map[string]any{
		"unverified":      {"sub": "s1", "email": "x@example.com", "email_verified": false},
		"flag missing":    {"sub": "s2", "email": "y@example.com"},
		"no subject":      {"email": "z@example.com", "email_verified": true},
		"no email":        {"sub": "s3", "email_verified": true},
		"malformed email": {"sub": "s4", "email": "not an address", "email_verified": true},
	} {
		g.set(profile)
		if _, err := g.finish(t, w, meta, ""); !errors.Is(err, ErrGoogleUnverified) {
			t.Errorf("%s: err = %v", name, err)
		}
	}
	if n := w.count(`select count(*) from keel.users`); n != 0 {
		t.Fatalf("%d accounts were created from unconfirmed profiles", n)
	}
}

func TestGoogleLoginForASuspendedAccount(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	if _, err := g.finish(t, w, meta, ""); err != nil {
		t.Fatal(err)
	}
	w.pool.Exec(context.Background(), `update keel.users set suspended_at = now()`)
	if _, err := g.finish(t, w, meta, ""); !errors.Is(err, ErrSuspended) {
		t.Fatalf("err = %v", err)
	}
}

func TestGoogleUnavailable(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	g.mu.Lock()
	g.failToken = true
	g.mu.Unlock()
	_, err := g.finish(t, w, meta, "")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("err = %v", err)
	}
	if strings.Contains(err.Error(), "client-secret") {
		t.Fatal("the client secret is in the error")
	}
}

// An account that has no password confirms it is them by going through
// Google again, and can then set a first password.
func TestGoogleRoundTripCountsAsARecentLogin(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	ctx := context.Background()
	res, err := g.finish(t, w, meta, "")
	if err != nil {
		t.Fatal(err)
	}
	w.advance(time.Hour)
	if _, err := w.s.ChangePassword(ctx, res.SessionToken, "a brand new password", meta); !errors.Is(err, ErrRecentAuthRequired) {
		t.Fatalf("with an old login: %v", err)
	}
	if _, err := w.s.ConfirmIdentity(ctx, res.SessionToken, "anything at all!", meta); err != ErrInvalidCredentials {
		t.Fatalf("password confirmation on an account without a password: %v", err)
	}
	fresh, err := g.finish(t, w, Meta{IP: meta.IP, Device: res.DeviceToken}, res.SessionToken)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.SessionToken == res.SessionToken {
		t.Fatal("confirming through Google did not issue a new session ID")
	}
	if _, _, err := w.s.Authenticate(ctx, res.SessionToken); !errors.Is(err, ErrNoSession) {
		t.Fatalf("the old session ID still works: %v", err)
	}
	list, _ := w.s.Sessions(ctx, fresh.User, fresh.SessionToken)
	if len(list) != 1 {
		t.Fatalf("%d sessions after confirming; it must replace the session, not add one", len(list))
	}
	after, err := w.s.ChangePassword(ctx, fresh.SessionToken, "a brand new password", meta)
	if err != nil {
		t.Fatalf("setting a first password after confirming: %v", err)
	}
	if _, user, _ := w.s.Authenticate(ctx, after); !user.HasPassword {
		t.Fatal("the account still has no password")
	}
}

func TestGoogleDisabledByDefault(t *testing.T) {
	w := newWorld(t)
	if _, _, err := w.s.GoogleStart(context.Background()); err == nil {
		t.Fatal("GoogleStart worked without configuration")
	}
}

// A Google account that later proves the same address must not be able to
// replace the Google identity an account is already linked to.
func TestGoogleNeverReplacesALinkedIdentity(t *testing.T) {
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	g.set(map[string]any{"sub": "first-owner", "email": "shared@gmail.com", "email_verified": true})
	first, err := g.finish(t, w, meta, "")
	if err != nil {
		t.Fatal(err)
	}
	// Someone else, later, with a different Google account for that address.
	g.set(map[string]any{"sub": "later-holder", "email": "shared@gmail.com", "email_verified": true})
	if _, err := g.finish(t, w, Meta{IP: "192.0.2.66"}, ""); !errors.Is(err, ErrGoogleConflict) {
		t.Fatalf("a second Google identity for a linked account: %v", err)
	}
	var sub string
	w.pool.QueryRow(context.Background(), `select google_sub from keel.users where id = $1`, first.User.ID).Scan(&sub)
	if sub != "first-owner" {
		t.Fatalf("the linked Google identity was replaced with %q", sub)
	}
}

// Google only vouches for an address for good when it runs the mailbox: a
// gmail.com address, or a Google Workspace domain. For any other address the
// "verified" flag is a moment in the past, and the mailbox may have changed
// hands since. Such a login must not be attached to an existing account.
func TestGoogleLinksByAddressOnlyWhenGoogleRunsTheMailbox(t *testing.T) {
	cases := []struct {
		name    string
		profile map[string]any
		links   bool
	}{
		{"gmail address", map[string]any{"sub": "g1", "email": "person@gmail.com", "email_verified": true}, true},
		{"workspace domain", map[string]any{"sub": "g2", "email": "person@corp.example", "email_verified": true, "hd": "corp.example"}, true},
		{"workspace claim for another domain", map[string]any{"sub": "g3", "email": "person@corp.example", "email_verified": true, "hd": "elsewhere.example"}, false},
		{"an outside mailbox", map[string]any{"sub": "g4", "email": "person@corp.example", "email_verified": true}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			g := newFakeGoogle(t)
			g.enable(w)
			email := c.profile["email"].(string)
			w.signUp(email)
			before := len(w.mail.all())
			g.set(c.profile)
			res, err := g.finish(t, w, Meta{IP: "192.0.2.66"}, "")
			if c.links {
				if err != nil || !res.User.GoogleLinked {
					t.Fatalf("should link: %+v, %v", res.User, err)
				}
				// The owner is told that a new way in was added.
				if got := w.mail.all()[before:]; len(got) == 0 || got[0].kind != "google-linked" || got[0].to != email {
					t.Fatalf("the owner was not told about the link: %+v", got)
				}
				return
			}
			if !errors.Is(err, ErrGoogleConflict) {
				t.Fatalf("a Google login for an address Google does not run was attached to an existing account: %v", err)
			}
			if n := w.count(`select count(*) from keel.users where google_sub is not null`); n != 0 {
				t.Fatal("the account was linked")
			}
		})
	}
	// With no existing account, any verified address may create one.
	w := newWorld(t)
	g := newFakeGoogle(t)
	g.enable(w)
	g.set(map[string]any{"sub": "g5", "email": "new@corp.example", "email_verified": true})
	if res, err := g.finish(t, w, meta, ""); err != nil || res.User.Email != "new@corp.example" {
		t.Fatalf("a new account through Google: %+v, %v", res.User, err)
	}
}
