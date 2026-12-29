package auth

import (
	"context"
	"encoding/hex"
	"errors"
	"sort"
	"strconv"
	"time"

	"github.com/redis/go-redis/v9"
)

// Session is one login on one browser.
type Session struct {
	// ID identifies the session in lists and in "end this session". It is
	// derived from the session's secret and cannot be turned back into it.
	ID string
	// UserID is the account the session belongs to.
	UserID int64
	// CreatedAt is when the login happened.
	CreatedAt time.Time
	// LastSeen is when the session was last used, to the minute.
	LastSeen time.Time
	// AuthAt is when the person last proved who they are: at login, or when
	// confirming before a sensitive action.
	AuthAt time.Time
	// IP and UserAgent are from the login request.
	IP        string
	UserAgent string
	// Pending means a second login step is still owed. Nothing sets it yet;
	// two-factor login uses it in a later phase, and a pending session is
	// never treated as logged in.
	Pending bool
	// Current marks the session the request itself is using, in lists.
	Current bool
}

// touchEvery is how often LastSeen is updated. Writing on every request
// would be wasteful; a minute is fine for "last used".
const touchEvery = time.Minute

// sessionID returns the public ID, and Redis key part, for a session token.
func sessionID(token string) string { return hex.EncodeToString(tokenHash(token)) }

// sessionKey returns the Redis key of a session.
func (s *Service) sessionKey(id string) string { return s.redis.Key("sess", id) }

// userSessionsKey returns the Redis key of the set of a user's session IDs.
func (s *Service) userSessionsKey(userID int64) string {
	return s.redis.Key("usess", strconv.FormatInt(userID, 10))
}

// ttl returns how long a session's Redis key should live from now: the idle
// timeout, cut short by what is left of the total lifetime.
func (s *Service) ttl(created time.Time) time.Duration {
	left := created.Add(s.opts.MaxLifetime).Sub(s.now())
	return max(time.Second, min(s.opts.IdleTimeout, left))
}

// createSession stores a new session and returns its secret token.
func (s *Service) createSession(ctx context.Context, userID int64, created, authAt time.Time, m Meta) (string, error) {
	token := randomToken()
	id := sessionID(token)
	now := s.now()
	pipe := s.redis.TxPipeline()
	// Times are kept in milliseconds so they can be compared with the
	// account's sessions_valid_after.
	pipe.HSet(ctx, s.sessionKey(id), map[string]any{
		"uid":     userID,
		"created": created.UnixMilli(),
		"seen":    now.UnixMilli(),
		"auth":    authAt.UnixMilli(),
		"ip":      cleanText(m.IP, 64),
		"ua":      cleanText(m.UserAgent, maxUserAgent),
		"pending": 0,
	})
	pipe.Expire(ctx, s.sessionKey(id), s.ttl(created))
	pipe.SAdd(ctx, s.userSessionsKey(userID), id)
	pipe.Expire(ctx, s.userSessionsKey(userID), s.opts.MaxLifetime)
	if _, err := pipe.Exec(ctx); err != nil {
		return "", ErrUnavailable
	}
	return token, nil
}

// parseSession turns a Redis hash into a Session, or nil if it is malformed.
func parseSession(id string, fields map[string]string) *Session {
	if len(fields) == 0 {
		return nil
	}
	num := func(name string) (int64, bool) {
		n, err := strconv.ParseInt(fields[name], 10, 64)
		return n, err == nil
	}
	uid, ok1 := num("uid")
	created, ok2 := num("created")
	seen, ok3 := num("seen")
	auth, ok4 := num("auth")
	if !(ok1 && ok2 && ok3 && ok4) {
		return nil
	}
	return &Session{
		ID:        id,
		UserID:    uid,
		CreatedAt: time.UnixMilli(created).UTC(),
		LastSeen:  time.UnixMilli(seen).UTC(),
		AuthAt:    time.UnixMilli(auth).UTC(),
		IP:        fields["ip"],
		UserAgent: fields["ua"],
		Pending:   fields["pending"] == "1",
	}
}

// expired reports whether a session has outlived either limit.
func (s *Service) expired(sess *Session) bool {
	now := s.now()
	return now.Sub(sess.LastSeen) > s.opts.IdleTimeout || now.Sub(sess.CreatedAt) > s.opts.MaxLifetime
}

// dropSession deletes one session.
func (s *Service) dropSession(ctx context.Context, userID int64, id string) error {
	pipe := s.redis.TxPipeline()
	pipe.Del(ctx, s.sessionKey(id))
	pipe.SRem(ctx, s.userSessionsKey(userID), id)
	if _, err := pipe.Exec(ctx); err != nil {
		return ErrUnavailable
	}
	return nil
}

