package ops

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/storage"
)

// The values Backup.Status may have.
const (
	// StatusRunning is a backup being made now.
	StatusRunning = "running"
	// StatusOK is a backup that is stored and whose stored size was
	// confirmed.
	StatusOK = "ok"
	// StatusFailed is a backup that cannot be used. Backup.Error says why.
	StatusFailed = "failed"
)

var (
	// ErrNoBackup means there is no good backup yet.
	ErrNoBackup = errors.New("ops: there is no good backup yet")
	// ErrBusy means another backup, or another restore check, is running
	// against this database right now. Only one of each runs at a time.
	ErrBusy = errors.New("ops: another run is in progress")
	// ErrNotMigrated means the table keel.backups does not exist yet. Apply
	// this package's migrations first. They can be applied on their own,
	// before the rest, which is what a deploy does so that it can take a
	// backup before it migrates: db.Migrate(ctx, pool, ops.Migrations).
	ErrNotMigrated = errors.New("ops: the table keel.backups does not exist; apply ops.Migrations first")
	// ErrCorrupt means the stored copy of a backup is missing or is not the
	// file that was uploaded: its size or its SHA-256 differs.
	ErrCorrupt = errors.New("ops: the stored backup does not match what was uploaded")
)

// Backup is one row of keel.backups: one attempt to back the database up.
type Backup struct {
	// ID is the row's id.
	ID int64
	// Key is where the dump is in the backup bucket.
	Key string
	// Size is the dump's length in bytes.
	Size int64
	// SHA256 is the dump's SHA-256, in hex.
	SHA256 string
	// StartedAt is when the backup began.
	StartedAt time.Time
	// FinishedAt is when it ended. It is zero while the backup is running.
	FinishedAt time.Time
	// Status is StatusRunning, StatusOK or StatusFailed.
	Status string
	// Error says why a failed backup failed. It never holds a password.
	Error string
	// CheckedAt is when a restore check last restored this backup and
	// found it sound. It is zero when that has not happened.
	CheckedAt time.Time
}

// BackupOptions change how backups are made. The zero value works.
type BackupOptions struct {
	// Site names the folder backups are kept under, so several sites can
	// share one bucket. It is reduced to lower-case letters, digits and
	// dashes. Empty means the database's name.
	Site string
	// Retention says which backups are kept. The zero value means
	// DefaultRetention.
	Retention Retention
	// PgDumpPath and PgRestorePath are the full paths of the two programs.
	// Empty means they are looked for on PATH.
	PgDumpPath, PgRestorePath string
	// TempDir is the folder the dump is written to before it is uploaded.
	// It needs room for one whole dump. Empty means the system's temporary
	// folder.
	TempDir string
	// PartSize is the size of the pieces a dump is uploaded in. The default
	// is 64 MiB; R2 needs at least 5 MiB. It is doubled as needed so that
	// no dump takes more than 10000 pieces.
	PartSize int64
	// HTTPClient sends the pieces. Tests use it to reach a stand-in server.
	HTTPClient *http.Client
	// RestoreURL is the connection the restore check uses to create, fill
	// and drop its scratch database. Its user must be allowed to create
	// databases. Empty means the site's own connection.
	RestoreURL config.Secret
	// CheckTables are tables, written "schema.table", whose rows the
	// restore check counts in the restored copy, besides Keel's own. A
	// table that is missing from the copy fails the check.
	CheckTables []string

	// now replaces the clock in tests.
	now func() time.Time
	// retryPause replaces the pause between upload attempts in tests.
	retryPause time.Duration
}

// Backups makes, lists and tests database backups.
type Backups struct {
	pool    *pgxpool.Pool
	driver  storage.Driver
	conn    connection
	restore connection
	// restoreURL is the connection string the restore check opens its own
	// connections with.
	restoreURL config.Secret
	log        *slog.Logger
	o          BackupOptions
	site       string
	client     *http.Client
}

