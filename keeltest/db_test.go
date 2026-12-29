package keeltest

import (
	"context"
	"strings"
	"testing"
)

func TestOnlyTestDatabasesCanBeTouched(t *testing.T) {
	for _, name := range []string{"postgres", "keel_dev", "keel_test_", "", "mysite", `keel_test_x"; drop database postgres; --`, "KEEL_TEST_abc"} {
		if err := checkTestDBName(name); err == nil {
			t.Errorf("checkTestDBName(%q) allowed a database keeltest did not create", name)
		}
		// The guard must run before any SQL: a nil connection would panic if
		// the function got as far as using it.
		if err := dropDatabase(context.Background(), nil, name); err == nil {
			t.Errorf("dropDatabase(%q) did not refuse", name)
		}
		if err := createDatabase(context.Background(), nil, name); err == nil {
			t.Errorf("createDatabase(%q) did not refuse", name)
		}
	}
	if err := checkTestDBName(randomDBName()); err != nil {
		t.Errorf("a generated name was refused: %v", err)
	}
}

func TestNewDBIsIsolatedAndDropped(t *testing.T) {
	var name string
	t.Run("inner", func(t *testing.T) {
		pool := NewDB(t)
		ctx := context.Background()
		if err := pool.QueryRow(ctx, `select current_database()`).Scan(&name); err != nil {
			t.Fatal(err)
		}
		if !strings.HasPrefix(name, "keel_test_") {
			t.Fatalf("test database is named %q", name)
		}
		var tables int
		if err := pool.QueryRow(ctx, `select count(*) from information_schema.tables where table_schema = 'public'`).Scan(&tables); err != nil {
			t.Fatal(err)
		}
		if tables != 0 {
			t.Fatalf("a new test database has %d tables", tables)
		}
	})
	if name == "" {
		t.Skip("no test database available")
	}
	// After the inner test ended, its database must be gone.
	pool := NewDB(t)
	var exists bool
	if err := pool.QueryRow(context.Background(), `select exists (select 1 from pg_database where datname = $1)`, name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatalf("%s was not dropped", name)
	}
}
