package ops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/storage"
)

// Report is what a restore check found.
type Report struct {
	// Backup is the backup that was restored.
	Backup Backup
	// Database is the name of the scratch database the backup was restored
	// into. It has been dropped by the time the report is returned.
	Database string
	// Migrations is how many applied migrations the restored copy records.
	Migrations int
	// Tables is how many tables the restored copy holds, outside
	// Postgres's own schemas.
	Tables int
	// Rows is the number of rows in each table that was counted, by
	// "schema.table": every table in the keel schema and the tables named
	// in BackupOptions.CheckTables.
	Rows map[string]int64
	// Took is how long the whole check took.
	Took time.Duration
}

// scratchPrefix starts the name of every scratch database a restore check
// creates. It is the only kind of database this package ever creates or
// drops.
const scratchPrefix = "keel_scratch_restore_"

// scratchName is what a scratch database's name looks like: the prefix,
// eight hex digits that stand for the site's database, and twelve random
// ones.
var scratchName = regexp.MustCompile(`^keel_scratch_restore_[0-9a-f]{8}_[0-9a-f]{12}$`)

// scratchFamily returns the start of the scratch database names that belong
// to the database called name: the prefix and a short hash of the name.
// Two sites on one server get different families, so neither ever touches
// the other's scratch database.
func scratchFamily(name string) string {
	sum := sha256.Sum256([]byte(name))
	return scratchPrefix + hex.EncodeToString(sum[:4]) + "_"
}

// newScratchName returns a fresh scratch database name in family.
func newScratchName(family string) (string, error) {
	var r [6]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	return family + hex.EncodeToString(r[:]), nil
}

// dropScratch drops a scratch database and refuses any other name.
func dropScratch(ctx context.Context, admin *pgx.Conn, name string) error {
	if !scratchName.MatchString(name) {
		return errors.New("ops: refusing to drop a database the restore check did not create")
	}
	_, err := admin.Exec(ctx, "drop database if exists "+pgx.Identifier{name}.Sanitize()+" with (force)")
	return err
}

// tableName is what a table named in BackupOptions.CheckTables must look
// like: schema.table in plain lower-case names.
var tableName = regexp.MustCompile(`^[a-z_][a-z0-9_]*\.[a-z_][a-z0-9_]*$`)

// RestoreCheck proves that the newest good backup can be restored. It is
// the restore test: run it on a schedule, weekly is enough, and after any
// change to how backups are made, so that a bad backup is found before it
// is needed.
//
// It does five things:
//
//  1. Downloads the newest good backup from the bucket and compares its
//     size and SHA-256 with what was recorded when it was made. A copy that
//     is missing or differs fails the check with ErrCorrupt, and the backup
//     is marked as failed so the next alert about backup age counts from
//     the last sound one.
//  2. Creates an empty scratch database on the same server. Its name starts
//     with keel_scratch_restore_ and ends in random characters, so it can
//     never be mistaken for a real database, and nothing else is ever
//     created or dropped.
//  3. Restores the backup into it with pg_restore, stopping at the first
//     error.
//  4. Checks the copy: the migrations table must be there, and the rows of
//     every table in the keel schema, and of the tables the site names in
//     BackupOptions.CheckTables, are counted into the report.
//  5. Drops the scratch database, also when a step before it failed. A
//     scratch database left by a run that was killed is dropped by the
//     next run.
//
// The site's own database is only read. The database user needs the right
// to create databases (ALTER ROLE <user> CREATEDB); give
// BackupOptions.RestoreURL a separate user for that if the site's own user
// should not have it. pg_restore must be installed, in the same version as
// pg_dump or newer.
//
// To restore for real after a disaster, do by hand what this does: download
// the newest object under backups/<site>/ from the bucket, create an empty
// database, and run
//
//	pg_restore --no-owner --exit-on-error --dbname=<database> <file>
//
// then point the site at it.
//
// Only one restore check runs at a time; a second call returns ErrBusy.
func (b *Backups) RestoreCheck(ctx context.Context) (Report, error) {
	rep, err := b.restoreCheck(ctx)
	if err != nil {
		err = b.clean(err)
		b.log.Error("ops: the restore check failed", "key", rep.Backup.Key, "error", err.Error())
		return rep, err
	}
	b.log.Info("ops: restore check passed", "key", rep.Backup.Key, "tables", rep.Tables,
		"migrations", rep.Migrations, "seconds", rep.Took.Round(time.Millisecond).Seconds())
	return rep, nil
}

