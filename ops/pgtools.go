package ops

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// ErrToolMissing means pg_dump or pg_restore could not be found. The error
// that wraps it says how to install them.
var ErrToolMissing = errors.New("ops: a PostgreSQL command line tool is missing")

// findTool returns the path of a PostgreSQL tool. configured is the path
// from the setting named by setting, or "" to look on PATH.
func findTool(configured, name, setting string) (string, error) {
	if configured != "" {
		path, err := exec.LookPath(configured)
		if err != nil {
			return "", fmt.Errorf("%w: %s points at a file that is missing or cannot be run. Fix %s, or remove it to look for %s on PATH", ErrToolMissing, setting, setting, name)
		}
		return path, nil
	}
	path, err := exec.LookPath(name)
	if err != nil {
		return "", fmt.Errorf("%w: %s was not found on PATH. It comes with the PostgreSQL client tools. "+
			"On Debian or Ubuntu install the package postgresql-client. "+
			"On Windows run the PostgreSQL installer and tick Command Line Tools, then add its bin folder to PATH. "+
			"Or set %s to the full path of the program", ErrToolMissing, name, setting)
	}
	// A bare name found in the current folder comes back relative; make it
	// absolute so a later change of folder cannot change what runs.
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	return path, nil
}

// connection is what a child program needs to reach a database, taken from
// a connection URL.
type connection struct {
	// env holds the PG* variables libpq reads, as "KEY=value".
	env []string
	// database is the database's name.
	database string
	// secrets are the strings that must never be shown: the password in
	// every form it may be written in, and the URL itself.
	secrets []string
}

// libpqParams maps connection URL parameters to the environment variable
// libpq reads the same setting from. Parameters that are not listed, such
// as the pool settings only pgx understands, are left out.
var libpqParams = map[string]string{
	"sslmode":              "PGSSLMODE",
	"sslrootcert":          "PGSSLROOTCERT",
	"sslcert":              "PGSSLCERT",
	"sslkey":               "PGSSLKEY",
	"sslnegotiation":       "PGSSLNEGOTIATION",
	"sslsni":               "PGSSLSNI",
	"channel_binding":      "PGCHANNELBINDING",
	"gssencmode":           "PGGSSENCMODE",
	"krbsrvname":           "PGKRBSRVNAME",
	"connect_timeout":      "PGCONNECT_TIMEOUT",
	"target_session_attrs": "PGTARGETSESSIONATTRS",
	"passfile":             "PGPASSFILE",
	"service":              "PGSERVICE",
	"options":              "PGOPTIONS",
}

// errBadDatabaseURL is returned for a connection string this package cannot
// use. It never repeats the string.
var errBadDatabaseURL = errors.New("ops: the database address must be a URL of the form postgres://user:password@host:port/database")

// parseDatabaseURL reads a postgres:// URL into the environment a child
// program needs. The password goes into PGPASSWORD and nowhere else.
func parseDatabaseURL(raw string) (connection, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		return connection{}, errBadDatabaseURL
	}
	q := u.Query()
	set := map[string]string{}

	var hosts, ports []string
	anyPort := false
	if u.Host != "" {
		for _, hp := range strings.Split(u.Host, ",") {
			host, port := hp, ""
			if h, p, err := net.SplitHostPort(hp); err == nil {
				host, port = h, p
			}
			host = strings.TrimSuffix(strings.TrimPrefix(host, "["), "]")
			if host == "" || strings.ContainsAny(host, "/@ ") {
				return connection{}, errBadDatabaseURL
			}
			for _, c := range port {
				if c < '0' || c > '9' {
					return connection{}, errBadDatabaseURL
				}
			}
			if port != "" {
				anyPort = true
			}
			hosts, ports = append(hosts, host), append(ports, port)
		}
		set["PGHOST"] = strings.Join(hosts, ",")
		if anyPort {
			set["PGPORT"] = strings.Join(ports, ",")
		}
	}
	if v := q.Get("host"); v != "" {
		set["PGHOST"] = v
	}
	if v := q.Get("port"); v != "" {
		set["PGPORT"] = v
	}

	password := ""
	if u.User != nil {
		if name := u.User.Username(); name != "" {
			set["PGUSER"] = name
		}
		password, _ = u.User.Password()
	}
	if v := q.Get("user"); v != "" {
		set["PGUSER"] = v
	}
	if v := q.Get("password"); v != "" {
		password = v
	}
	if password != "" {
		set["PGPASSWORD"] = password
	}

	database := strings.TrimPrefix(u.Path, "/")
	if v := q.Get("dbname"); v != "" {
		database = v
	}
	if database == "" || strings.Contains(database, "/") {
		return connection{}, errBadDatabaseURL
	}
	set["PGDATABASE"] = database

	for param, name := range libpqParams {
		if v := q.Get(param); v != "" {
			set[name] = v
		}
	}
	set["PGAPPNAME"] = "keel-ops"

	c := connection{database: database}
	for k, v := range set {
		if strings.ContainsRune(v, 0) {
			return connection{}, errBadDatabaseURL
		}
		c.env = append(c.env, k+"="+v)
	}
	c.secrets = []string{strings.TrimSpace(raw)}
	if password != "" {
		c.secrets = append(c.secrets, password, url.QueryEscape(password), url.PathEscape(password))
		if u.User != nil {
			// The form net/url writes a password in, which escapes a
			// slightly different set of characters.
			if _, enc, ok := strings.Cut(url.UserPassword("u", password).String(), ":"); ok {
				c.secrets = append(c.secrets, enc)
			}
		}
	}
	return c, nil
}

