// Package auth is the account logic: sign up, log in, log out, password
// reset, email verification, change email, change password, delete account,
// Google login, sessions and roles.
//
// It contains no HTML and sends no email itself. Screens and handlers live in
// the authweb package; email goes through the Notifier interface. A site can
// therefore use auth with its own screens, or behind a JSON API.
//
// Every flow is written so that its result does not depend on whether an
// email address has an account, apart from what the owner of the address
// learns by email.
package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/mail"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/kredis"
	"github.com/freddiehdxd/keel/ratelimit"
)

// Errors returned by the flows. Handlers map them to messages; none of them
// reveals whether an address has an account.
var (
	// ErrInvalidCredentials is the one answer for a wrong address and a
	// wrong password alike.
	ErrInvalidCredentials = errors.New("the email address or password is incorrect")
	// ErrInvalidToken means a link was wrong, already used or expired.
	ErrInvalidToken = errors.New("this link is not valid any more")
	// ErrWeakPassword means a new password did not pass CheckPassword. The
	// error returned wraps it with what to fix.
	ErrWeakPassword = errors.New("that password cannot be used")
	// ErrInvalidEmail means the text is not an email address Keel accepts.
	ErrInvalidEmail = errors.New("that is not a valid email address")
	// ErrRecentAuthRequired means the action needs a login within the last
	// few minutes; the person confirms their identity and tries again.
	ErrRecentAuthRequired = errors.New("please confirm it is you first")
	// ErrSuspended means the password was right but the account is
	// suspended.
	ErrSuspended = errors.New("this account is suspended")
	// ErrNoSession means there is no valid session: the visitor is logged
	// out.
	ErrNoSession = errors.New("not logged in")
	// ErrUnavailable means Redis or Postgres could not be reached. Callers
	// answer 503; they never treat it as "allowed".
	ErrUnavailable = errors.New("the service is temporarily unavailable")
)

// TooManyAttemptsError means the address or client must wait before trying
// again.
type TooManyAttemptsError struct {
	// RetryAfter is how long to wait.
	RetryAfter time.Duration
}

// Error implements error.
func (e *TooManyAttemptsError) Error() string {
	return fmt.Sprintf("too many attempts; try again in %s", e.RetryAfter.Round(time.Second))
}

// Role is what an account may do.
type Role string

// The two roles. Sites that need finer permissions build them on top.
const (
	RoleUser  Role = "user"
	RoleAdmin Role = "admin"
)

// User is an account. A User exists only for a verified email address.
type User struct {
	// ID is the account's permanent number. Keep it out of public URLs: it
	// hints at how many accounts exist.
	ID int64
	// Email is the address as its owner typed it.
	Email string
	// Role is the account's role.
	Role Role
	// Suspended accounts cannot log in.
	Suspended bool
	// HasPassword is false for an account that only logs in through Google.
	HasPassword bool
	// GoogleLinked reports whether a Google account is linked.
	GoogleLinked bool
	// CreatedAt is when the address was verified.
	CreatedAt time.Time
}

// Meta is what a flow knows about the request it serves, for the security
// event log, the "new login" email and the limits.
type Meta struct {
	// IP is the visitor's address, from web.ClientIPFrom.
	IP string
	// UserAgent is the browser's User-Agent header.
	UserAgent string
	// Device is the value of the device cookie, or "" if the browser has
	// none.
	Device string
}

// Notifier sends the emails the flows call for. authweb provides one built
// on the mail package. Every method must return quickly and must not fail
// the flow: delivery happens in the background.
type Notifier interface {
	// VerifySignUp sends the link that completes a sign-up.
	VerifySignUp(ctx context.Context, to, token string)
	// AccountExists tells the owner of an address that someone tried to sign
	// up or switch to it, and that they already have an account.
	AccountExists(ctx context.Context, to string)
	// PasswordReset sends the link that sets a new password.
	PasswordReset(ctx context.Context, to, token string)
	// PasswordChanged tells the owner their password was changed.
	PasswordChanged(ctx context.Context, to string)
	// NewLogin tells the owner about a login from a browser not seen before.
	NewLogin(ctx context.Context, to string, m Meta, at time.Time)
	// ConfirmEmailChange sends the confirmation link to the new address.
	ConfirmEmailChange(ctx context.Context, toNew, token string)
	// EmailChanged tells the old address that the account's email changed.
	EmailChanged(ctx context.Context, toOld string)
	// GoogleLinked tells the owner that a Google account can now log in to
	// their account.
	GoogleLinked(ctx context.Context, to string)
}

