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

	u, err := s.googleAccount(ctx, profile.Sub, strings.TrimSpace(profile.Email), norm, m)
	if err != nil {
		return LoginResult{}, err
	}
	if u.suspended {
		s.event(ctx, s.pool, &u.id, "login_refused_suspended", m, nil)
		return LoginResult{}, ErrSuspended
	}

	// Already logged in as this account: this was a "confirm it's you".
	if sess, _, err := s.Authenticate(ctx, currentSession); err == nil && sess.UserID == u.id {
		fresh, err := s.rotate(ctx, sess, m)
		if err != nil {
			return LoginResult{}, err
		}
		s.event(ctx, s.pool, &u.id, "identity_confirmed", m, map[string]any{"method": "google"})
		return LoginResult{SessionToken: fresh, User: u.public()}, nil
	}

	known, err := s.deviceKnown(ctx, u.id, m.Device)
	if err != nil {
		return LoginResult{}, ErrUnavailable
	}
	return s.startSession(ctx, u, known, m, "google")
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

// googleAccount finds or creates the account for a Google profile: first by
// the Google account's permanent ID, then by address (linking it), and
// otherwise a new account without a password. Accounts exist only for
// verified addresses, and Google has verified this one, so linking by
// address cannot hand an account to a stranger.
func (s *Service) googleAccount(ctx context.Context, sub, email, norm string, m Meta) (*userRow, error) {
	var u *userRow
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if u, err = scanUser(tx.QueryRow(ctx, `select `+userColumns+` from keel.users where google_sub = $1`, sub)); err != nil || u != nil {
			return err
		}
		if u, err = userByEmail(ctx, tx, norm); err != nil {
			return err
		}
		if u != nil {
			if _, err := tx.Exec(ctx, `update keel.users set google_sub = $2, updated_at = $3 where id = $1`, u.id, sub, s.now()); err != nil {
				return err
			}
			u.googleSub = sub
			s.event(ctx, tx, &u.id, "google_linked", m, nil)
			return nil
		}
		u, err = scanUser(tx.QueryRow(ctx, `
			insert into keel.users (email, email_normalized, google_sub, created_at, updated_at)
			values ($1, $2, $3, $4, $4)
			returning `+userColumns, email, norm, sub, s.now()))
		if err != nil {
			return err
		}
		s.event(ctx, tx, &u.id, "signup_verified", m, map[string]any{"method": "google"})
		return nil
	})
	if err != nil {
		return nil, ErrUnavailable
	}
	return u, nil
}