// hidden replaces a secret in text meant for a log or an error.
const hidden = "[hidden]"

// scrub removes the connection's password and URL from text, so the output
// of a child program can be put in an error or a log line.
func (c connection) scrub(text string) string {
	// Longest first, so a secret that contains another is removed whole.
	secrets := append([]string(nil), c.secrets...)
	for i := 0; i < len(secrets); i++ {
		for j := i + 1; j < len(secrets); j++ {
			if len(secrets[j]) > len(secrets[i]) {
				secrets[i], secrets[j] = secrets[j], secrets[i]
			}
		}
	}
	for _, s := range secrets {
		if s != "" {
			text = strings.ReplaceAll(text, s, hidden)
		}
	}
	return text
}

// tail keeps the last bytes written to it, for the end of a child program's
// error output.
type tail struct {
	buf []byte
	max int
}

// Write implements io.Writer.
func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if len(t.buf) > t.max {
		t.buf = t.buf[len(t.buf)-t.max:]
	}
	return len(p), nil
}

// String returns what is kept, on one line.
func (t *tail) String() string {
	lines := strings.FieldsFunc(string(bytes.ToValidUTF8(t.buf, []byte("?"))), func(r rune) bool { return r == '\n' || r == '\r' })
	return strings.TrimSpace(strings.Join(lines, "; "))
}

// runTool runs a PostgreSQL tool with the connection in its environment and
// nothing secret on its command line. Its error holds the end of the tool's
// own error output with the password removed.
func runTool(ctx context.Context, path string, c connection, args ...string) error {
	name := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	cmd := exec.CommandContext(ctx, path, args...)
	// The child starts from this process's environment, as pgx does when
	// it reads PG* variables, with the connection's values on top.
	cmd.Env = append(os.Environ(), c.env...)
	stderr := &tail{max: 2048}
	cmd.Stderr = stderr
	cmd.WaitDelay = 10 * time.Second
	err := cmd.Run()
	if err == nil {
		return nil
	}
	if ctx.Err() != nil {
		return fmt.Errorf("ops: %s was stopped: %w", name, ctx.Err())
	}
	said := c.scrub(stderr.String())
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if said == "" {
			said = "it said nothing"
		}
		return fmt.Errorf("ops: %s failed with exit code %d: %s", name, exit.ExitCode(), said)
	}
	return fmt.Errorf("ops: %s could not be started: %s", name, c.scrub(err.Error()))
}

// maxParts is the most parts one upload may have on R2 and S3.
const maxParts = 10000

// defaultPartSize is the part size backups are uploaded in.
const defaultPartSize = 64 << 20

// partSizeFor returns the part size to upload a file of size bytes in:
// base, doubled until the file fits in maxParts parts. All parts of an
// upload are this size except the last.
func partSizeFor(size, base int64) int64 {
	if base <= 0 {
		base = defaultPartSize
	}
	for (size+base-1)/base > maxParts {
		base *= 2
	}
	return base
}

// safeSite turns a site's name into one folder name of a storage key:
// lower-case letters, digits and dashes.
func safeSite(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	if b.Len() == 0 {
		return "site"
	}
	if b.Len() > 60 {
		return b.String()[:60]
	}
	return b.String()
}
