package db

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Source is one set of migrations: the .sql files a Keel package or a site
// owns. Each source has its own name and its own number sequence, so a Keel
// upgrade can never collide with a site's migration numbers.
type Source struct {
	// Name identifies the source in the tracking table, for example
	// "keel/auth" or "site". It must be unique and must never change once
	// migrations have been applied.
	Name string
	// FS holds files named NNNN_name.sql at its root, where NNNN is a
	// four-digit number from 0001 and name uses lower-case letters, digits
	// and underscores. Other files are ignored.
	FS fs.FS
}

// Migration identifies one migration file.
type Migration struct {
	// Source is the Name of the Source that owns the file.
	Source string
	// Version is the file's number within its source.
	Version int
	// Name is the descriptive part of the file name.
	Name string
}

// File returns the migration's file name, for example "0002_add_note.sql".
func (m Migration) File() string { return fmt.Sprintf("%04d_%s.sql", m.Version, m.Name) }

// ErrChanged means a migration that was already applied has since been
// edited or removed. Applied migrations are permanent; write a new one.
var ErrChanged = errors.New("an applied migration was changed")

// ErrOutOfOrder means a new migration is numbered below one that was already
// applied in the same source. Renumber it above the highest applied number.
var ErrOutOfOrder = errors.New("a new migration is numbered below an applied one")

// ErrTransactionControl means a migration file contains a statement that
// begins or ends a transaction (BEGIN, COMMIT, ROLLBACK and the like).
// Migrate wraps each file in its own transaction; a file that commits by
// itself could be left half-applied. Remove the statement.
var ErrTransactionControl = errors.New("a migration contains a transaction statement")

// noTransactionDirective, as the first line of a file, makes the file run
// outside a transaction. It is for statements such as CREATE INDEX
// CONCURRENTLY. Such a file should hold a single statement and be safe to
// run twice (use IF NOT EXISTS), because if the process dies after the
// statement and before its tracking row is written, the next run repeats it.
const noTransactionDirective = "-- keel:no-transaction"

// advisoryLockKey serializes migration runs across processes. The value is
// arbitrary but fixed ("keelmig" in ASCII).
const advisoryLockKey int64 = 0x6b65656c6d6967

var migrationFileName = regexp.MustCompile(`^(\d{4})_([a-z0-9]+(?:_[a-z0-9]+)*)\.sql$`)

// loaded is a parsed migration file.
type loaded struct {
	Migration
	sql      string
	checksum string
	noTx     bool
}

// checksum hashes a file with Windows line endings normalized, so the same
// file checked out on Windows and on Linux hashes the same.
func checksum(data []byte) string {
	sum := sha256.Sum256(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
	return hex.EncodeToString(sum[:])
}

// load reads and validates every source before anything touches the database.
func load(sources []Source) (map[string][]loaded, error) {
	out := make(map[string][]loaded, len(sources))
	for _, src := range sources {
		if strings.TrimSpace(src.Name) == "" {
			return nil, errors.New("a migration source has no name")
		}
		if _, dup := out[src.Name]; dup {
			return nil, fmt.Errorf("migration source %q is listed twice", src.Name)
		}
		if src.FS == nil {
			return nil, fmt.Errorf("migration source %q has no files", src.Name)
		}
		entries, err := fs.ReadDir(src.FS, ".")
		if err != nil {
			return nil, fmt.Errorf("read migration source %q: %w", src.Name, err)
		}
		seen := map[int]string{}
		list := []loaded{}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(e.Name(), ".sql") {
				continue
			}
			m := migrationFileName.FindStringSubmatch(e.Name())
			if m == nil {
				return nil, fmt.Errorf("%s: %s is not named NNNN_name.sql", src.Name, e.Name())
			}
			version, _ := strconv.Atoi(m[1])
			if version == 0 {
				return nil, fmt.Errorf("%s: %s: numbering starts at 0001", src.Name, e.Name())
			}
			if other, dup := seen[version]; dup {
				return nil, fmt.Errorf("%s: %s and %s have the same number", src.Name, other, e.Name())
			}
			seen[version] = e.Name()
			data, err := fs.ReadFile(src.FS, e.Name())
			if err != nil {
				return nil, fmt.Errorf("%s: read %s: %w", src.Name, e.Name(), err)
			}
			sql := string(bytes.ReplaceAll(data, []byte("\r\n"), []byte("\n")))
			if strings.TrimSpace(sql) == "" {
				return nil, fmt.Errorf("%s: %s is empty", src.Name, e.Name())
			}
			if stmt := transactionControl(sql); stmt != "" {
				return nil, fmt.Errorf("%w: %s: %s contains %s; Migrate already runs each file in a transaction", ErrTransactionControl, src.Name, e.Name(), stmt)
			}
			firstLine, _, _ := strings.Cut(sql, "\n")
			list = append(list, loaded{
				Migration: Migration{Source: src.Name, Version: version, Name: m[2]},
				sql:       sql,
				checksum:  checksum(data),
				noTx:      strings.TrimSpace(firstLine) == noTransactionDirective,
			})
		}
		sort.Slice(list, func(i, j int) bool { return list[i].Version < list[j].Version })
		out[src.Name] = list
	}
	return out, nil
}

