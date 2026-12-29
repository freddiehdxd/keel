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
	"fmt"
	"time"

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
		// pgx's connect errors name the host, user and database but never the
		// password, which is what is needed to fix the setting.
		return nil, fmt.Errorf("could not reach Postgres: %w", err)
	}
	return pool, nil
}
