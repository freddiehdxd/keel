package db_test

import (
	"context"
	"errors"
	"net/url"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/keeltest"
)

// files builds an in-memory migration source.
func files(name string, m map[string]string) db.Source {
	fsys := fstest.MapFS{}
	for file, body := range m {
		fsys[file] = &fstest.MapFile{Data: []byte(body)}
	}
	return db.Source{Name: name, FS: fsys}
}

func tableExists(t *testing.T, pool *pgxpool.Pool, name string) bool {
	t.Helper()
	var exists bool
	if err := pool.QueryRow(context.Background(), `select to_regclass($1) is not null`, name).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	return exists
}

func recorded(t *testing.T, pool *pgxpool.Pool) []string {
	t.Helper()
	rows, err := pool.Query(context.Background(),
		`select source || ':' || version::text || ':' || name from keel.migrations order by source, version`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	return out
}

func TestMigrateAppliesInOrderAndRecords(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	src := files("site", map[string]string{
		"0002_add_note.sql": "alter table things add column note text not null default '';",
		"0001_things.sql":   "create table things (id bigint primary key);",
	})

	applied, err := db.Migrate(ctx, pool, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 || applied[0].Version != 1 || applied[1].Version != 2 || applied[0].Source != "site" || applied[1].Name != "add_note" {
		t.Fatalf("applied = %+v", applied)
	}
	if got := strings.Join(recorded(t, pool), ","); got != "site:1:things,site:2:add_note" {
		t.Fatalf("recorded = %s", got)
	}
	if _, err := pool.Exec(ctx, `insert into things (id, note) values ($1, $2)`, 1, "x"); err != nil {
		t.Fatalf("migrated table is not usable: %v", err)
	}

	// A second run finds nothing to do.
	applied, err = db.Migrate(ctx, pool, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 0 {
		t.Fatalf("second run applied %+v", applied)
	}
}

func TestSourcesHaveSeparateNumbering(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	keel := files("keel/auth", map[string]string{"0001_users.sql": "create table keel_side (id int);"})
	site := files("site", map[string]string{"0001_posts.sql": "create table site_side (id int);"})

	if _, err := db.Migrate(ctx, pool, keel, site); err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(recorded(t, pool), ","); got != "keel/auth:1:users,site:1:posts" {
		t.Fatalf("recorded = %s", got)
	}

	// A Keel upgrade adds 0002 after the site already has migrations: no clash.
	keel = files("keel/auth", map[string]string{
		"0001_users.sql": "create table keel_side (id int);",
		"0002_more.sql":  "alter table keel_side add column more int;",
	})
	applied, err := db.Migrate(ctx, pool, keel, site)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 || applied[0].Source != "keel/auth" || applied[0].Version != 2 {
		t.Fatalf("applied = %+v", applied)
	}
}

func TestEditedAppliedMigrationIsRejected(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_a.sql": "create table a (id int);"})); err != nil {
		t.Fatal(err)
	}
	_, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_a.sql": "create table a (id bigint);"}))
	if !errors.Is(err, db.ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
	if !strings.Contains(err.Error(), "0001_a.sql") {
		t.Errorf("error does not name the file: %v", err)
	}
}

func TestRemovedAppliedMigrationIsRejected(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_a.sql": "create table a (id int);"})); err != nil {
		t.Fatal(err)
	}
	_, err := db.Migrate(ctx, pool, files("site", map[string]string{"0002_b.sql": "create table b (id int);"}))
	if !errors.Is(err, db.ErrChanged) {
		t.Fatalf("err = %v, want ErrChanged", err)
	}
}

func TestLineEndingsDoNotChangeChecksum(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	lf := "create table a (\n  id int\n);\n"
	crlf := strings.ReplaceAll(lf, "\n", "\r\n")
	if _, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_a.sql": lf})); err != nil {
		t.Fatal(err)
	}
	applied, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_a.sql": crlf}))
	if err != nil {
		t.Fatalf("a Windows checkout of the same file was rejected: %v", err)
	}
	if len(applied) != 0 {
		t.Fatalf("applied = %+v", applied)
	}
}

func TestFailedMigrationLeavesNoTrace(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	broken := files("site", map[string]string{
		"0001_ok.sql":     "create table ok (id int);",
		"0002_broken.sql": "create table half (id int);\ninsert into no_such_table values (1);",
		"0003_later.sql":  "create table later (id int);",
	})
	applied, err := db.Migrate(ctx, pool, broken)
	if err == nil {
		t.Fatal("expected the broken migration to fail")
	}
	if !strings.Contains(err.Error(), "0002_broken.sql") {
		t.Errorf("error does not name the file: %v", err)
	}
	if len(applied) != 1 || applied[0].Version != 1 {
		t.Fatalf("applied = %+v, want only 0001", applied)
	}
	if tableExists(t, pool, "public.half") {
		t.Fatal("the failed migration's first statement was kept")
	}
	if tableExists(t, pool, "public.later") {
		t.Fatal("a migration after the failed one was applied")
	}
	if got := strings.Join(recorded(t, pool), ","); got != "site:1:ok" {
		t.Fatalf("recorded = %s", got)
	}

	// Fixing the file lets the next run continue.
	fixed := files("site", map[string]string{
		"0001_ok.sql":     "create table ok (id int);",
		"0002_broken.sql": "create table half (id int);",
		"0003_later.sql":  "create table later (id int);",
	})
	applied, err = db.Migrate(ctx, pool, fixed)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 2 {
		t.Fatalf("applied = %+v", applied)
	}
}

func TestOutOfOrderMigrationIsRejected(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	if _, err := db.Migrate(ctx, pool, files("site", map[string]string{"0002_b.sql": "create table b (id int);"})); err != nil {
		t.Fatal(err)
	}
	_, err := db.Migrate(ctx, pool, files("site", map[string]string{
		"0001_a.sql": "create table a (id int);",
		"0002_b.sql": "create table b (id int);",
	}))
	if !errors.Is(err, db.ErrOutOfOrder) {
		t.Fatalf("err = %v, want ErrOutOfOrder", err)
	}
	if tableExists(t, pool, "public.a") {
		t.Fatal("an out-of-order migration was applied")
	}
}

func TestBadSourcesAreRejectedBeforeAnythingRuns(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	good := "create table should_not_exist (id int);"
	cases := map[string][]db.Source{
		"bad file name":     {files("site", map[string]string{"0001_ok.sql": good, "2_Bad-Name.sql": "select 1;"})},
		"duplicate version": {files("site", map[string]string{"0001_ok.sql": good, "0001_again.sql": "select 1;"})},
		"version zero":      {files("site", map[string]string{"0000_zero.sql": good})},
		"empty source name": {files("", map[string]string{"0001_ok.sql": good})},
		"duplicate source":  {files("site", map[string]string{"0001_ok.sql": good}), files("site", map[string]string{"0001_ok.sql": good})},
		"empty file":        {files("site", map[string]string{"0001_ok.sql": good, "0002_empty.sql": "  \n"})},
	}
	for name, sources := range cases {
		if _, err := db.Migrate(ctx, pool, sources...); err == nil {
			t.Errorf("%s: expected an error", name)
		}
		if tableExists(t, pool, "public.should_not_exist") {
			t.Fatalf("%s: a migration ran even though the sources were invalid", name)
		}
	}
}

func TestNonSQLFilesAreIgnored(t *testing.T) {
	pool := keeltest.NewDB(t)
	src := files("site", map[string]string{
		"0001_a.sql": "create table a (id int);",
		"embed.go":   "package migrations",
		"README.md":  "notes",
	})
	applied, err := db.Migrate(context.Background(), pool, src)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied) != 1 {
		t.Fatalf("applied = %+v", applied)
	}
}