// appliedRow is one row of the tracking table.
type appliedRow struct {
	name     string
	checksum string
}

// querier is the read side shared by a pool and a single connection.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// readApplied returns the applied migrations of one source by version.
func readApplied(ctx context.Context, q querier, source string) (map[int]appliedRow, error) {
	rows, err := q.Query(ctx, `select version, name, checksum from keel.migrations where source = $1`, source)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int]appliedRow{}
	for rows.Next() {
		var v int
		var r appliedRow
		if err := rows.Scan(&v, &r.name, &r.checksum); err != nil {
			return nil, err
		}
		out[v] = r
	}
	return out, rows.Err()
}

// plan compares one source's files with what was applied and returns the
// files still to run, or an error if history was rewritten.
func plan(source string, list []loaded, applied map[int]appliedRow) ([]loaded, error) {
	byVersion := make(map[int]loaded, len(list))
	for _, m := range list {
		byVersion[m.Version] = m
	}
	// The newest file this binary has. Applied migrations numbered above it
	// were applied by a newer release; see Ahead.
	newest := 0
	for _, m := range list {
		if m.Version > newest {
			newest = m.Version
		}
	}
	highest := 0
	for version, row := range applied {
		if version > newest {
			continue
		}
		if version > highest {
			highest = version
		}
		file, ok := byVersion[version]
		if !ok {
			return nil, fmt.Errorf("%w: %s: %04d_%s.sql was applied but is no longer in the source", ErrChanged, source, version, row.name)
		}
		if file.checksum != row.checksum || file.Name != row.name {
			return nil, fmt.Errorf("%w: %s: %s differs from what was applied", ErrChanged, source, file.File())
		}
	}
	var todo []loaded
	for _, m := range list {
		if _, done := applied[m.Version]; done {
			continue
		}
		if m.Version < highest {
			return nil, fmt.Errorf("%w: %s: %s is below applied number %04d", ErrOutOfOrder, source, m.File(), highest)
		}
		todo = append(todo, m)
	}
	return todo, nil
}

// Migrate applies every migration that has not run yet and returns the ones
// it applied, in order. Sources are processed in the order given (list Keel's
// packages before the site), and each source's files in number order.
//
// Each file runs in its own transaction together with its tracking row, so a
// file that fails leaves nothing behind and is retried on the next run. A
// file whose first line is "-- keel:no-transaction" runs outside a
// transaction. A Postgres advisory lock makes concurrent calls, including
// calls from other processes, take turns. All sources are validated, and all
// history checked, before the first file runs. Files may not contain
// transaction statements such as BEGIN or COMMIT (ErrTransactionControl).
//
// Unqualified names in a file refer to schema public, unless the connection
// string sets its own search_path. Migrations run on a connection that is
// closed afterwards, so session settings a file changes never reach the
// pool's other connections.
//
// Applied migrations are recorded in keel.migrations with a checksum. Editing
// or removing an applied file returns ErrChanged; adding a file numbered
// below an applied one returns ErrOutOfOrder. When an error is returned, the
// migrations applied before it are still returned.
//
// One case is not an error: migrations recorded with numbers above the
// newest file this binary has. They were applied by a newer release, and an
// older release has to be able to run on that database, or going back after
// a failed deploy could not work. Ahead lists them.
func Migrate(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]Migration, error) {
	files, err := load(sources)
	if err != nil {
		return nil, err
	}

	// Migrations run on a connection of their own that is closed afterwards
	// instead of going back to the pool. A migration may change session
	// settings (pg_dump output sets search_path, for example), and those must
	// not leak into the queries the site runs later. Closing the connection
	// also releases the lock below, whatever happens.
	acquired, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	conn := acquired.Hijack()
	defer func() { _ = conn.Close(context.WithoutCancel(ctx)) }()

	// Unqualified names in migration files must mean schema public. Postgres'
	// default search_path starts with a schema named after the role, so a
	// role called "keel" would otherwise create site tables in Keel's schema.
	if pool.Config().ConnConfig.RuntimeParams["search_path"] == "" {
		if _, err := conn.Exec(ctx, `set search_path to public`); err != nil {
			return nil, fmt.Errorf("migrate: set search_path: %w", err)
		}
	}

	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return nil, fmt.Errorf("migrate: take lock: %w", err)
	}

	const bootstrap = `
create schema if not exists keel;
create table if not exists keel.migrations (
	source     text        not null,
	version    integer     not null,
	name       text        not null,
	checksum   text        not null,
	applied_at timestamptz not null default now(),
	primary key (source, version)
);`
	if _, err := conn.PgConn().Exec(ctx, bootstrap).ReadAll(); err != nil {
		return nil, fmt.Errorf("migrate: create tracking table: %w", err)
	}

	// Check every source's history first, so nothing runs if any is wrong.
	var todo []loaded
	for _, src := range sources {
		applied, err := readApplied(ctx, conn, src.Name)
		if err != nil {
			return nil, fmt.Errorf("migrate: read history: %w", err)
		}
		pending, err := plan(src.Name, files[src.Name], applied)
		if err != nil {
			return nil, err
		}
		todo = append(todo, pending...)
	}

	var done []Migration
	for _, m := range todo {
		if err := apply(ctx, conn, m); err != nil {
			return done, fmt.Errorf("%s: %s: %w", m.Source, m.File(), err)
		}
		done = append(done, m.Migration)
	}
	return done, nil
}

