package auth

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"golang.org/x/oauth2"

	"github.com/freddiehdxd/keel/config"
)

// Google's endpoints, written out here so the Google helper package of
// golang.org/x/oauth2 (and the cloud module it depends on) is not needed.
const (
	googleAuthURL     = "https://accounts.google.com/o/oauth2/v2/auth"
	googleTokenURL    = "https://oauth2.googleapis.com/token"
	googleUserInfoURL = "https://openidconnect.googleapis.com/v1/userinfo"
)

// ErrGoogleUnverified means Google did not confirm an email address for the
// account, so it cannot be used to log in.
var ErrGoogleUnverified = errors.New("Google did not confirm an email address for that account")

// ErrGoogleConflict means the address already has an account that this
// Google account may not be attached to automatically: either the account is
// already linked to a different Google account, or Google does not run the
// address's mailbox and so cannot vouch that it still belongs to the same
// person. The person logs in with their password instead.
var ErrGoogleConflict = errors.New("that email address already has an account; log in with its password")

// GoogleConfig holds the settings for "Continue with Google".
type GoogleConfig struct {
	// ClientID and ClientSecret come from the OAuth client created in the
	// Google Cloud console.
	ClientID     string
	ClientSecret config.Secret
	// AuthURL, TokenURL and UserInfoURL default to Google's. Tests point
	// them at a fake.
	AuthURL, TokenURL, UserInfoURL string
}

// LoadGoogleConfig reads GOOGLE_CLIENT_ID and GOOGLE_CLIENT_SECRET. It
// returns nil when the client ID is not set, which leaves Google login off.
func LoadGoogleConfig(l *config.Loader) *GoogleConfig {
	id := l.String("GOOGLE_CLIENT_ID", config.Optional())
	if id == "" {
		return nil
	}
	return &GoogleConfig{ClientID: id, ClientSecret: l.Secret("GOOGLE_CLIENT_SECRET")}
}

// googleProvider is a configured Google login.
type googleProvider struct {
	oauth       oauth2.Config
	userInfoURL string
	client      *http.Client
}

// oauthStateLife is how long a started Google login may take to come back.
const oauthStateLife = 10 * time.Minute

// EnableGoogle turns on Google login. redirectURL is the site's callback
// address, built from SITE_URL, and must be registered with Google. A nil
// cfg leaves Google login off.
func (s *Service) EnableGoogle(cfg *GoogleConfig, redirectURL string) {
	if cfg == nil {
		return
	}
	or := func(v, fallback string) string {
		if v != "" {
			return v
		}
		return fallback
	}
	s.google = &googleProvider{
		oauth: oauth2.Config{
			ClientID:     cfg.ClientID,
			ClientSecret: cfg.ClientSecret.Reveal(),
			RedirectURL:  redirectURL,
			Scopes:       []string{"openid", "email"},
			Endpoint: oauth2.Endpoint{
				AuthURL:   or(cfg.AuthURL, googleAuthURL),
				TokenURL:  or(cfg.TokenURL, googleTokenURL),
				AuthStyle: oauth2.AuthStyleInParams,
			},
		},
		userInfoURL: or(cfg.UserInfoURL, googleUserInfoURL),
		client:      &http.Client{Timeout: 10 * time.Second},
	}
}

// GoogleEnabled reports whether Google login is on.
func (s *Service) GoogleEnabled() bool { return s.google != nil }

// oauthKey returns the Redis key for a started Google login.
func (s *Service) oauthKey(state string) string { return s.redis.Key("oauth", sessionID(state)) }

// GoogleStart begins a Google login. It returns the address to send the
// browser to and a state value. The caller stores the state in a short-lived
// cookie and passes both the cookie and the state from the callback URL to
// GoogleCallback; the two must match, which ties the login to the browser
// that started it.
//
// The flow is the authorisation-code flow with PKCE: the secret half of the
// PKCE pair stays in Redis for ten minutes and is used once.
func (s *Service) GoogleStart(ctx context.Context) (authURL, state string, err error) {
	if s.google == nil {
		return "", "", errors.New("Google login is not configured")
	}
	state = randomToken()
	verifier := oauth2.GenerateVerifier()
	// The stored value carries its own expiry so the test clock applies too.
	value := verifier + "|" + s.now().Add(oauthStateLife).UTC().Format(time.RFC3339)
	if err := s.redis.Set(ctx, s.oauthKey(state), value, oauthStateLife).Err(); err != nil {
		return "", "", ErrUnavailable
	}
	return s.google.oauth.AuthCodeURL(state, oauth2.S256ChallengeOption(verifier)), state, nil
}

