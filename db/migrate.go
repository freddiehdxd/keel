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

// noTransactionDirective, as the first line of a file, makes the file run
// outside a transaction. It is for statements such as CREATE INDEX
// CONCURRENTLY, and such a file should hold a single statement.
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
	highest := 0
	for version, row := range applied {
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
// history checked, before the first file runs.
//
// Applied migrations are recorded in keel.migrations with a checksum. Editing
// or removing an applied file returns ErrChanged; adding a file numbered
// below an applied one returns ErrOutOfOrder. When an error is returned, the
// migrations applied before it are still returned.
func Migrate(ctx context.Context, pool *pgxpool.Pool, sources ...Source) ([]Migration, error) {
	files, err := load(sources)
	if err != nil {
		return nil, err
	}

	conn, err := pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("migrate: %w", err)
	}
	defer conn.Release()

	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, advisoryLockKey); err != nil {
		return nil, fmt.Errorf("migrate: take lock: %w", err)
	}
	defer func() {
		// Release the lock even if ctx was cancelled; if this fails the
		// connection is closed, which also releases a session lock.
		if _, err := conn.Exec(context.WithoutCancel(ctx), `select pg_advisory_unlock($1)`, advisoryLockKey); err != nil {
			_ = conn.Conn().Close(context.WithoutCancel(ctx))
		}
	}()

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
	if _, err := conn.Conn().PgConn().Exec(ctx, bootstrap).ReadAll(); err != nil {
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
		if err := apply(ctx, conn.Conn(), m); err != nil {
			return done, fmt.Errorf("%s: %s: %w", m.Source, m.File(), err)
		}
		done = append(done, m.Migration)
	}
	return done, nil
}

const recordSQL = `insert into keel.migrations (source, version, name, checksum) values ($1, $2, $3, $4)`

// apply runs one migration file and records it.
func apply(ctx context.Context, conn *pgx.Conn, m loaded) error {
	if m.noTx {
		if _, err := conn.PgConn().Exec(ctx, m.sql).ReadAll(); err != nil {
			return err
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