func TestNoTransactionDirective(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	src := files("site", map[string]string{
		"0001_a.sql":   "create table a (id int);",
		"0002_idx.sql": "-- keel:no-transaction\ncreate index concurrently a_id_idx on a (id);",
	})
	if _, err := db.Migrate(ctx, pool, src); err != nil {
		t.Fatalf("CREATE INDEX CONCURRENTLY cannot run in a transaction and needs the directive: %v", err)
	}
	if got := strings.Join(recorded(t, pool), ","); got != "site:1:a,site:2:idx" {
		t.Fatalf("recorded = %s", got)
	}
}

func TestConcurrentMigrateAppliesEachFileOnce(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	// The insert would fail on the second run if the file were applied twice.
	src := files("site", map[string]string{
		"0001_a.sql": "create table a (id int primary key);\ninsert into a values (1);",
	})
	const workers = 6
	var wg sync.WaitGroup
	errs := make([]error, workers)
	counts := make([]int, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			applied, err := db.Migrate(ctx, pool, src)
			errs[i], counts[i] = err, len(applied)
		}(i)
	}
	wg.Wait()
	total := 0
	for i := range errs {
		if errs[i] != nil {
			t.Fatalf("worker %d: %v", i, errs[i])
		}
		total += counts[i]
	}
	if total != 1 {
		t.Fatalf("the migration was applied %d times, want 1", total)
	}
}

