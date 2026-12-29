// Package settings holds the few settings an operator changes while the
// site is running: the site's name, feature switches, maintenance mode.
// They live in Postgres, so a change takes effect on every server within a
// few seconds and needs no deploy.
//
// Settings that are secret, or that the site cannot start without, do not
// belong here: those come from the environment through the config package.
package settings

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/web"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the settings table.
var Migrations = db.Source{Name: "keel/settings", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(f embed.FS, dir string) fs.FS {
	sub, err := fs.Sub(f, dir)
	if err != nil {
		panic(err)
	}
	return sub
}

// MaintenanceKey is the setting that turns maintenance mode on ("true").
const MaintenanceKey = "maintenance"

// ErrInvalid means a setting's key or value cannot be stored.
var ErrInvalid = errors.New("settings: the key or the value cannot be stored")

// validKey is what a setting's key may look like.
var validKey = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

// maxValue is the longest value a setting may have.
const maxValue = 4000

// Options are the settings of a Store. The zero value is the default.
type Options struct {
	// TTL is how long values are remembered before the table is read
	// again. A change shows everywhere within this time. Default 5 seconds.
	TTL time.Duration
	// Now replaces the clock in tests.
	Now func() time.Time
}

// Store reads and writes settings. Create one with New and share it.
type Store struct {
	pool *pgxpool.Pool
	o    Options

	mu     sync.Mutex
	values map[string]string
	loaded time.Time
}

// New returns a Store. pool must have had Migrations applied.
func New(pool *pgxpool.Pool, o Options) *Store {
	if o.TTL <= 0 {
		o.TTL = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	return &Store{pool: pool, o: o}
}

// all returns every stored value, reading the table when what is
// remembered is older than the TTL. If the table cannot be read, the last
// values are used: a database hiccup must not flip a switch.
func (s *Store) all(ctx context.Context) map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.o.Now()
	if s.values != nil && now.Sub(s.loaded) < s.o.TTL {
		return s.values
	}
	// The read has a short limit of its own, and a failed read is not
	// tried again until the TTL has passed: while the database is having
	// trouble, requests must not queue up behind this one query.
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	s.loaded = now
	rows, err := s.pool.Query(ctx, `select key, value from keel.settings`)
	if err == nil {
		values := map[string]string{}
		for rows.Next() {
			var k, v string
			if err = rows.Scan(&k, &v); err != nil {
				break
			}
			values[k] = v
		}
		rows.Close()
		if err == nil && rows.Err() == nil {
			s.values, s.loaded = values, now
		}
	}
	if s.values == nil {
		return map[string]string{}
	}
	return s.values
}

// String returns a setting's value, or def when it has never been set.
func (s *Store) String(ctx context.Context, key, def string) string {
	if v, ok := s.all(ctx)[key]; ok {
		return v
	}
	return def
}

// Bool reports whether a setting is switched on. A setting that has never
// been set is off.
func (s *Store) Bool(ctx context.Context, key string) bool {
	return s.all(ctx)[key] == "true"
}

// Set stores a value. by is the account making the change, or 0 for a
// command. The change shows at once on this server and within the TTL on
// the others.
func (s *Store) Set(ctx context.Context, key, value string, by int64) error {
	if !validKey.MatchString(key) || len(value) > maxValue || strings.ContainsRune(value, 0) {
		return ErrInvalid
	}
	var actor *int64
	if by != 0 {
		actor = &by
	}
	if _, err := s.pool.Exec(ctx, `
		insert into keel.settings (key, value, updated_at, updated_by) values ($1, $2, $3, $4)
		on conflict (key) do update set value = excluded.value, updated_at = excluded.updated_at, updated_by = excluded.updated_by`,
		key, value, s.o.Now(), actor); err != nil {
		return err
	}
	s.forget()
	return nil
}

// SetBool switches a setting on or off.
func (s *Store) SetBool(ctx context.Context, key string, on bool, by int64) error {
	if on {
		return s.Set(ctx, key, "true", by)
	}
	return s.Set(ctx, key, "false", by)
}

// forget makes the next read go to the table.
func (s *Store) forget() {
	s.mu.Lock()
	s.loaded = time.Time{}
	s.mu.Unlock()
}

// MaintenanceOptions shape the Maintenance middleware.
type MaintenanceOptions struct {
	// Allow reports that a request may pass during maintenance: usually
	// "the visitor is an admin". Nil lets nobody through.
	Allow func(r *http.Request) bool
	// Exempt are path prefixes that stay up: the login page, the admin,
	// static files, health checks.
	Exempt []string
	// RetryAfter is what the answer tells clients to wait. Default five
	// minutes.
	RetryAfter time.Duration
}

// Maintenance answers 503 with the site's own error page while the
// maintenance setting is on, to everyone Allow does not let through, on
// every path that is not exempt. Put it after the middleware that loads the
// current user, so Allow can tell an admin from a visitor.
func Maintenance(s *Store, o MaintenanceOptions) func(http.Handler) http.Handler {
	if o.RetryAfter <= 0 {
		o.RetryAfter = 5 * time.Minute
	}
	retry := strconv.Itoa(int(o.RetryAfter.Seconds()))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if exempt(r.URL.Path, o.Exempt) || !s.Bool(r.Context(), MaintenanceKey) || (o.Allow != nil && o.Allow(r)) {
				next.ServeHTTP(w, r)
				return
			}
			w.Header().Set("Retry-After", retry)
			w.Header().Set("Cache-Control", "no-store")
			web.Error(w, r, http.StatusServiceUnavailable)
		})
	}
}

// exempt reports whether path is one of the prefixes or under one.
func exempt(path string, prefixes []string) bool {
	for _, p := range prefixes {
		p = strings.TrimSuffix(p, "/")
		if p != "" && (path == p || strings.HasPrefix(path, p+"/")) {
			return true
		}
	}
	return false
}
