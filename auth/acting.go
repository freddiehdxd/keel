package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/freddiehdxd/keel/web"
)

const (
	// actingLife is how long an acting session lasts at most.
	actingLife = 30 * time.Minute
	// maxActingReason is how many characters of a reason are kept.
	maxActingReason = 500
)

// ErrActingAsAdmin means the account to act as is an admin. Admins cannot
// act as other admins.
var ErrActingAsAdmin = errors.New("an admin cannot act as another admin")

// ErrTwoFactorRequired means the admin's session has not passed two-factor
// login. StartActing asks for it on every site where two-factor is
// available.
var ErrTwoFactorRequired = errors.New("this needs a session that passed two-factor login")

// StartActing lets an admin use the site as another account, for support.
// It creates a separate session for the target account and returns its
// token. The admin's own session is not touched; the caller decides how the
// browser holds the two.
//
// The session is marked: Session.ActingAdmin is the admin's ID and
// Session.ActingReason the reason, so the site can show a banner on every
// page. It ends after 30 minutes at most, or with StopActing, and stops
// working at once if the admin is suspended or loses the role, if the target
// becomes an admin, or if Options.NoActing is set.
//
// While acting, the admin cannot change the account's password, email
// address or two-factor login, confirm its identity, delete it, or open
// anything behind RequireRole(RoleAdmin), RequireTwoFactor or RequireFresh:
// those return ErrActing or answer 403. Packages that create credentials for
// an account, such as API tokens, must refuse too; see IsActing and
// RefuseActing.
//
// The start is written to the security event log of both accounts, with the
// reason. It returns ErrActingOff when the feature is off, ErrNotAdmin when
// adminSessionToken is not an admin's own session, ErrTwoFactorRequired when
// the site has two-factor and that session did not pass it,
// ErrReasonRequired for an empty reason, ErrUserNotFound, ErrOwnAccount,
// ErrActingAsAdmin, and ErrSuspended for a suspended target.
func (s *Service) StartActing(ctx context.Context, adminSessionToken string, targetUserID int64, reason string, m Meta) (token string, err error) {
	if s.opts.NoActing {
		return "", ErrActingOff
	}
	sess, admin, err := s.Authenticate(ctx, adminSessionToken)
	if errors.Is(err, ErrNoSession) {
		return "", ErrNotAdmin
	}
	if err != nil {
		return "", err
	}
	if sess.ActingAdmin != 0 || admin.Role != RoleAdmin {
		return "", ErrNotAdmin
	}
	if s.box != nil && !sess.TwoFactor {
		return "", ErrTwoFactorRequired
	}
	reason = strings.TrimSpace(cleanText(reason, maxActingReason))
	if reason == "" {
		return "", ErrReasonRequired
	}
	target, err := userByID(ctx, s.pool, targetUserID)
	if err != nil {
		return "", ErrUnavailable
	}
	switch {
	case target == nil:
		return "", ErrUserNotFound
	case target.id == admin.ID:
		return "", ErrOwnAccount
	case target.role == RoleAdmin:
		return "", ErrActingAsAdmin
	case target.suspended:
		return "", ErrSuspended
	}
	now := s.now()
	token, err = s.createSession(ctx, Session{
		UserID:       target.id,
		CreatedAt:    now,
		AuthAt:       now,
		IP:           m.IP,
		UserAgent:    m.UserAgent,
		ActingAdmin:  admin.ID,
		ActingReason: reason,
		Expires:      now.Add(actingLife),
	})
	if err != nil {
		return "", err
	}
	s.actingEvents(ctx, "acting_started", admin.ID, target.id, reason, m)
	return token, nil
}

// StopActing ends an acting session and writes that to the security event
// log of both accounts. actingToken is the token StartActing returned. A
// token that is not a live acting session returns ErrNoSession. An acting
// session that simply runs out after 30 minutes ends without an event.
func (s *Service) StopActing(ctx context.Context, actingToken string, m Meta) error {
	if !validToken(actingToken) {
		return ErrNoSession
	}
	id := sessionID(actingToken)
	fields, err := s.redis.HGetAll(ctx, s.sessionKey(id)).Result()
	if err != nil {
		return ErrUnavailable
	}
	sess := parseSession(id, fields)
	if sess == nil || sess.ActingAdmin == 0 || s.expired(sess) {
		return ErrNoSession
	}
	return s.Logout(ctx, actingToken, m)
}

// actingEvents writes one event to the admin's log and one to the target's.
func (s *Service) actingEvents(ctx context.Context, typ string, adminID, targetID int64, reason string, m Meta) {
	s.event(ctx, s.pool, &adminID, typ, m, map[string]any{"target_user": targetID, "reason": reason})
	s.event(ctx, s.pool, &targetID, typ, m, map[string]any{"by_admin": adminID, "reason": reason})
}

// actingAllowed reports whether an acting session may still be used: the
// feature is on, the target is not an admin, and the admin behind it is
// still an admin in good standing.
func (s *Service) actingAllowed(ctx context.Context, sess *Session, target *userRow) (bool, error) {
	if s.opts.NoActing || target.role == RoleAdmin {
		return false, nil
	}
	admin, err := userByID(ctx, s.pool, sess.ActingAdmin)
	if err != nil {
		return false, err
	}
	return admin != nil && !admin.suspended && admin.role == RoleAdmin, nil
}

// IsActing reports whether the request's session belongs to an admin acting
// as the account. LoadUser must have run. Code that hands out something
// lasting in the account's name, such as an API token, checks it and
// refuses.
func IsActing(ctx context.Context) bool {
	sess := CurrentSession(ctx)
	return sess != nil && sess.ActingAdmin != 0
}

// RefuseActing answers 403 to a request made by an admin acting as an
// account, and lets every other request through. Put it in front of routes
// that an acting admin must not use.
func RefuseActing(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if IsActing(r.Context()) {
			web.Error(w, r, http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}