// Advisory lock keys, so only one backup and one restore check run against
// a database at a time. The values are arbitrary but fixed ("keelbak" and
// "keelrst" in ASCII).
const (
	backupLockKey  int64 = 0x6b65656c62616b
	restoreLockKey int64 = 0x6b65656c727374
)

// NewBackups returns a Backups. pool must have had Migrations applied.
// d is the driver for the bucket backups are kept in (see
// BackupConfig.Driver); dumps go to its private bucket. dbURL is the site's
// database address, DATABASE_URL, in URL form: pg_dump is given the same
// database through its environment.
//
// The error names what is wrong and never repeats the address.
func NewBackups(pool *pgxpool.Pool, d storage.Driver, dbURL config.Secret, log *slog.Logger, o BackupOptions) (*Backups, error) {
	if pool == nil || d == nil {
		return nil, errors.New("ops: backups need a database pool and a storage driver")
	}
	conn, err := parseDatabaseURL(dbURL.Reveal())
	if err != nil {
		return nil, err
	}
	restoreURL := o.RestoreURL
	if restoreURL == "" {
		restoreURL = dbURL
	}
	restore, err := parseDatabaseURL(restoreURL.Reveal())
	if err != nil {
		return nil, err
	}
	// Whatever either connection must hide is hidden in every message.
	conn.secrets = append(conn.secrets, restore.secrets...)
	restore.secrets = conn.secrets

	if o.Retention == (Retention{}) {
		o.Retention = DefaultRetention()
	}
	if o.now == nil {
		o.now = time.Now
	}
	if o.retryPause <= 0 {
		o.retryPause = time.Second
	}
	site := o.Site
	if site == "" {
		site = conn.database
	}
	client := o.HTTPClient
	if client == nil {
		client = &http.Client{
			Transport: &http.Transport{
				Proxy:                 http.ProxyFromEnvironment,
				TLSHandshakeTimeout:   10 * time.Second,
				ResponseHeaderTimeout: 2 * time.Minute,
				IdleConnTimeout:       90 * time.Second,
			},
			// A dump is only ever sent to the address the driver signed.
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		}
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Backups{
		pool: pool, driver: d, conn: conn, restore: restore, restoreURL: restoreURL,
		log: log, o: o, site: safeSite(site), client: client,
	}, nil
}

// newKey returns the storage key for a backup started at t:
// backups/<site>/<yyyy>/<mm>/<timestamp>-<random>.dump.
func (b *Backups) newKey(t time.Time) (string, error) {
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return "", err
	}
	t = t.UTC()
	return fmt.Sprintf("backups/%s/%s/%s-%s.dump", b.site, t.Format("2006/01"), t.Format("20060102T150405Z"), hex.EncodeToString(r[:])), nil
}

// lock returns the connection holding the advisory lock. Use it for every
// query until unlock, since it may be the only connection in the pool.
func (b *Backups) lock(ctx context.Context, key int64) (*pgxpool.Conn, func(), error) {
	conn, err := b.pool.Acquire(ctx)
	if err != nil {
		return nil, nil, fmt.Errorf("ops: getting a database connection: %w", err)
	}
	var got bool
	if err := conn.QueryRow(ctx, `select pg_try_advisory_lock($1)`, key).Scan(&got); err != nil {
		conn.Release()
		return nil, nil, fmt.Errorf("ops: taking the lock: %w", err)
	}
	if !got {
		conn.Release()
		return nil, nil, ErrBusy
	}
	return conn, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := conn.Exec(ctx, `select pg_advisory_unlock($1)`, key); err != nil {
			// A connection that still holds the lock must not go back
			// into the pool. Closing it releases the lock.
			_ = conn.Conn().Close(ctx)
		}
		conn.Release()
	}, nil
}

// after returns a context for clean-up work that must still run when ctx
// has been cancelled.
func after(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), d)
}