// googleProfile is what Google's userinfo endpoint returns.
type googleProfile struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"`
	// HD is the Google Workspace domain the account belongs to, if any.
	HD string `json:"hd"`
}

// authoritative reports whether Google runs the mailbox for norm, a
// normalised address: a gmail.com address, or an address in the account's
// own Google Workspace domain. Only then does "verified" keep meaning that
// the Google account and the mailbox belong to the same person. For any
// other address it is a fact about the past: the mailbox may have changed
// hands since the Google account verified it.
func (p googleProfile) authoritative(norm string) bool {
	_, domain, _ := strings.Cut(norm, "@")
	switch domain {
	case "gmail.com", "googlemail.com":
		return true
	}
	return p.HD != "" && strings.EqualFold(p.HD, domain)
}

// verified reports whether Google confirmed the address. Google sends a
// boolean; some responses have used the string "true".
func (p googleProfile) verified() bool {
	switch v := p.EmailVerified.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

// GoogleCallback completes a Google login. stateCookie is the value stored
// by the caller at GoogleStart; state and code come from the callback URL.
// currentSession is the visitor's session token if they are already logged
// in, or "".
//
// It returns ErrInvalidToken when the state is wrong, used or expired, or
// Google rejects the code; ErrGoogleUnverified when Google has not confirmed
// the address; ErrSuspended for a suspended account. Otherwise it logs in:
// an account already linked to this Google account, or the account with the
// same address (which becomes linked), or a new account with no password.
// For an account with two-factor login the result carries only PendingToken,
// exactly as after a password (see LoginResult).
//
// When currentSession belongs to that same account, the round trip counts as
// confirming identity: the session is replaced under a new token and
// sensitive actions are allowed for the next few minutes.
func (s *Service) GoogleCallback(ctx context.Context, stateCookie, state, code string, m Meta, currentSession string) (LoginResult, error) {
	if s.google == nil {
		return LoginResult{}, errors.New("Google login is not configured")
	}
	if !validToken(state) || subtle.ConstantTimeCompare([]byte(stateCookie), []byte(state)) != 1 {
		return LoginResult{}, ErrInvalidToken
	}
	value, err := s.redis.GetDel(ctx, s.oauthKey(state)).Result()
	if err != nil {
		if isRedisNil(err) {
			return LoginResult{}, ErrInvalidToken
		}
		return LoginResult{}, ErrUnavailable
	}
	verifier, expires, _ := strings.Cut(value, "|")
	if until, err := time.Parse(time.RFC3339, expires); err != nil || s.now().After(until) {
		return LoginResult{}, ErrInvalidToken
	}

	httpCtx := context.WithValue(ctx, oauth2.HTTPClient, s.google.client)
	token, err := s.google.oauth.Exchange(httpCtx, code, oauth2.VerifierOption(verifier))
	if err != nil {
		var retrieve *oauth2.RetrieveError
		if errors.As(err, &retrieve) && retrieve.Response != nil && retrieve.Response.StatusCode >= 400 && retrieve.Response.StatusCode < 500 {
			// Google said no: a bad or replayed code.
			return LoginResult{}, ErrInvalidToken
		}
		return LoginResult{}, ErrUnavailable
	}
	profile, err := s.googleProfile(ctx, token.AccessToken)
	if err != nil {
		return LoginResult{}, err
	}
	norm, err := NormalizeEmail(profile.Email)
	if profile.Sub == "" || !profile.verified() || err != nil {
		return LoginResult{}, ErrGoogleUnverified
	}

	u, linked, err := s.googleAccount(ctx, profile, norm, m)
	if err != nil {
		return LoginResult{}, err
	}
	if linked {
		// A new way into the account was added: tell its owner.
		s.notify.GoogleLinked(ctx, u.email)
	}
	if u.suspended {
		s.event(ctx, s.pool, &u.id, "login_refused_suspended", m, nil)
		return LoginResult{}, ErrSuspended
	}

	// Already logged in as this account: this was a "confirm it's you". The
	// session keeps its two-factor mark. An admin's acting session is not
	// the account's own and is left alone.
	if sess, _, err := s.Authenticate(ctx, currentSession); err == nil && sess.UserID == u.id && sess.ActingAdmin == 0 {
		fresh, err := s.rotate(ctx, sess, m)
		if err != nil {
			return LoginResult{}, err
		}
		s.event(ctx, s.pool, &u.id, "identity_confirmed", m, map[string]any{"method": "google"})
		return LoginResult{SessionToken: fresh, User: u.public()}, nil
	}

	if u.twoFactor {
		// Google vouched for the first step only; the code is still owed.
		return s.startPending(ctx, u, m, "google")
	}
	known, err := s.deviceKnown(ctx, u.id, m.Device)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	return s.startSession(ctx, u, known, m, "google", false)
}

// googleProfile fetches the profile for an access token. The token came
// straight from Google over TLS, so what the endpoint says about it can be
// believed without checking a signature.
func (s *Service) googleProfile(ctx context.Context, accessToken string) (googleProfile, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.google.userInfoURL, nil)
	if err != nil {
		return googleProfile{}, ErrUnavailable
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	resp, err := s.google.client.Do(req)
	if err != nil {
		return googleProfile{}, ErrUnavailable
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return googleProfile{}, ErrUnavailable
	}
	var p googleProfile
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64<<10)).Decode(&p); err != nil {
		return googleProfile{}, ErrUnavailable
	}
	return p, nil
}

