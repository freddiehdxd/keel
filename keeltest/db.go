// Package keeltest holds helpers for tests that need real services. Keel's
// own tests and a site's tests both use it. Tests never touch the
// development database.
package keeltest

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/db"
)

// DatabaseURLKey names the setting that points tests at a Postgres server.
// The role in it must be allowed to create databases. It is separate from
// DATABASE_URL so tests can never run against the development database.
const DatabaseURLKey = "KEEL_TEST_DATABASE_URL"

// RequireKey names the setting that turns a missing test database from a
// skip into a failure. The dev runner's test command sets it to "1".
const RequireKey = "KEEL_TEST_REQUIRE"

// testDBPrefix starts the name of every database this package creates. It is
// the only kind of database this package will ever drop.
const testDBPrefix = "keel_test_"

// NewDB creates a fresh, empty Postgres database named keel_test_<random>,
// applies the given migration sources to it, and returns a pool connected to
// it. The database is dropped when the test ends.
//
// When KEEL_TEST_DATABASE_URL is unset the test is skipped with a message,
// unless KEEL_TEST_REQUIRE=1, in which case it fails.
func NewDB(t testing.TB, sources ...db.Source) *pgxpool.Pool {
	t.Helper()
	url := os.Getenv(DatabaseURLKey)
	if url == "" {
		msg := DatabaseURLKey + " is not set: this test needs a real Postgres. Set it in .env and run the dev runner's test command."
		if os.Getenv(RequireKey) == "1" {
			t.Fatal(msg)
		}
		t.Skip(msg)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	adminCfg, err := pgx.ParseConfig(url)
	if err != nil {
		t.Fatalf("%s is not a valid Postgres connection string", DatabaseURLKey)
	}
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		t.Fatalf("connect to the test Postgres server (%s): %s", DatabaseURLKey, db.DescribeConnectError(err))
	}
	defer admin.Close(context.Background())

	name := randomDBName()
	if err := createDatabase(ctx, admin, name); err != nil {
		t.Fatalf("create test database: %v\nThe role in %s must be allowed to create databases: ALTER ROLE <role> CREATEDB;", err, DatabaseURLKey)
	}

	poolCfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatalf("%s is not a valid Postgres connection string", DatabaseURLKey)
	}
	poolCfg.ConnConfig.Database = name
	poolCfg.MaxConns = 8
	db.PinSearchPath(poolCfg)
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		t.Fatalf("open test database: %v", err)
	}

	t.Cleanup(func() {
		pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		admin, err := pgx.ConnectConfig(ctx, adminCfg)
		if err != nil {
			t.Logf("could not reconnect to drop %s: %v", name, err)
			return
		}
		defer admin.Close(context.Background())
		if err := dropDatabase(ctx, admin, name); err != nil {
			t.Logf("could not drop %s: %v", name, err)
		}
	})

	if len(sources) > 0 {
		if _, err := db.Migrate(ctx, pool, sources...); err != nil {
			t.Fatalf("migrate test database: %v", err)
		}
	}
	return pool
}

// randomDBName returns a new test database name.
func randomDBName() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return testDBPrefix + hex.EncodeToString(b[:])
}

// checkTestDBName refuses any database name this package did not create.
func checkTestDBName(name string) error {
	if !strings.HasPrefix(name, testDBPrefix) || len(name) <= len(testDBPrefix) {
		return fmt.Errorf("refusing to touch database %q: keeltest only creates and drops databases named %s*", name, testDBPrefix)
	}
	for _, c := range name {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9') {
			return fmt.Errorf("refusing to touch database %q: unexpected character in name", name)
		}
	}
	return nil
}

// createDatabase creates a test database. Database names cannot be query
// parameters, so the name is checked and then quoted as an identifier.
func createDatabase(ctx context.Context, admin *pgx.Conn, name string) error {
	if err := checkTestDBName(name); err != nil {
		return err
	}
	_, err := admin.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize())
	return err
}

// dropDatabase drops a test database and nothing else.
func dropDatabase(ctx context.Context, admin *pgx.Conn, name string) error {
	if err := checkTestDBName(name); err != nil {
		return err
	}
	_, err := admin.Exec(ctx, "drop database if exists "+pgx.Identifier{name}.Sanitize()+" with (force)")
	return err
}

// DatabaseURL returns a connection URL for the test database behind pool, for
// tests that start a separate process (such as a built server binary) against
// it. KEEL_TEST_DATABASE_URL must be in URL form (postgres://...).
func DatabaseURL(t testing.TB, pool *pgxpool.Pool) string {
	t.Helper()
	u, err := url.Parse(os.Getenv(DatabaseURLKey))
	if err != nil || (u.Scheme != "postgres" && u.Scheme != "postgresql") {
		t.Fatalf("%s must be a postgres:// URL for this test", DatabaseURLKey)
	}
	var name string
	if err := pool.QueryRow(context.Background(), `select current_database()`).Scan(&name); err != nil {
		t.Fatalf("read test database name: %v", err)
	}
	if err := checkTestDBName(name); err != nil {
		t.Fatal(err)
	}
	u.Path = "/" + name
	return u.String()
}
