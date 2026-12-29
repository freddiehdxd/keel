// Package api is what a site needs to offer a JSON API next to its HTML
// pages: personal access tokens, the middleware that checks them, and helpers
// for reading and writing JSON.
//
// # Tokens
//
// A token is "kpat_" followed by 32 random bytes. Its owner sees it once,
// when it is made; the database keeps only its SHA-256. A token belongs to
// one account, may carry scopes from the list the site offers, may expire,
// and can be revoked at any time. The screens that let an account manage its
// tokens are in package apiweb.
//
// # The bearer check
//
// Service.Authenticate reads "Authorization: Bearer kpat_..." and puts the
// token's account in the request context exactly where the HTML site's
// session puts it, so auth.CurrentUser, and every handler and package built
// on it (storageweb, for one), works for both:
//
//	r.Route("/api/v1", func(r chi.Router) {
//		r.Use(tokens.Limit(limiter, 300)) // by address, before the token is checked
//		r.Use(tokens.Authenticate)
//		r.Use(tokens.Limit(limiter, 120)) // by token
//		r.NotFound(api.NotFound)
//		r.MethodNotAllowed(api.MethodNotAllowed)
//		r.Get("/me", me)
//		r.With(api.RequireScope("files:write")).Post("/files", addFile)
//	})
//
// A route behind Authenticate is bearer only. A session cookie does not log
// anyone in there, even when the site loads sessions for every route: a
// request without a good token gets 401 whatever cookies it carries, and a
// request with one has no session (auth.CurrentSession is nil), so it can
// never pass for a recent login.
//
// # Requests from other sites
//
// Because the API never reads the cookie, a page on another site has nothing
// to ride on: a request it makes a visitor's browser send carries no token.
// That is what keeps the API free of cross-site request forgery; it needs no
// token in a form.
//
// The site's web.CSRF still covers the API routes, as it covers every route.
// It refuses a state-changing request that a browser labels as coming from
// another origin, and lets through a request with neither a Sec-Fetch-Site
// nor an Origin header, which is what a script, a command-line tool or a
// mobile app sends. So API clients that are not browsers need nothing
// special. A page on another origin cannot call the API from the browser:
// web.CSRF refuses its POST, PUT, PATCH and DELETE requests, and Keel
// answers no CORS preflight, so the browser will not send the Authorization
// header either. The API is for programs, not for other sites' pages.
//
// # Errors
//
// Every error, from the middleware and from the helpers, has one shape:
//
//	{"error":{"code":"unauthorized","message":"A valid access token is required. ..."}}
//
// code is for programs and does not change; message is for the person
// reading it.
package api

import (
	"embed"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the table this package owns. List
// it after auth.Migrations among the sources a site passes to db.Migrate:
// tokens belong to accounts.
var Migrations = db.Source{Name: "keel/api", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// Errors returned by the token methods.
var (
	// ErrName means the token's name is empty, longer than 80 characters or
	// holds a control character.
	ErrName = errors.New("api: a token needs a name of 1 to 80 characters")
	// ErrUnknownScope means a scope was asked for that the site does not
	// offer.
	ErrUnknownScope = errors.New("api: that scope is not offered")
	// ErrExpiry means the expiry asked for is not in the future.
	ErrExpiry = errors.New("api: the expiry must be in the future")
	// ErrTooMany means the account already holds Options.MaxPerUser tokens
	// that work.
	ErrTooMany = errors.New("api: this account has as many tokens as it may have")
	// ErrNoAccount means the account a token was asked for does not exist.
	ErrNoAccount = errors.New("api: no such account")
	// ErrNotFound means the account has no working token with that id. It
	// is the one answer for an id that does not exist, one that belongs to
	// another account and one that is already revoked.
	ErrNotFound = errors.New("api: no such token")
)

// Scope is one thing a token may be allowed to do. A site lists the scopes
// it offers in Options; a route asks for one with RequireScope.
type Scope struct {
	// Name is what is stored and checked, such as "files:read". Lower-case
	// letters, digits, ":", ".", "-" and "_", at most 64 characters.
	Name string
	// Description says what the scope allows, for the person choosing it.
	Description string
}

// Options are the settings of a Service. The zero value is the default.
type Options struct {
	// Scopes are the scopes the site offers, in the order they are shown. A
	// token can only be given scopes from this list.
	Scopes []Scope
	// MaxPerUser is how many working tokens one account may hold. Default
	// 20.
	MaxPerUser int
	// Now replaces the clock in tests.
	Now func() time.Time
}

// scopeName is what a scope's name must look like.
var scopeName = regexp.MustCompile(`^[a-z0-9][a-z0-9:._-]{0,63}$`)

// Service makes, lists, revokes and checks access tokens. Create one with
// New and share it.
type Service struct {
	pool   *pgxpool.Pool
	log    *slog.Logger
	opts   Options
	scopes map[string]int // name to position in opts.Scopes
}

// New returns a Service. pool must have had auth.Migrations and Migrations
// applied. It panics if a scope's name is not usable or is listed twice:
// that is a mistake in the site's code, best found at startup.
func New(pool *pgxpool.Pool, log *slog.Logger, o Options) *Service {
	if o.MaxPerUser <= 0 {
		o.MaxPerUser = 20
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	o.Scopes = append([]Scope(nil), o.Scopes...)
	s := &Service{pool: pool, log: log, opts: o, scopes: make(map[string]int, len(o.Scopes))}
	for i, sc := range o.Scopes {
		if !scopeName.MatchString(sc.Name) {
			panic("api.New: the scope name " + sc.Name + " is not usable: use lower-case letters, digits, \":\", \".\", \"-\" and \"_\"")
		}
		if _, twice := s.scopes[sc.Name]; twice {
			panic("api.New: the scope " + sc.Name + " is listed twice")
		}
		s.scopes[sc.Name] = i
	}
	return s
}

// Scopes returns the scopes the site offers, in the order given to New.
func (s *Service) Scopes() []Scope { return append([]Scope(nil), s.opts.Scopes...) }

// now returns the current time, to the microsecond, which is what the
// database keeps.
func (s *Service) now() time.Time { return s.opts.Now().Truncate(time.Microsecond) }
