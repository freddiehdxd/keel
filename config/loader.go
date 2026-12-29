// Package config loads typed settings from environment variables and fails
// fast, listing every problem at once, when something is missing or invalid.
//
// A server binary reads the process environment only; it never reads a .env
// file. In development the dev runner reads .env and passes the values to the
// processes it starts. In production systemd supplies the environment.
//
// Each package that needs settings defines its own config struct and a
// function that fills it from a Loader, so a site only configures the
// packages it uses:
//
//	l := config.NewLoader()
//	dbCfg := db.LoadConfig(l)
//	webCfg := web.LoadConfig(l)
//	if err := l.Err(); err != nil {
//		log.Fatal(err)
//	}
package config

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"time"
)

// Env is the mode a program runs in.
type Env string

// The three modes. An unset KEEL_ENV means Production, the strict mode, so a
// server can never run in development mode by accident.
const (
	Development Env = "development"
	Test        Env = "test"
	Production  Env = "production"
)

// EnvKey is the environment variable that selects the mode.
const EnvKey = "KEEL_ENV"

// Loader reads settings and collects every problem it meets, so that one
// startup failure lists all of them. Problem messages name the setting and
// never include its value.
type Loader struct {
	lookup   func(string) (string, bool)
	problems []string
	seen     map[string]bool
}

// NewLoader returns a Loader that reads the process environment.
func NewLoader() *Loader { return NewLoaderFrom(os.LookupEnv) }

// NewLoaderFrom returns a Loader that reads settings through lookup. Tests and
// the dev runner use it to supply values that are not in the process
// environment.
func NewLoaderFrom(lookup func(string) (string, bool)) *Loader {
	return &Loader{lookup: lookup, seen: map[string]bool{}}
}

// spec is how one setting should be read.
type spec struct {
	def      string
	hasDef   bool
	optional bool
}

// Option changes how one setting is read. Without options a setting is
// required.
type Option func(*spec)

// Default makes a setting optional and uses v when it is unset or empty. v is
// parsed the same way a real value would be.
func Default(v string) Option {
	return func(s *spec) { s.def, s.hasDef = v, true }
}

// Optional makes a setting optional with no default: when unset, the typed
// zero value is returned.
func Optional() Option {
	return func(s *spec) { s.optional = true }
}

// Problem records a validation problem found by a package's LoadConfig, so it
// is reported together with everything else by Err. The message must name the
// setting and must not contain its value.
func (l *Loader) Problem(message string) { l.fail(message) }

// fail records one problem, once per message.
func (l *Loader) fail(msg string) {
	if l.seen[msg] {
		return
	}
	l.seen[msg] = true
	l.problems = append(l.problems, msg)
}

// get returns the trimmed value for key, applying opts. ok is false when the
// setting is absent and has no default; a required absence is recorded.
func (l *Loader) get(key string, opts []Option) (value string, ok bool) {
	var s spec
	for _, o := range opts {
		o(&s)
	}
	raw, _ := l.lookup(key)
	raw = strings.TrimSpace(raw)
	if raw != "" {
		return raw, true
	}
	if s.hasDef {
		return s.def, true
	}
	if !s.optional {
		l.fail(key + " is required but not set")
	}
	return "", false
}

// String returns a text setting with surrounding whitespace removed.
func (l *Loader) String(key string, opts ...Option) string {
	v, _ := l.get(key, opts)
	return v
}

// Secret returns a setting that must never be printed. See Secret.
func (l *Loader) Secret(key string, opts ...Option) Secret {
	v, _ := l.get(key, opts)
	return Secret(v)
}

// Int returns a whole-number setting.
func (l *Loader) Int(key string, opts ...Option) int {
	v, ok := l.get(key, opts)
	if !ok {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		l.fail(key + " must be a whole number")
		return 0
	}
	return n
}

// Bool returns a true/false setting. It accepts the forms strconv.ParseBool
// accepts: 1, t, true, 0, f, false, in any letter case.
func (l *Loader) Bool(key string, opts ...Option) bool {
	v, ok := l.get(key, opts)
	if !ok {
		return false
	}
	b, err := strconv.ParseBool(strings.ToLower(v))
	if err != nil {
		l.fail(key + " must be true or false")
		return false
	}
	return b
}

// Duration returns a duration setting written in Go's form, such as "15s" or
// "1m30s".
func (l *Loader) Duration(key string, opts ...Option) time.Duration {
	v, ok := l.get(key, opts)
	if !ok {
		return 0
	}
	d, err := time.ParseDuration(v)
	if err != nil {
		l.fail(key + ` must be a duration such as "15s" or "2m"`)
		return 0
	}
	return d
}

// Env returns the mode from KEEL_ENV. Unset or empty means Production. Any
// other unknown value is recorded as a problem and treated as Production.
func (l *Loader) Env() Env {
	raw, _ := l.lookup(EnvKey)
	switch Env(strings.TrimSpace(raw)) {
	case "", Production:
		return Production
	case Development:
		return Development
	case Test:
		return Test
	}
	l.fail(EnvKey + " must be development, test or production")
	return Production
}

// Err returns nil when every setting read so far was valid, or one error that
// lists every problem, one per line. The message contains setting names only,
// never values.
func (l *Loader) Err() error {
	if len(l.problems) == 0 {
		return nil
	}
	return errors.New("configuration problems:\n  - " + strings.Join(l.problems, "\n  - "))
}