func (b *Backups) restoreCheck(ctx context.Context) (rep Report, err error) {
	began := time.Now()
	for _, t := range b.o.CheckTables {
		if !tableName.MatchString(t) {
			return rep, errors.New("ops: a table to check must be written schema.table in lower-case letters, digits and underscores")
		}
	}
	tool, err := findTool(b.o.PgRestorePath, "pg_restore", "PG_RESTORE_PATH")
	if err != nil {
		return rep, err
	}
	conn, unlock, err := b.lock(ctx, restoreLockKey)
	if err != nil {
		return rep, err
	}
	defer unlock()

	bk, err := latestBackup(ctx, conn)
	if err != nil {
		return rep, err
	}
	rep.Backup = bk

	dir, err := b.workDir()
	if err != nil {
		return rep, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "database.dump")
	if err := b.download(ctx, bk, path); err != nil {
		if errors.Is(err, ErrCorrupt) {
			markCtx, cancel := after(ctx, 30*time.Second)
			defer cancel()
			if _, markErr := conn.Exec(markCtx, `update keel.backups set status = $1, error = $2 where id = $3 and status = $4`,
				StatusFailed, "restore check: the stored copy is missing or does not match the recorded size and SHA-256", bk.ID, StatusOK); markErr != nil {
				b.log.Error("ops: could not mark a corrupt backup", "key", bk.Key, "error", b.conn.scrub(markErr.Error()))
			}
		}
		return rep, err
	}

	var siteDB string
	if err := conn.QueryRow(ctx, `select current_database()`).Scan(&siteDB); err != nil {
		return rep, fmt.Errorf("ops: reading the database's name: %w", err)
	}
	family := scratchFamily(siteDB)

	adminCfg, err := pgx.ParseConfig(b.restoreURL.Reveal())
	if err != nil {
		// The parser's message can echo parts of the address.
		return rep, errBadDatabaseURL
	}
	admin, err := pgx.ConnectConfig(ctx, adminCfg)
	if err != nil {
		return rep, errors.New("ops: connecting to create the scratch database: " + db.DescribeConnectError(err))
	}
	defer admin.Close(context.WithoutCancel(ctx))

	// With the lock held, any scratch database of this site is left over
	// from a run that was killed.
	stale, err := scratchDatabases(ctx, admin, family)
	if err != nil {
		return rep, fmt.Errorf("ops: looking for scratch databases: %w", err)
	}
	for _, name := range stale {
		if err := dropScratch(ctx, admin, name); err != nil {
			return rep, fmt.Errorf("ops: dropping a scratch database left by an earlier run: %w", err)
		}
		b.log.Warn("ops: dropped a scratch database left by an earlier restore check", "database", name)
	}

	name, err := newScratchName(family)
	if err != nil {
		return rep, err
	}
	rep.Database = name
	// template0 is the empty database Postgres ships, so nothing a server
	// adds to new databases can clash with what the backup restores.
	if _, err := admin.Exec(ctx, "create database "+pgx.Identifier{name}.Sanitize()+" template template0"); err != nil {
		return rep, fmt.Errorf("ops: creating the scratch database (the database user needs the right to create databases: ALTER ROLE <user> CREATEDB): %w", err)
	}
	defer func() {
		dropCtx, cancel := after(ctx, time.Minute)
		defer cancel()
		if dropErr := dropScratch(dropCtx, admin, name); dropErr != nil {
			b.log.Error("ops: could not drop the scratch database; the next restore check will", "database", name, "error", b.conn.scrub(dropErr.Error()))
			if err == nil {
				err = fmt.Errorf("ops: dropping the scratch database: %w", dropErr)
			}
		}
	}()

	if err := runTool(ctx, tool, b.restore, "--dbname="+name, "--no-owner", "--no-privileges", "--exit-on-error", "--no-password", path); err != nil {
		return rep, err
	}

	checkCfg := adminCfg.Copy()
	checkCfg.Database = name
	check, err := pgx.ConnectConfig(ctx, checkCfg)
	if err != nil {
		return rep, errors.New("ops: connecting to the restored copy: " + db.DescribeConnectError(err))
	}
	// The connection must be closed before the database can be dropped
	// without force; deferred calls run in reverse order, so it is.
	defer check.Close(context.WithoutCancel(ctx))
	if err := b.inspect(ctx, check, &rep); err != nil {
		return rep, err
	}

	if _, err := conn.Exec(ctx, `update keel.backups set checked_at = now() where id = $1`, bk.ID); err != nil {
		return rep, fmt.Errorf("ops: recording the restore check: %w", err)
	}
	rep.Took = time.Since(began)
	return rep, nil
}