func TestPending(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	one := files("site", map[string]string{"0001_a.sql": "create table a (id int);"})
	two := files("site", map[string]string{"0001_a.sql": "create table a (id int);", "0002_b.sql": "create table b (id int);"})

	// Before anything has run, Pending must work and must not create tables.
	pending, err := db.Pending(ctx, pool, two)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 2 {
		t.Fatalf("pending = %+v", pending)
	}
	if tableExists(t, pool, "keel.migrations") {
		t.Fatal("Pending created the tracking table; it must be read-only")
	}

	if _, err := db.Migrate(ctx, pool, one); err != nil {
		t.Fatal(err)
	}
	pending, err = db.Pending(ctx, pool, two)
	if err != nil {
		t.Fatal(err)
	}
	if len(pending) != 1 || pending[0].Version != 2 || pending[0].Name != "b" {
		t.Fatalf("pending = %+v", pending)
	}
}

func TestOpenRejectsBadURLWithoutLeakingIt(t *testing.T) {
	_, err := db.Open(context.Background(), db.Config{URL: "postgres://user:hunter2@127.0.0.1:1/db?sslmode=bogus", MaxConns: 2})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

func TestOpenFailsFastWhenServerIsUnreachable(t *testing.T) {
	// Port 1 on loopback has nothing listening.
	_, err := db.Open(context.Background(), db.Config{URL: "postgres://user:hunter2@127.0.0.1:1/db", MaxConns: 2})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "hunter2") {
		t.Fatalf("error leaks the password: %v", err)
	}
}

// rawPool connects to the test database the way a caller who did not go
// through db.Open would, with no session settings applied.
func rawPool(t *testing.T, pool *pgxpool.Pool) *pgxpool.Pool {
	t.Helper()
	raw, err := pgxpool.New(context.Background(), keeltest.DatabaseURL(t, pool))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(raw.Close)
	return raw
}