// Run backs the database up once and returns the backup's record.
//
// It runs pg_dump --format=custom into a file only this user can read, in a
// folder made for this run. The database password reaches pg_dump through
// its environment, never its command line. The dump is uploaded in pieces
// straight from the file, so it is never held in memory, to
// backups/<site>/<yyyy>/<mm>/<timestamp>-<random>.dump in the private
// bucket. The stored size is then checked against the file, the backup is
// recorded in keel.backups with its SHA-256, and backups past the retention
// are removed.
//
// A failure is recorded in keel.backups too, with the reason, and nothing
// is left in the bucket. Only one backup runs at a time; a second call
// returns ErrBusy. Errors and log lines never hold the password.
//
// A deploy that must back up before it migrates applies this package's
// migrations on their own first (db.Migrate(ctx, pool, ops.Migrations)),
// so the table the backup is recorded in exists; without it Run returns
// ErrNotMigrated and touches nothing.
func (b *Backups) Run(ctx context.Context) (Backup, error) {
	bk, err := b.run(ctx)
	if err != nil {
		return bk, b.clean(err)
	}
	return bk, nil
}

// clean returns err with the database password and address removed from
// its text. It still unwraps to err, so errors.Is works.
func (b *Backups) clean(err error) error {
	if err == nil {
		return nil
	}
	msg := b.conn.scrub(err.Error())
	if msg == err.Error() {
		return err
	}
	return scrubbed{msg: msg, err: err}
}

func (b *Backups) run(ctx context.Context) (Backup, error) {
	conn, unlock, err := b.lock(ctx, backupLockKey)
	if err != nil {
		return Backup{}, err
	}
	defer unlock()

	// With the lock held, a row still marked as running belongs to a run
	// that died.
	if _, err := conn.Exec(ctx, `update keel.backups set status = $1, finished_at = now(), error = $2 where status = $3`,
		StatusFailed, "the backup did not finish", StatusRunning); err != nil {
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "42P01" {
			return Backup{}, ErrNotMigrated
		}
		return Backup{}, fmt.Errorf("ops: recording unfinished backups: %w", err)
	}

	started := b.o.now()
	key, err := b.newKey(started)
	if err != nil {
		return Backup{}, err
	}
	bk := Backup{Key: key, StartedAt: started, Status: StatusRunning}
	if err := conn.QueryRow(ctx, `insert into keel.backups (key, started_at, status) values ($1, $2, $3) returning id`,
		key, started, StatusRunning).Scan(&bk.ID); err != nil {
		return Backup{}, fmt.Errorf("ops: recording the backup: %w", err)
	}

	size, sum, err := b.dumpAndUpload(ctx, key)
	if err == nil {
		bk.Size, bk.SHA256, bk.Status, bk.FinishedAt = size, sum, StatusOK, b.o.now()
		recordCtx, cancel := after(ctx, 30*time.Second)
		_, err = conn.Exec(recordCtx, `update keel.backups set status = $1, size = $2, sha256 = $3, finished_at = $4 where id = $5`,
			StatusOK, size, sum, bk.FinishedAt, bk.ID)
		cancel()
		if err != nil {
			// An object nothing points at would never be removed.
			b.remove(ctx, key)
			err = fmt.Errorf("ops: recording the finished backup: %w", err)
		}
	}
	if err != nil {
		msg := b.conn.scrub(err.Error())
		if len(msg) > 1000 {
			msg = msg[:1000]
		}
		bk.Status, bk.Error, bk.FinishedAt = StatusFailed, msg, b.o.now()
		recordCtx, cancel := after(ctx, 30*time.Second)
		if _, recErr := conn.Exec(recordCtx, `update keel.backups set status = $1, error = $2, finished_at = $3 where id = $4`,
			StatusFailed, msg, bk.FinishedAt, bk.ID); recErr != nil {
			b.log.Error("ops: could not record a failed backup", "error", b.conn.scrub(recErr.Error()))
		}
		cancel()
		b.log.Error("ops: the backup failed", "key", key, "error", msg)
		return bk, err
	}

	b.log.Info("ops: backup stored", "key", key, "bytes", size, "sha256", sum,
		"seconds", bk.FinishedAt.Sub(started).Round(time.Millisecond).Seconds())
	if err := b.prune(ctx, conn); err != nil {
		// The backup itself is good; old ones are removed next time.
		b.log.Error("ops: could not remove old backups", "error", b.conn.scrub(err.Error()))
	}
	return bk, nil
}