// googleAccount finds or creates the account for a Google profile.
//
//   - An account already linked to this Google account (by its permanent
//     ID) is returned.
//   - Otherwise, an account with the same address is linked, but only when
//     it has no Google account yet and Google runs the address's mailbox
//     (see authoritative). In every other case the answer is
//     ErrGoogleConflict: a linked Google identity is never replaced, and a
//     Google account that merely once verified an outside address is never
//     attached to an existing account.
//   - With no account for the address, one is created without a password.
//
// linked reports whether an existing account gained the Google identity.
func (s *Service) googleAccount(ctx context.Context, p googleProfile, norm string, m Meta) (u *userRow, linked bool, err error) {
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if u, err = scanUser(tx.QueryRow(ctx, `select `+userColumns+` from keel.users where google_sub = $1`, p.Sub)); err != nil || u != nil {
			return err
		}
		if u, err = userByEmail(ctx, tx, norm); err != nil {
			return err
		}
		if u != nil {
			if u.googleSub != "" || !p.authoritative(norm) {
				s.event(ctx, tx, &u.id, "google_link_refused", m, nil)
				return ErrGoogleConflict
			}
			if _, err := tx.Exec(ctx, `update keel.users set google_sub = $2, updated_at = $3 where id = $1 and google_sub is null`, u.id, p.Sub, s.now()); err != nil {
				return err
			}
			u.googleSub = p.Sub
			linked = true
			s.event(ctx, tx, &u.id, "google_linked", m, nil)
			return nil
		}
		u, err = scanUser(tx.QueryRow(ctx, `
			insert into keel.users (email, email_normalized, google_sub, created_at, updated_at)
			values ($1, $2, $3, $4, $4)
			returning `+userColumns, strings.TrimSpace(p.Email), norm, p.Sub, s.now()))
		if err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "signup_verified", m, map[string]any{"method": "google"})
		return nil
	})
	if errors.Is(err, ErrGoogleConflict) {
		// The refusal event was written inside the transaction that is now
		// rolled back; write it again outside.
		if u != nil {
			s.event(ctx, s.pool, &u.id, "google_link_refused", m, nil)
		}
		return nil, false, ErrGoogleConflict
	}
	if err != nil {
		return nil, false, ErrUnavailable
	}
	return u, linked, nil
}