const recordSQL = `insert into keel.migrations (source, version, name, checksum) values ($1, $2, $3, $4)`

// Transaction states reported by Postgres after a command.
const (
	txIdle          = 'I' // not in a transaction
	txInTransaction = 'T' // in a transaction, no error
)

// apply runs one migration file and records it. Files were already checked
// for transaction statements when they were loaded; the state checks here
// are a second line of defence for anything that check does not recognise.
func apply(ctx context.Context, conn *pgx.Conn, m loaded) error {
	if m.noTx {
		if _, err := conn.PgConn().Exec(ctx, m.sql).ReadAll(); err != nil {
			return err
		}
		if conn.PgConn().TxStatus() != txIdle {
			_, _ = conn.PgConn().Exec(context.WithoutCancel(ctx), "rollback").ReadAll()
			return fmt.Errorf("%w: the file left a transaction open; nothing was recorded", ErrTransactionControl)
		}
		_, err := conn.Exec(ctx, recordSQL, m.Source, m.Version, m.Name, m.checksum)
		return err
	}
	tx, err := conn.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	// The simple protocol lets one file hold several statements.
	if _, err := conn.PgConn().Exec(ctx, m.sql).ReadAll(); err != nil {
		return err
	}
	if conn.PgConn().TxStatus() != txInTransaction {
		return fmt.Errorf("%w: the file ended the transaction it was running in, so part of it may already be committed", ErrTransactionControl)
	}
	if _, err := tx.Exec(ctx, recordSQL, m.Source, m.Version, m.Name, m.checksum); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Pending returns the migrations that Migrate would apply, without changing
// anything. A server uses it to refuse to start against a database that is
// behind. It reports ErrChanged and ErrOutOfOrder the same way Migrate does.
func Pending(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]Migration, error) {
	files, err := load(sources)
	if err != nil {
		return nil, err
	}
	var tracked bool
	if err := pool.QueryRow(ctx, `select to_regclass('keel.migrations') is not null`).Scan(&tracked); err != nil {
		return nil, fmt.Errorf("pending migrations: %w", err)
	}
	var out []Migration
	for _, src := range sources {
		applied := map[int]appliedRow{}
		if tracked {
			if applied, err = readApplied(ctx, pool, src.Name); err != nil {
				return nil, fmt.Errorf("pending migrations: %w", err)
			}
		}
		pending, err := plan(src.Name, files[src.Name], applied)
		if err != nil {
			return nil, err
		}
		for _, m := range pending {
			out = append(out, m.Migration)
		}
	}
	return out, nil
}

// Ahead returns the migrations the database has that this binary does not
// know: ones numbered above the newest file of their source, applied by a
// newer release. A server logs them at start-up: it is running on a newer
// database than it was built for, which is expected right after going back
// to an earlier release and a mistake at any other time. The names are
// "source/0002_name.sql", in order.
func Ahead(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]string, error) {
	files, err := load(sources)
	if err != nil {
		return nil, err
	}
	var tracked bool
	if err := pool.QueryRow(ctx, `select to_regclass('keel.migrations') is not null`).Scan(&tracked); err != nil {
		return nil, fmt.Errorf("migrations ahead: %w", err)
	}
	if !tracked {
		return nil, nil
	}
	var out []string
	for _, src := range sources {
		applied, err := readApplied(ctx, pool, src.Name)
		if err != nil {
			return nil, fmt.Errorf("migrations ahead: %w", err)
		}
		newest := 0
		for _, m := range files[src.Name] {
			if m.Version > newest {
				newest = m.Version
			}
		}
		var versions []int
		for v := range applied {
			if v > newest {
				versions = append(versions, v)
			}
		}
		sort.Ints(versions)
		for _, v := range versions {
			out = append(out, fmt.Sprintf("%s/%04d_%s.sql", src.Name, v, applied[v].name))
		}
	}
	return out, nil
}