// scrubbed is an error whose text has had secrets removed. It still
// unwraps to the original, so errors.Is works.
type scrubbed struct {
	msg string
	err error
}

// Error returns the text with secrets removed.
func (e scrubbed) Error() string { return e.msg }

// Unwrap returns the original error.
func (e scrubbed) Unwrap() error { return e.err }

// remove deletes an object, logging a failure. It runs even when ctx has
// been cancelled.
func (b *Backups) remove(ctx context.Context, key string) {
	ctx, cancel := after(ctx, 30*time.Second)
	defer cancel()
	if err := b.driver.Delete(ctx, storage.Private, key); err != nil {
		b.log.Error("ops: could not remove a backup from storage", "key", key, "error", b.conn.scrub(err.Error()))
	}
}

// workDir makes a folder only this user can open, for one run's files. The
// caller removes it.
func (b *Backups) workDir() (string, error) {
	dir, err := os.MkdirTemp(b.o.TempDir, "keel-backup-")
	if err != nil {
		return "", fmt.Errorf("ops: making a temporary folder: %w", err)
	}
	return dir, nil
}

// dumpAndUpload runs pg_dump and stores what it wrote under key. It returns
// the dump's size and SHA-256.
func (b *Backups) dumpAndUpload(ctx context.Context, key string) (size int64, sum string, err error) {
	tool, err := findTool(b.o.PgDumpPath, "pg_dump", "PG_DUMP_PATH")
	if err != nil {
		return 0, "", err
	}
	dir, err := b.workDir()
	if err != nil {
		return 0, "", err
	}
	defer os.RemoveAll(dir)

	// The file is made here, with a name chosen here and owner-only
	// permissions, before pg_dump is told to write to it.
	path := filepath.Join(dir, "database.dump")
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return 0, "", fmt.Errorf("ops: making the dump file: %w", err)
	}
	if err := f.Close(); err != nil {
		return 0, "", fmt.Errorf("ops: making the dump file: %w", err)
	}
	if err := runTool(ctx, tool, b.conn, "--format=custom", "--no-password", "--file="+path); err != nil {
		return 0, "", err
	}

	f, err = os.Open(path)
	if err != nil {
		return 0, "", fmt.Errorf("ops: opening the dump: %w", err)
	}
	defer f.Close()
	h := sha256.New()
	size, err = io.Copy(h, f)
	if err != nil {
		return 0, "", fmt.Errorf("ops: reading the dump: %w", err)
	}
	if size == 0 {
		return 0, "", errors.New("ops: pg_dump wrote an empty file")
	}
	sum = hex.EncodeToString(h.Sum(nil))

	if err := b.upload(ctx, f, size, key); err != nil {
		return 0, "", err
	}
	stored, err := b.driver.Head(ctx, storage.Private, key)
	if err != nil {
		b.remove(ctx, key)
		return 0, "", fmt.Errorf("ops: checking the stored backup: %w", err)
	}
	if stored.Size != size {
		b.remove(ctx, key)
		return 0, "", fmt.Errorf("ops: the stored backup is %d bytes but the dump is %d", stored.Size, size)
	}
	return size, sum, nil
}

// failedRowLife is how long the record of a failed backup is kept.
const failedRowLife = 90 * 24 * time.Hour