// Postgres' default search_path is "$user", public. Keel creates a schema
// named "keel", so a database role that happens to be called "keel" would
// have its unqualified site tables captured by Keel's schema. The same
// happens with any schema named after the role.
func TestSiteTablesLandInPublicWhateverTheRoleIsCalled(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	var user string
	if err := pool.QueryRow(ctx, `select current_user`).Scan(&user); err != nil {
		t.Fatal(err)
	}
	if _, err := pool.Exec(ctx, "create schema if not exists "+pgx.Identifier{user}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	raw := rawPool(t, pool)
	if _, err := db.Migrate(ctx, raw, files("site", map[string]string{"0001_things.sql": "create table things (id int);"})); err != nil {
		t.Fatal(err)
	}
	if !tableExists(t, pool, "public.things") {
		t.Fatalf("the site's table was not created in schema public (role %q)", user)
	}
	if tableExists(t, pool, "keel.things") {
		t.Fatal("the site's table was created in Keel's schema")
	}
}

func TestOpenPinsSearchPathToPublic(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	url := keeltest.DatabaseURL(t, pool)

	opened, err := db.Open(ctx, db.Config{URL: config.Secret(url), MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer opened.Close()
	var path string
	if err := opened.QueryRow(ctx, `show search_path`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if path != "public" {
		t.Fatalf("search_path = %q, want public", path)
	}

	// A site that sets its own search_path in the URL keeps it.
	sep := "?"
	if strings.Contains(url, "?") {
		sep = "&"
	}
	custom, err := db.Open(ctx, db.Config{URL: config.Secret(url + sep + "search_path=pg_catalog"), MaxConns: 2})
	if err != nil {
		t.Fatal(err)
	}
	defer custom.Close()
	if err := custom.QueryRow(ctx, `show search_path`).Scan(&path); err != nil {
		t.Fatal(err)
	}
	if path != "pg_catalog" {
		t.Fatalf("an explicit search_path was overridden: %q", path)
	}
}

// A migration may change session settings (pg_dump output does). The
// connection Migrate used must not go back into the pool carrying them.
func TestMigrateDoesNotLeakSessionStateIntoThePool(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	src := files("site", map[string]string{
		// The settings are ones that do not get in the way of Migrate's own
		// bookkeeping; what matters is that they are gone afterwards. (A
		// one-millisecond statement timeout here made the test fail by
		// itself on a busy machine.)
		"0001_t.sql": "create table t (id int);\nselect pg_catalog.set_config('search_path', '', false);\nset lock_timeout = '1234ms';\nset application_name = 'left behind';",
	})
	if _, err := db.Migrate(ctx, pool, src); err != nil {
		t.Fatal(err)
	}
	// Every connection the pool hands out, more often than it has
	// connections, must have none of them.
	for i := 0; i < 12; i++ {
		var lock, app string
		if err := pool.QueryRow(ctx, `select current_setting('lock_timeout'), current_setting('application_name')`).Scan(&lock, &app); err != nil {
			t.Fatal(err)
		}
		if lock == "1234ms" || app == "left behind" {
			t.Fatalf("query %d: the migration's session settings leaked into the pool (lock_timeout %q, application_name %q)", i, lock, app)
		}
		if _, err := pool.Exec(ctx, `insert into t (id) values ($1)`, i); err != nil {
			t.Fatalf("query %d after Migrate failed; the migration's search_path leaked into the pool: %v", i, err)
		}
	}
}

func TestTransactionControlInAMigrationIsRejectedBeforeAnythingRuns(t *testing.T) {
	bad := map[string]string{
		"commit":                 "begin;\ncreate table half (id int);\ncommit;\ncreate table b (id int);\ninsert into nope values (1);",
		"rollback":               "create table half (id int);\nrollback;",
		"end":                    "create table half (id int);\nEND;",
		"start transaction":      "create table half (id int);\nStart  Transaction;",
		"abort":                  "create table half (id int);\nabort;",
		"after comments":         "-- a note\n/* a block /* nested */ comment */ COMMIT;\ncreate table half (id int);",
		"commit work":            "create table half (id int);\ncommit work;",
		"no-transaction + begin": "-- keel:no-transaction\nbegin;\ncreate table half (id int);",
	}
	for name, sql := range bad {
		t.Run(name, func(t *testing.T) {
			pool := keeltest.NewDB(t)
			ctx := context.Background()
			applied, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_bad.sql": sql}))
			if !errors.Is(err, db.ErrTransactionControl) {
				t.Fatalf("err = %v, want ErrTransactionControl", err)
			}
			if len(applied) != 0 {
				t.Fatalf("applied = %+v", applied)
			}
			if tableExists(t, pool, "public.half") {
				t.Fatal("part of the rejected file was applied")
			}
			if tableExists(t, pool, "keel.migrations") {
				if got := recorded(t, pool); len(got) != 0 {
					t.Fatalf("recorded = %v", got)
				}
			}
		})
	}
}

func TestTransactionWordsInsideCodeAndTextAreAllowed(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	sql := strings.Join([]string{
		"create function one() returns int language plpgsql as $fn$",
		"begin",
		"  return 1; -- commit;",
		"end;",
		"$fn$;",
		"create function two() returns int language sql begin atomic select 2; end;",
		"create table notes (body text default 'commit; rollback; it''s fine');",
		`create table "begin" (id int);`,
		"-- commit;",
		"/* rollback; */",
		"do $$ begin perform 1; end $$;",
		"savepoint sp; release savepoint sp;",
		"savepoint sp2; rollback to savepoint sp2;",
		"insert into notes (body) values (E'a\\'b; commit;');",
	}, "\n")
	if _, err := db.Migrate(ctx, pool, files("site", map[string]string{"0001_ok.sql": sql})); err != nil {
		t.Fatalf("a legitimate migration was rejected: %v", err)
	}
	var n int
	if err := pool.QueryRow(ctx, `select one() + two()`).Scan(&n); err != nil || n != 3 {
		t.Fatalf("functions: %d, %v", n, err)
	}
}

func TestConnectErrorsNeverCarryPartsOfTheURL(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	good := keeltest.DatabaseURL(t, pool)

	// A password with an unencoded slash makes the URL parse differently, so
	// a piece of the password lands in the "database" field.
	_, err := db.Open(ctx, db.Config{URL: "postgres://someone:123/sekritfragment@127.0.0.1:1/db", MaxConns: 1})
	if err == nil {
		t.Fatal("expected an error")
	}
	if strings.Contains(err.Error(), "sekritfragment") {
		t.Fatalf("a piece of the password reached the error: %v", err)
	}

	// Wrong database name: the message says what is wrong without the name.
	u, perr := url.Parse(good)
	if perr != nil {
		t.Fatal(perr)
	}
	missing := *u
	missing.Path = "/keel_test_does_not_exist_zz"
	_, err = db.Open(ctx, db.Config{URL: config.Secret(missing.String()), MaxConns: 1})
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Fatalf("err = %v, want a message saying the database does not exist", err)
	}
	if strings.Contains(err.Error(), "keel_test_does_not_exist_zz") {
		t.Fatalf("the error repeats a value from the URL: %v", err)
	}

	// Nothing listening.
	_, err = db.Open(ctx, db.Config{URL: "postgres://someone:hunter2@127.0.0.1:1/db", MaxConns: 1})
	if err == nil || strings.Contains(err.Error(), "hunter2") || strings.Contains(err.Error(), "someone") {
		t.Fatalf("err = %v", err)
	}
}

// An older release must be able to run on a database a newer release has
// migrated: that is what going back to the previous release after a failed
// deploy needs.
func TestAnOlderBinaryToleratesMigrationsAppliedByANewerOne(t *testing.T) {
	pool := keeltest.NewDB(t)
	ctx := context.Background()
	newer := files("site", map[string]string{
		"0001_a.sql": "create table a (id int);",
		"0002_b.sql": "create table b (id int);",
		"0003_c.sql": "create table c (id int);",
	})
	if _, err := db.Migrate(ctx, pool, newer); err != nil {
		t.Fatal(err)
	}
	// The previous release knows only the first migration.
	older := files("site", map[string]string{"0001_a.sql": "create table a (id int);"})
	pending, err := db.Pending(ctx, pool, older)
	if err != nil || len(pending) != 0 {
		t.Fatalf("Pending for the older binary = %v, %v; want nothing and no error", pending, err)
	}
	ahead, err := db.Ahead(ctx, pool, older)
	if err != nil || len(ahead) != 2 || ahead[0] != "site/0002_b.sql" || ahead[1] != "site/0003_c.sql" {
		t.Fatalf("Ahead = %v, %v", ahead, err)
	}
	if applied, err := db.Migrate(ctx, pool, older); err != nil || len(applied) != 0 {
		t.Fatalf("Migrate by the older binary = %v, %v", applied, err)
	}
	// With the same files nothing is ahead.
	if ahead, _ := db.Ahead(ctx, pool, newer); len(ahead) != 0 {
		t.Fatalf("Ahead with matching files = %v", ahead)
	}

	// A hole in the middle is still history being rewritten.
	holed := files("site", map[string]string{
		"0001_a.sql": "create table a (id int);",
		"0003_c.sql": "create table c (id int);",
	})
	if _, err := db.Pending(ctx, pool, holed); !errors.Is(err, db.ErrChanged) {
		t.Fatalf("a removed migration in the middle: %v; want ErrChanged", err)
	}
	// And so is a changed file, however new the database.
	changed := files("site", map[string]string{"0001_a.sql": "create table a (id bigint);"})
	if _, err := db.Pending(ctx, pool, changed); !errors.Is(err, db.ErrChanged) {
		t.Fatalf("a changed migration: %v; want ErrChanged", err)
	}
}
