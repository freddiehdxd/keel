// Package db opens a pgx connection pool and applies SQL migrations.
//
// Migrations are forward-only .sql files that each owning package embeds.
// There are no down migrations: rolling back means restoring a backup or
// writing a new forward migration, which is why a deployment must take a
// database backup before it migrates.
package db

import (
	"context"
	"errors"
	"net"
	"os"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
)

// Config holds the database settings.
type Config struct {
	// URL is the Postgres connection string. It is a Secret because it
	// usually contains a password.
	URL config.Secret
	// MaxConns is the largest number of connections the pool opens.
	MaxConns int
}

// LoadConfig reads DATABASE_URL (required) and DATABASE_MAX_CONNS (default
// 10).
func LoadConfig(l *config.Loader) Config {
	return Config{
		URL:      l.Secret("DATABASE_URL"),
		MaxConns: l.Int("DATABASE_MAX_CONNS", config.Default("10")),
	}
}

// pingTimeout bounds the startup connection check.
const pingTimeout = 5 * time.Second

// Open creates a connection pool and checks that the database answers, so a
// wrong address or password fails at startup instead of on the first request.
// The returned error never contains the connection string.
func Open(ctx context.Context, cfg Config) (*pgxpool.Pool, error) {
	pc, err := pgxpool.ParseConfig(cfg.URL.Reveal())
	if err != nil {
		// The parser's message can echo parts of the URL, so it is dropped.
		return nil, errors.New("DATABASE_URL is not a valid Postgres connection string")
	}
	if cfg.MaxConns > 0 {
		pc.MaxConns = int32(cfg.MaxConns)
	}
	PinSearchPath(pc)
	pc.MaxConnIdleTime = 5 * time.Minute
	pc.MaxConnLifetime = time.Hour
	pc.HealthCheckPeriod = time.Minute

	pool, err := pgxpool.NewWithConfig(ctx, pc)
	if err != nil {
		return nil, errors.New("could not set up the Postgres connection pool")
	}
	pingCtx, cancel := context.WithTimeout(ctx, pingTimeout)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, errors.New(DescribeConnectError(err))
	}
	return pool, nil
}

// PinSearchPath makes unqualified table names mean schema public on every
// connection of a pool, unless the connection string already sets a
// search_path. Postgres' default search_path starts with a schema named after
// the role, and Keel owns a schema called "keel", so without this a role
// named "keel" would read and write Keel's schema by accident.
func PinSearchPath(pc *pgxpool.Config) {
	if pc.ConnConfig.RuntimeParams == nil {
		pc.ConnConfig.RuntimeParams = map[string]string{}
	}
	if pc.ConnConfig.RuntimeParams["search_path"] == "" {
		pc.ConnConfig.RuntimeParams["search_path"] = "public"
	}
}

// DescribeConnectError turns a failed connection attempt into a message that
// says what to fix and contains nothing from the connection string. pgx's own
// messages repeat the host, user and database, and when a password holds an
// unencoded "/" or "@" the URL parses differently and a piece of the password
// ends up in one of those fields.
func DescribeConnectError(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		switch pgErr.Code {
		case "28P01", "28000":
			return "Postgres rejected the user name or password in the connection string"
		case "3D000":
			return "the database named in the connection string does not exist"
		case "53300":
			return "Postgres has no free connections (too many clients)"
		case "57P03":
			return "Postgres is still starting up; try again in a moment"
		}
		return "Postgres refused the connection (SQLSTATE " + pgErr.Code + ")"
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return "the host name in the connection string could not be found"
	}
	if errors.Is(err, context.DeadlineExceeded) || os.IsTimeout(err) {
		return "Postgres did not answer in time at the host and port in the connection string"
	}
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return "nothing answered at the host and port in the connection string"
	}
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "tls") || strings.Contains(text, "ssl") {
		return "the encrypted (TLS) connection to Postgres could not be set up; check sslmode in the connection string"
	}
	return "could not connect to Postgres; check the connection string (special characters in the password must be percent-encoded)"
}