// download fetches a backup into path and compares it with its record. It
// returns an error wrapping ErrCorrupt when the stored copy is missing or
// differs.
func (b *Backups) download(ctx context.Context, bk Backup, path string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fmt.Errorf("ops: making the download file: %w", err)
	}
	defer f.Close()
	body, err := b.driver.Read(ctx, storage.Private, bk.Key, 0, -1)
	if errors.Is(err, storage.ErrNotFound) {
		return fmt.Errorf("%w: it is not in the bucket", ErrCorrupt)
	}
	if err != nil {
		return fmt.Errorf("ops: downloading the backup: %w", err)
	}
	defer body.Close()
	h := sha256.New()
	// One byte more than expected is enough to know the size is wrong,
	// without filling the disk with an object that is not the backup.
	n, err := io.Copy(io.MultiWriter(f, h), io.LimitReader(body, bk.Size+1))
	if err != nil {
		return fmt.Errorf("ops: downloading the backup: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("ops: writing the downloaded backup: %w", err)
	}
	if n != bk.Size {
		return fmt.Errorf("%w: its size differs", ErrCorrupt)
	}
	if sum := hex.EncodeToString(h.Sum(nil)); sum != bk.SHA256 {
		return fmt.Errorf("%w: its SHA-256 differs", ErrCorrupt)
	}
	return nil
}

// scratchDatabases lists the scratch databases in family.
func scratchDatabases(ctx context.Context, admin *pgx.Conn, family string) ([]string, error) {
	rows, err := admin.Query(ctx, `select datname from pg_database where left(datname, $1) = $2 order by datname`, len(family), family)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	var out []string
	for _, n := range names {
		if scratchName.MatchString(n) {
			out = append(out, n)
		}
	}
	return out, nil
}

// maxCountedTables bounds how many tables of the keel schema are counted.
const maxCountedTables = 100

// inspect checks the restored copy and fills the report.
func (b *Backups) inspect(ctx context.Context, c *pgx.Conn, rep *Report) error {
	var hasMigrations bool
	if err := c.QueryRow(ctx, `select to_regclass('keel.migrations') is not null`).Scan(&hasMigrations); err != nil {
		return fmt.Errorf("ops: checking the restored copy: %w", err)
	}
	if !hasMigrations {
		return errors.New("ops: the restored copy has no migrations table (keel.migrations), so it is not a backup of this site")
	}
	if err := c.QueryRow(ctx, `select count(*) from keel.migrations`).Scan(&rep.Migrations); err != nil {
		return fmt.Errorf("ops: checking the restored copy: %w", err)
	}
	if err := c.QueryRow(ctx, `select count(*) from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r', 'p') and n.nspname <> 'information_schema' and n.nspname !~ '^pg_'`).Scan(&rep.Tables); err != nil {
		return fmt.Errorf("ops: checking the restored copy: %w", err)
	}

	rows, err := c.Query(ctx, `select c.relname from pg_class c join pg_namespace n on n.oid = c.relnamespace
		where c.relkind in ('r', 'p') and n.nspname = 'keel' order by c.relname limit $1`, maxCountedTables)
	if err != nil {
		return fmt.Errorf("ops: checking the restored copy: %w", err)
	}
	keelTables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return fmt.Errorf("ops: checking the restored copy: %w", err)
	}
	tables := make([]pgx.Identifier, 0, len(keelTables)+len(b.o.CheckTables))
	for _, t := range keelTables {
		tables = append(tables, pgx.Identifier{"keel", t})
	}
	for _, t := range b.o.CheckTables {
		schema, table, _ := strings.Cut(t, ".")
		tables = append(tables, pgx.Identifier{schema, table})
	}
	rep.Rows = make(map[string]int64, len(tables))
	for _, id := range tables {
		var n int64
		// The names come from the catalog or from the site's code, were
		// checked against a pattern, and are quoted as identifiers.
		if err := c.QueryRow(ctx, "select count(*) from "+id.Sanitize()).Scan(&n); err != nil {
			return fmt.Errorf("ops: counting the rows of %s in the restored copy: %w", strings.Join(id, "."), err)
		}
		rep.Rows[strings.Join(id, ".")] = n
	}
	return nil
}