// Authenticate returns the session and account for a session token. It
// returns ErrNoSession when the token is malformed, unknown, expired, or
// belongs to an account that no longer exists or is suspended: in every one
// of those cases the visitor is simply logged out. It returns ErrUnavailable
// when Redis or Postgres cannot be reached, which callers must not treat as
// either logged in or logged out.
func (s *Service) Authenticate(ctx context.Context, token string) (*Session, *User, error) {
	if !validToken(token) {
		return nil, nil, ErrNoSession
	}
	id := sessionID(token)
	fields, err := s.redis.HGetAll(ctx, s.sessionKey(id)).Result()
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	sess := parseSession(id, fields)
	if sess == nil {
		return nil, nil, ErrNoSession
	}
	if s.expired(sess) || sess.Pending {
		if s.expired(sess) {
			_ = s.dropSession(ctx, sess.UserID, id)
		}
		return nil, nil, ErrNoSession
	}
	u, err := userByID(ctx, s.pool, sess.UserID)
	if err != nil {
		return nil, nil, ErrUnavailable
	}
	// A session from before the password last changed is dead even if the
	// session store was unreachable when it should have been deleted.
	if u == nil || u.suspended || (u.validAfter != nil && sess.AuthAt.Before(u.validAfter.Truncate(time.Millisecond))) {
		_ = s.dropSession(ctx, sess.UserID, id)
		return nil, nil, ErrNoSession
	}
	if now := s.now(); now.Sub(sess.LastSeen) >= touchEvery {
		pipe := s.redis.TxPipeline()
		pipe.HSet(ctx, s.sessionKey(id), "seen", now.UnixMilli())
		pipe.Expire(ctx, s.sessionKey(id), s.ttl(sess.CreatedAt))
		if _, err := pipe.Exec(ctx); err != nil {
			return nil, nil, ErrUnavailable
		}
		sess.LastSeen = now
	}
	sess.Current = true
	return sess, u.public(), nil
}

// rotate replaces a session with a new one under a new secret, keeping its
// start time and marking the person as freshly authenticated. A new ID is
// issued whenever privileges change, so an ID that leaked earlier is useless
// afterwards.
func (s *Service) rotate(ctx context.Context, sess *Session, m Meta) (string, error) {
	token, err := s.createSession(ctx, sess.UserID, sess.CreatedAt, s.now(), Meta{IP: sess.IP, UserAgent: sess.UserAgent})
	if err != nil {
		return "", err
	}
	if err := s.dropSession(ctx, sess.UserID, sess.ID); err != nil {
		return "", err
	}
	return token, nil
}

// Logout ends the session with this token. A token that is not a session is
// not an error.
func (s *Service) Logout(ctx context.Context, token string, m Meta) error {
	if !validToken(token) {
		return nil
	}
	id := sessionID(token)
	uid, err := s.redis.HGet(ctx, s.sessionKey(id), "uid").Int64()
	if errors.Is(err, redis.Nil) {
		return nil
	}
	if err != nil {
		return ErrUnavailable
	}
	if err := s.dropSession(ctx, uid, id); err != nil {
		return err
	}
	s.event(ctx, s.pool, &uid, "logout", m, nil)
	return nil
}

// sessionIDs returns the IDs in a user's session set.
func (s *Service) sessionIDs(ctx context.Context, userID int64) ([]string, error) {
	ids, err := s.redis.SMembers(ctx, s.userSessionsKey(userID)).Result()
	if err != nil {
		return nil, ErrUnavailable
	}
	return ids, nil
}

// Sessions lists the account's active sessions, most recently used first.
// currentToken is the session making the request; it is marked Current.
func (s *Service) Sessions(ctx context.Context, u *User, currentToken string) ([]Session, error) {
	ids, err := s.sessionIDs(ctx, u.ID)
	if err != nil {
		return nil, err
	}
	current := ""
	if validToken(currentToken) {
		current = sessionID(currentToken)
	}
	var out []Session
	for _, id := range ids {
		fields, err := s.redis.HGetAll(ctx, s.sessionKey(id)).Result()
		if err != nil {
			return nil, ErrUnavailable
		}
		sess := parseSession(id, fields)
		if sess == nil || sess.UserID != u.ID || s.expired(sess) {
			// The session ended by itself; tidy the index.
			_ = s.dropSession(ctx, u.ID, id)
			continue
		}
		sess.Current = id == current
		out = append(out, *sess)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastSeen.Equal(out[j].LastSeen) {
			return out[i].LastSeen.After(out[j].LastSeen)
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// validSessionID reports whether s has the shape of a session's public ID.
func validSessionID(s string) bool {
	if len(s) != 64 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// EndSession ends one of the account's sessions, by the ID from Sessions. An
// ID that is not one of this account's sessions is ignored, so one account
// can never end another's session.
func (s *Service) EndSession(ctx context.Context, u *User, id string, m Meta) error {
	if !validSessionID(id) {
		return nil
	}
	member, err := s.redis.SIsMember(ctx, s.userSessionsKey(u.ID), id).Result()
	if err != nil {
		return ErrUnavailable
	}
	if !member {
		return nil
	}
	if err := s.dropSession(ctx, u.ID, id); err != nil {
		return err
	}
	s.event(ctx, s.pool, &u.ID, "session_ended", m, nil)
	return nil
}

// EndOtherSessions ends every session of the account except the one with
// currentToken ("log out everywhere else").
func (s *Service) EndOtherSessions(ctx context.Context, u *User, currentToken string, m Meta) error {
	keep := ""
	if validToken(currentToken) {
		keep = sessionID(currentToken)
	}
	if err := s.endSessions(ctx, u.ID, keep); err != nil {
		return err
	}
	s.event(ctx, s.pool, &u.ID, "sessions_ended", m, nil)
	return nil
}

// endSessions deletes every session of a user except keep (which may be "").
func (s *Service) endSessions(ctx context.Context, userID int64, keep string) error {
	ids, err := s.sessionIDs(ctx, userID)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if id == keep {
			continue
		}
		if err := s.dropSession(ctx, userID, id); err != nil {
			return err
		}
	}
	return nil
}