// prune removes good backups the retention no longer keeps, and the records
// of failed ones after ninety days.
func (b *Backups) prune(ctx context.Context, conn *pgxpool.Conn) error {
	type row struct {
		id  int64
		key string
		at  time.Time
	}
	read := func(sql string, args ...any) ([]row, error) {
		rows, err := conn.Query(ctx, sql, args...)
		if err != nil {
			return nil, err
		}
		return pgx.CollectRows(rows, func(r pgx.CollectableRow) (row, error) {
			var v row
			err := r.Scan(&v.id, &v.key, &v.at)
			return v, err
		})
	}
	now := b.o.now()
	good, err := read(`select id, key, finished_at from keel.backups where status = $1 and finished_at is not null`, StatusOK)
	if err != nil {
		return err
	}
	times := make([]time.Time, len(good))
	for i, g := range good {
		times[i] = g.at
	}
	var gone []row
	for i, keep := range b.o.Retention.Keep(times, now) {
		if !keep {
			gone = append(gone, good[i])
		}
	}
	old, err := read(`select id, key, started_at from keel.backups where status = $1 and started_at < $2`, StatusFailed, now.Add(-failedRowLife))
	if err != nil {
		return err
	}
	var firstErr error
	for _, g := range append(gone, old...) {
		// The object goes first: a record without an object is harmless,
		// an object without a record would stay for ever. Deleting an
		// object that is not there is not an error.
		if err := b.driver.Delete(ctx, storage.Private, g.key); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		if _, err := conn.Exec(ctx, `delete from keel.backups where id = $1`, g.id); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		b.log.Info("ops: old backup removed", "key", g.key)
	}
	return firstErr
}

const backupColumns = `id, key, size, sha256, started_at, finished_at, status, error, checked_at`

// scanBackup reads one row of backupColumns.
func scanBackup(r pgx.CollectableRow) (Backup, error) {
	var b Backup
	var finished, checked *time.Time
	if err := r.Scan(&b.ID, &b.Key, &b.Size, &b.SHA256, &b.StartedAt, &finished, &b.Status, &b.Error, &checked); err != nil {
		return Backup{}, err
	}
	if finished != nil {
		b.FinishedAt = *finished
	}
	if checked != nil {
		b.CheckedAt = *checked
	}
	return b, nil
}

// Latest returns the newest good backup, or ErrNoBackup.
func (b *Backups) Latest(ctx context.Context) (Backup, error) {
	bk, err := latestBackup(ctx, b.pool)
	return bk, b.clean(err)
}

type backupReader interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}

func latestBackup(ctx context.Context, db backupReader) (Backup, error) {
	rows, err := db.Query(ctx, `select `+backupColumns+` from keel.backups where status = $1 and finished_at is not null order by finished_at desc, id desc limit 1`, StatusOK)
	if err != nil {
		return Backup{}, fmt.Errorf("ops: reading backups: %w", err)
	}
	bk, err := pgx.CollectExactlyOneRow(rows, scanBackup)
	if errors.Is(err, pgx.ErrNoRows) {
		return Backup{}, ErrNoBackup
	}
	if err != nil {
		return Backup{}, fmt.Errorf("ops: reading backups: %w", err)
	}
	return bk, nil
}

// List returns the newest backups of any status, newest first. limit is
// how many, at most 500; zero or less means 50.
func (b *Backups) List(ctx context.Context, limit int) ([]Backup, error) {
	if limit <= 0 {
		limit = 50
	}
	if limit > 500 {
		limit = 500
	}
	rows, err := b.pool.Query(ctx, `select `+backupColumns+` from keel.backups order by started_at desc, id desc limit $1`, limit)
	if err != nil {
		return nil, b.clean(fmt.Errorf("ops: reading backups: %w", err))
	}
	list, err := pgx.CollectRows(rows, scanBackup)
	if err != nil {
		return nil, b.clean(fmt.Errorf("ops: reading backups: %w", err))
	}
	return list, nil
}

// Age returns how long ago the newest good backup finished, or ErrNoBackup
// when there is none. Alerts and metrics use it.
func (b *Backups) Age(ctx context.Context) (time.Duration, error) {
	bk, err := b.Latest(ctx)
	if err != nil {
		return 0, err
	}
	age := b.o.now().Sub(bk.FinishedAt)
	if age < 0 {
		age = 0
	}
	return age, nil
}