// Options are the settings of a Service. The zero value is the default.
type Options struct {
	// IdleTimeout ends a session that has not been used for this long.
	// Default 14 days.
	IdleTimeout time.Duration
	// MaxLifetime ends a session this long after login, used or not.
	// Default 60 days.
	MaxLifetime time.Duration
	// RecentAuth is how recently the person must have logged in, or
	// confirmed it is them, for sensitive actions. Default 10 minutes.
	RecentAuth time.Duration
	// Password holds the argon2id settings.
	Password PasswordParams
	// Insecure drops the Secure flag and the __Host- prefix from cookies so
	// they work over plain HTTP on a developer's machine. Set it only from
	// devmode.Enabled.
	Insecure bool
	// Now replaces the clock in tests.
	Now func() time.Time
}

// withDefaults fills in unset fields.
func (o Options) withDefaults() Options {
	if o.IdleTimeout <= 0 {
		o.IdleTimeout = 14 * 24 * time.Hour
	}
	if o.MaxLifetime <= 0 {
		o.MaxLifetime = 60 * 24 * time.Hour
	}
	if o.RecentAuth <= 0 {
		o.RecentAuth = 10 * time.Minute
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return o
}

// Service runs the account flows. Create one with New and share it.
type Service struct {
	pool   *pgxpool.Pool
	redis  *kredis.Client
	limits *ratelimit.Limiter
	notify Notifier
	log    *slog.Logger
	opts   Options
	hasher *hasher
	// dummyHash is verified against when an address has no account, so that
	// an unknown address costs the same time as a wrong password.
	dummyHash string
	onDelete  []func(ctx context.Context, tx pgx.Tx, userID int64) error
	google    *googleProvider
}

// New returns a Service. pool must have had Migrations applied.
func New(pool *pgxpool.Pool, r *kredis.Client, limits *ratelimit.Limiter, n Notifier, log *slog.Logger, o Options) *Service {
	o = o.withDefaults()
	s := &Service{pool: pool, redis: r, limits: limits, notify: n, log: log, opts: o, hasher: newHasher(o.Password)}
	// The dummy hash uses the same settings as real ones. Its password is
	// random and thrown away, so nothing can ever match it.
	hash, err := s.hasher.hash(context.Background(), randomToken())
	if err != nil {
		panic("auth: could not prepare the dummy password hash: " + err.Error())
	}
	s.dummyHash = hash
	return s
}

// now returns the current time.
func (s *Service) now() time.Time { return s.opts.Now() }

// OnDelete registers a function that runs inside the transaction that
// deletes an account, before the user row is removed. A site uses it to
// delete or anonymise its own data for that user. If it returns an error the
// account is not deleted.
func (s *Service) OnDelete(fn func(ctx context.Context, tx pgx.Tx, userID int64) error) {
	s.onDelete = append(s.onDelete, fn)
}

// NormalizeEmail turns what someone typed into the form Keel compares and
// stores as unique: surrounding spaces removed and everything lower-cased.
// Nothing else is changed; dots and plus tags are kept, because the rules
// for those differ between providers.
//
// It accepts a plain address only (no display name, no quoted local part, no
// address literal), with a domain that has at least one dot, and returns
// ErrInvalidEmail for anything else. Only ASCII is accepted: mail to
// addresses with other letters cannot be delivered without extensions most
// servers lack, and some of those letters lower-case to, or look like, ASCII
// ones, which would let two different addresses pass for the same account.
func NormalizeEmail(s string) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 254 || strings.ContainsFunc(s, func(r rune) bool { return r <= 0x20 || r >= 0x7f }) {
		return "", ErrInvalidEmail
	}
	if strings.ContainsAny(s, `"<>(),;:[]\`) {
		return "", ErrInvalidEmail
	}
	addr, err := mail.ParseAddress(s)
	if err != nil || addr.Address != s {
		return "", ErrInvalidEmail
	}
	local, domain, ok := strings.Cut(s, "@")
	if !ok || local == "" || len(local) > 64 || strings.Contains(domain, "@") {
		return "", ErrInvalidEmail
	}
	labels := strings.Split(domain, ".")
	if len(labels) < 2 {
		return "", ErrInvalidEmail
	}
	for _, label := range labels {
		if label == "" || len(label) > 63 || strings.HasPrefix(label, "-") || strings.HasSuffix(label, "-") {
			return "", ErrInvalidEmail
		}
	}
	return strings.ToLower(s), nil
}
