package ops

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/db"
	"github.com/freddiehdxd/keel/keeltest"
	"github.com/freddiehdxd/keel/storage"
	"github.com/freddiehdxd/keel/storage/s3fake"
)

// logBuffer collects log lines from any goroutine.
type logBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

// newLog returns a logger and the buffer its lines go to.
func newLog() (*slog.Logger, *logBuffer) {
	buf := &logBuffer{}
	return slog.New(slog.NewJSONHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug})), buf
}

// needPGTools skips the test when pg_dump or pg_restore is not installed,
// or fails it when KEEL_TEST_REQUIRE lists pgdump.
func needPGTools(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"pg_dump", "pg_restore"} {
		if _, err := exec.LookPath(tool); err != nil {
			msg := tool + " is not on PATH: this test runs the real PostgreSQL command line tools. Install them (Debian or Ubuntu: postgresql-client; Windows: the PostgreSQL installer's Command Line Tools)."
			if keeltest.Required("pgdump") {
				t.Fatal(msg)
			}
			t.Skip(msg)
		}
	}
}

// fixture is a test's database, stand-in bucket and Backups.
type fixture struct {
	pool    *pgxpool.Pool
	srv     *s3fake.Server
	driver  storage.Driver
	backups *Backups
	logs    *logBuffer
	log     *slog.Logger
	dbURL   string
	// password is the database password, which must never be shown.
	password string
	tempDir  string
}

const testBucket = "site-backups"

// newFixture makes a database with Keel's backup table and a table of the
// site's own holding 2000 rows, a stand-in bucket, and a Backups set up by
// change.
func newFixture(t *testing.T, change func(*BackupOptions)) *fixture {
	t.Helper()
	pool := keeltest.NewDB(t, Migrations)
	ctx := context.Background()
	// The text is random so the dump does not compress to nothing and is
	// uploaded in several pieces.
	if _, err := pool.Exec(ctx, `create table public.notes (id bigint generated always as identity primary key, body text not null);
		insert into public.notes (body) select md5(random()::text) || md5(random()::text) from generate_series(1, 2000)`); err != nil {
		t.Fatal(err)
	}
	f := &fixture{pool: pool, dbURL: keeltest.DatabaseURL(t, pool), tempDir: t.TempDir()}
	u, err := url.Parse(f.dbURL)
	if err != nil {
		t.Fatal(err)
	}
	f.password, _ = u.User.Password()
	if f.password == "" {
		t.Fatal("the test database URL has no password, so these tests cannot check that it stays hidden")
	}

	newFixtureDriver(t, f)
	f.log, f.logs = newLog()
	o := BackupOptions{
		Site:        "Example Site",
		TempDir:     f.tempDir,
		PartSize:    8 << 10,
		HTTPClient:  f.srv.Client(),
		CheckTables: []string{"public.notes"},
		retryPause:  time.Millisecond,
	}
	if change != nil {
		change(&o)
	}
	f.backups = f.open(t, f.dbURL, o)
	// A test that fails half way must not leave a copy of its database on
	// the shared test server.
	t.Cleanup(func() {
		for _, name := range f.scratchLeft(t) {
			if scratchName.MatchString(name) {
				_, _ = f.pool.Exec(context.Background(), `drop database if exists `+name+` with (force)`)
			}
		}
	})
	return f
}

// newFixtureDriver starts the fixture's stand-in bucket and the driver
// that reaches it.
func newFixtureDriver(t *testing.T, f *fixture) {
	t.Helper()
	f.srv = s3fake.New(s3fake.Credentials{AccessKeyID: "backup-key", SecretAccessKey: "backup-secret"}, testBucket)
	t.Cleanup(f.srv.Close)
	f.srv.MinPart = 1 << 10
	d, err := storage.NewR2(storage.R2Config{
		Endpoint: f.srv.URL, AccessKeyID: "backup-key", SecretAccessKey: "backup-secret",
		Bucket: testBucket, HTTPClient: f.srv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	f.driver = d
}

// open returns a Backups for the fixture's database and bucket.
func (f *fixture) open(t *testing.T, dbURL string, o BackupOptions) *Backups {
	t.Helper()
	b, err := NewBackups(f.pool, f.driver, config.Secret(dbURL), f.log, o)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// noSecrets fails the test when the database password or address appears in
// the log or in any of the given errors.
func (f *fixture) noSecrets(t *testing.T, errs ...error) {
	t.Helper()
	texts := map[string]string{"the log": f.logs.String()}
	for _, err := range errs {
		if err != nil {
			texts["an error"] = texts["an error"] + "\n" + err.Error()
			for inner := errors.Unwrap(err); inner != nil; inner = errors.Unwrap(inner) {
				texts["a wrapped error"] = texts["a wrapped error"] + "\n" + inner.Error()
			}
		}
	}
	for where, text := range texts {
		for _, secret := range []string{f.password, f.dbURL, url.QueryEscape(f.password)} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds the database password or address:\n%s", where, text)
			}
		}
	}
}

// rows returns every backup record, oldest first.
func (f *fixture) rows(t *testing.T) []Backup {
	t.Helper()
	list, err := f.backups.List(context.Background(), 500)
	if err != nil {
		t.Fatal(err)
	}
	for i, j := 0, len(list)-1; i < j; i, j = i+1, j-1 {
		list[i], list[j] = list[j], list[i]
	}
	return list
}

// scratchLeft lists the scratch databases that exist for the fixture's
// database.
func (f *fixture) scratchLeft(t *testing.T) []string {
	t.Helper()
	ctx := context.Background()
	var name string
	if err := f.pool.QueryRow(ctx, `select current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	family := scratchFamily(name)
	var left []string
	rows, err := f.pool.Query(ctx, `select datname from pg_database where left(datname, $1) = $2`, len(family), family)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			t.Fatal(err)
		}
		left = append(left, n)
	}
	return left
}

// tempLeft lists what is left in the fixture's temporary folder.
func (f *fixture) tempLeft(t *testing.T) []string {
	t.Helper()
	entries, err := os.ReadDir(f.tempDir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	return names
}

var keyShape = regexp.MustCompile(`^backups/example-site/\d{4}/\d{2}/\d{8}T\d{6}Z-[0-9a-f]{16}\.dump$`)

func TestBackupAndRestoreWithOnePoolConnection(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	cfg := f.pool.Config()
	cfg.MinConns, cfg.MaxConns = 0, 1
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	f.backups.pool = pool
	bk, err := f.backups.Run(ctx)
	if err != nil {
		t.Fatal(err)
	}
	report, err := f.backups.RestoreCheck(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if report.Backup.ID != bk.ID || report.Rows["public.notes"] != 2000 {
		t.Fatalf("unexpected restore report: %+v", report)
	}
	latest, err := f.backups.Latest(ctx)
	if err != nil || latest.CheckedAt.IsZero() {
		t.Fatalf("restore check not recorded: %+v, %v", latest, err)
	}
}

func TestBackupThenRestoreCheck(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx := context.Background()

	if _, err := f.backups.Latest(ctx); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("Latest before any backup: %v, want ErrNoBackup", err)
	}
	if _, err := f.backups.Age(ctx); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("Age before any backup: %v, want ErrNoBackup", err)
	}
	if _, err := f.backups.RestoreCheck(ctx); !errors.Is(err, ErrNoBackup) {
		t.Fatalf("RestoreCheck before any backup: %v, want ErrNoBackup", err)
	}

	bk, err := f.backups.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if bk.Status != StatusOK || bk.Size == 0 || bk.ID == 0 || bk.FinishedAt.IsZero() || bk.Error != "" {
		t.Fatalf("backup = %+v", bk)
	}
	if !keyShape.MatchString(bk.Key) {
		t.Errorf("key = %q, want the shape %s", bk.Key, keyShape)
	}
	data, contentType, ok := f.srv.Object(testBucket, bk.Key)
	if !ok {
		t.Fatalf("the bucket does not hold %s", bk.Key)
	}
	sum := sha256.Sum256(data)
	if int64(len(data)) != bk.Size || hex.EncodeToString(sum[:]) != bk.SHA256 {
		t.Errorf("the stored object is %d bytes with hash %x; the record says %d and %s", len(data), sum, bk.Size, bk.SHA256)
	}
	if !bytes.HasPrefix(data, []byte("PGDMP")) {
		t.Errorf("the stored object is not a custom-format dump")
	}
	if contentType != "application/octet-stream" {
		t.Errorf("content type = %q", contentType)
	}
	// The dump went up in several pieces, none of them the whole file.
	pieces := 0
	for _, r := range f.srv.Requests() {
		if r == "PUT /"+testBucket+"/"+bk.Key {
			pieces++
		}
	}
	if want := int((bk.Size + 8<<10 - 1) / (8 << 10)); pieces != want || pieces < 2 {
		t.Errorf("the dump of %d bytes went up in %d pieces, want %d (and more than one)", bk.Size, pieces, want)
	}
	if n := f.srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left in the bucket", n)
	}
	if left := f.tempLeft(t); len(left) != 0 {
		t.Errorf("files left in the temporary folder: %v", left)
	}

	latest, err := f.backups.Latest(ctx)
	if err != nil || latest.ID != bk.ID || latest.SHA256 != bk.SHA256 || !latest.CheckedAt.IsZero() {
		t.Fatalf("Latest = %+v, %v", latest, err)
	}
	age, err := f.backups.Age(ctx)
	if err != nil || age < 0 || age > time.Minute {
		t.Fatalf("Age = %v, %v", age, err)
	}

	rep, err := f.backups.RestoreCheck(ctx)
	if err != nil {
		t.Fatalf("RestoreCheck: %v", err)
	}
	if rep.Backup.ID != bk.ID {
		t.Errorf("the check restored backup %d, want %d", rep.Backup.ID, bk.ID)
	}
	if !scratchName.MatchString(rep.Database) {
		t.Errorf("scratch database name = %q", rep.Database)
	}
	if rep.Migrations < 1 {
		t.Errorf("migrations in the copy = %d", rep.Migrations)
	}
	// keel.migrations, keel.backups and public.notes.
	if rep.Tables != 3 {
		t.Errorf("tables in the copy = %d, want 3", rep.Tables)
	}
	if rep.Rows["public.notes"] != 2000 {
		t.Errorf("rows of public.notes in the copy = %d, want 2000", rep.Rows["public.notes"])
	}
	// The dump was taken while its own record said "running".
	if rep.Rows["keel.backups"] != 1 || rep.Rows["keel.migrations"] != int64(rep.Migrations) {
		t.Errorf("rows = %v", rep.Rows)
	}
	if rep.Took <= 0 {
		t.Errorf("Took = %v", rep.Took)
	}
	if left := f.scratchLeft(t); len(left) != 0 {
		t.Errorf("scratch databases left behind: %v", left)
	}
	if left := f.tempLeft(t); len(left) != 0 {
		t.Errorf("files left in the temporary folder: %v", left)
	}
	latest, err = f.backups.Latest(ctx)
	if err != nil || latest.CheckedAt.IsZero() {
		t.Errorf("the check was not recorded on the backup: %+v, %v", latest, err)
	}
	if !strings.Contains(f.logs.String(), "backup stored") || !strings.Contains(f.logs.String(), "restore check passed") {
		t.Errorf("the log does not tell the story:\n%s", f.logs.String())
	}
	f.noSecrets(t)
}

func TestAFailingDumpIsRecordedAndUploadsNothing(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx := context.Background()

	// The right database with the wrong password.
	u, _ := url.Parse(f.dbURL)
	u.User = url.UserPassword(u.User.Username(), "wrong-pw-5f1c9a@/x")
	wrong := u.String()
	b := f.open(t, wrong, BackupOptions{TempDir: f.tempDir, HTTPClient: f.srv.Client()})

	bk, err := b.Run(ctx)
	if err == nil {
		t.Fatal("Run succeeded with the wrong password")
	}
	if !strings.Contains(err.Error(), "pg_dump failed") {
		t.Errorf("error = %v", err)
	}
	if bk.Status != StatusFailed || bk.Error == "" || bk.ID == 0 {
		t.Errorf("returned record = %+v", bk)
	}
	rows := f.rows(t)
	if len(rows) != 1 || rows[0].Status != StatusFailed || !strings.Contains(rows[0].Error, "pg_dump failed") || rows[0].FinishedAt.IsZero() || rows[0].Size != 0 {
		t.Fatalf("records = %+v", rows)
	}
	if reqs := f.srv.Requests(); len(reqs) != 0 {
		t.Errorf("the bucket was contacted: %v", reqs)
	}
	if left := f.tempLeft(t); len(left) != 0 {
		t.Errorf("files left in the temporary folder: %v", left)
	}
	if _, err := f.backups.Latest(ctx); !errors.Is(err, ErrNoBackup) {
		t.Errorf("a failed backup counts as the latest: %v", err)
	}
	for _, secret := range []string{"wrong-pw-5f1c9a", wrong, url.QueryEscape("wrong-pw-5f1c9a@/x")} {
		for where, text := range map[string]string{"the error": err.Error(), "the record": rows[0].Error, "the log": f.logs.String()} {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds the password: %s", where, text)
			}
		}
	}
	f.noSecrets(t, err)
}

func TestThePasswordReachesTheToolThroughItsEnvironmentOnly(t *testing.T) {
	f := newFixture(t, nil)
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	report := t.TempDir() + "/report.json"
	t.Setenv(fakeToolEnv, report)
	b := f.open(t, f.dbURL, BackupOptions{TempDir: f.tempDir, HTTPClient: f.srv.Client(), PgDumpPath: self})

	_, err = b.Run(context.Background())
	if err == nil {
		t.Fatal("Run succeeded although the tool failed")
	}
	// The stand-in tool printed the password; none of it may come through.
	if !strings.Contains(err.Error(), "exit code 3") || !strings.Contains(err.Error(), "fake tool: connection failed") || !strings.Contains(err.Error(), "second line") {
		t.Errorf("the error does not carry the tool's own words: %v", err)
	}
	if !strings.Contains(err.Error(), hidden) {
		t.Errorf("the password was not replaced in: %v", err)
	}
	f.noSecrets(t, err)
	rows := f.rows(t)
	if len(rows) != 1 || rows[0].Status != StatusFailed || strings.Contains(rows[0].Error, f.password) {
		t.Fatalf("records = %+v", rows)
	}

	raw, err := os.ReadFile(report)
	if err != nil {
		t.Fatalf("the stand-in tool did not run: %v", err)
	}
	var got fakeToolReport
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got.PGPassword != f.password {
		t.Errorf("the tool's PGPASSWORD was not the database password")
	}
	u, _ := url.Parse(f.dbURL)
	if got.PGHost != u.Hostname() || got.PGUser != u.User.Username() || got.PGDatabase != strings.TrimPrefix(u.Path, "/") {
		t.Errorf("the tool's connection = %+v", got)
	}
	args := strings.Join(got.Args, " ")
	if strings.Contains(args, f.password) || strings.Contains(args, "postgres://") {
		t.Errorf("the command line holds the password or the address: %s", args)
	}
	if len(got.Args) != 3 || got.Args[0] != "--format=custom" || got.Args[1] != "--no-password" || !strings.HasPrefix(got.Args[2], "--file=") {
		t.Errorf("command line = %q", got.Args)
	}
}

func TestAMissingPgDumpIsRecordedWithHowToInstallIt(t *testing.T) {
	f := newFixture(t, func(o *BackupOptions) { o.PgDumpPath = t.TempDir() + "/no-such-pg_dump" })
	_, err := f.backups.Run(context.Background())
	if !errors.Is(err, ErrToolMissing) {
		t.Fatalf("error = %v, want ErrToolMissing", err)
	}
	rows := f.rows(t)
	if len(rows) != 1 || rows[0].Status != StatusFailed || !strings.Contains(rows[0].Error, "PG_DUMP_PATH") {
		t.Fatalf("records = %+v", rows)
	}
	if reqs := f.srv.Requests(); len(reqs) != 0 {
		t.Errorf("the bucket was contacted: %v", reqs)
	}
}

func TestAnUploadThatFailsIsRetriedThenGivenUpCleanly(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx := context.Background()

	// One failure is retried.
	f.srv.FailNextPart(1)
	bk, err := f.backups.Run(ctx)
	if err != nil || bk.Status != StatusOK {
		t.Fatalf("Run with one failing piece: %+v, %v", bk, err)
	}

	// A storage service that keeps failing ends the backup, and leaves
	// neither an object nor an unfinished upload.
	f.srv.FailNextPart(1000)
	bk2, err := f.backups.Run(ctx)
	f.srv.FailNextPart(0)
	if err == nil {
		t.Fatal("Run succeeded although every piece failed")
	}
	if !strings.Contains(err.Error(), "answered 500 to piece 1") {
		t.Errorf("error = %v", err)
	}
	if strings.Contains(err.Error(), "X-Amz-Signature") || strings.Contains(err.Error(), "https://") || strings.Contains(f.logs.String(), "X-Amz-Signature") {
		t.Errorf("a signed link was put in an error or the log: %v", err)
	}
	if _, _, ok := f.srv.Object(testBucket, bk2.Key); ok {
		t.Errorf("the failed backup left an object")
	}
	if n := f.srv.Uploads(); n != 0 {
		t.Errorf("%d unfinished upload(s) left in the bucket", n)
	}
	rows := f.rows(t)
	if len(rows) != 2 || rows[0].Status != StatusOK || rows[1].Status != StatusFailed {
		t.Fatalf("records = %+v", rows)
	}
	latest, err := f.backups.Latest(ctx)
	if err != nil || latest.ID != bk.ID {
		t.Errorf("Latest = %+v, %v; want the good backup", latest, err)
	}
	f.noSecrets(t, err)
}

func TestALinkThatCannotBeReachedIsNotRepeatedInTheError(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	// The stand-in server is closed after the upload is started, so the
	// piece cannot be sent.
	f.backups.driver = closeAfterCreate{Driver: f.driver, srv: f.srv}
	_, err := f.backups.Run(context.Background())
	if err == nil {
		t.Fatal("Run succeeded although the bucket was gone")
	}
	if strings.Contains(err.Error(), "X-Amz-Signature") || strings.Contains(err.Error(), "X-Amz-Credential") {
		t.Errorf("the signed link is in the error: %v", err)
	}
	if strings.Contains(f.logs.String(), "X-Amz-Signature") {
		t.Errorf("the signed link is in the log:\n%s", f.logs.String())
	}
}

// closeAfterCreate is a driver whose storage service goes away as soon as an
// upload has been started.
type closeAfterCreate struct {
	storage.Driver
	srv *s3fake.Server
}

func (c closeAfterCreate) CreateUpload(ctx context.Context, b storage.Bucket, key, contentType string) (string, error) {
	id, err := c.Driver.CreateUpload(ctx, b, key, contentType)
	c.srv.Close()
	return id, err
}

func TestOnlyOneBackupRunsAtATime(t *testing.T) {
	f := newFixture(t, nil)
	ctx := context.Background()
	conn, err := f.pool.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, `select pg_advisory_lock($1)`, backupLockKey); err != nil {
		t.Fatal(err)
	}
	defer conn.Exec(ctx, `select pg_advisory_unlock($1)`, backupLockKey)

	if _, err := f.backups.Run(ctx); !errors.Is(err, ErrBusy) {
		t.Fatalf("Run while another holds the lock: %v, want ErrBusy", err)
	}
	if rows := f.rows(t); len(rows) != 0 {
		t.Errorf("a refused run left a record: %+v", rows)
	}
}

func TestABackupThatDiedIsMarkedFailedByTheNextRun(t *testing.T) {
	f := newFixture(t, func(o *BackupOptions) { o.PgDumpPath = t.TempDir() + "/no-such-pg_dump" })
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, `insert into keel.backups (key, started_at, status) values ('backups/example-site/2026/01/dead.dump', now() - interval '1 day', 'running')`); err != nil {
		t.Fatal(err)
	}
	_, _ = f.backups.Run(ctx)
	rows := f.rows(t)
	if len(rows) != 2 || rows[0].Status != StatusFailed || rows[0].Error != "the backup did not finish" || rows[0].FinishedAt.IsZero() {
		t.Fatalf("records = %+v", rows)
	}
}

func TestOldBackupsAreRemovedAfterAGoodOne(t *testing.T) {
	needPGTools(t)
	now := time.Date(2026, 3, 14, 3, 0, 0, 0, time.UTC)
	f := newFixture(t, func(o *BackupOptions) {
		o.Retention = Retention{Daily: 3, Weekly: 2, Recent: 24 * time.Hour}
		o.now = func() time.Time { return now }
	})
	ctx := context.Background()

	// Nightly backups for 30 days before today, each with its object, and
	// two failed ones: one old enough to forget, one not.
	add := func(key string, at time.Time, status string) {
		t.Helper()
		if status == StatusOK {
			if err := f.driver.Put(ctx, storage.Private, key, "application/octet-stream", []byte("old dump")); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := f.pool.Exec(ctx, `insert into keel.backups (key, size, sha256, started_at, finished_at, status) values ($1, 8, 'x', $2, $2, $3)`, key, at, status); err != nil {
			t.Fatal(err)
		}
	}
	keyFor := func(at time.Time) string { return "backups/example-site/old/" + at.Format("2006-01-02") + ".dump" }
	for i := 1; i <= 30; i++ {
		at := time.Date(2026, 3, 14-i, 2, 0, 0, 0, time.UTC)
		add(keyFor(at), at, StatusOK)
	}
	add("backups/example-site/old/failed-long-ago.dump", now.Add(-100*24*time.Hour), StatusFailed)
	add("backups/example-site/old/failed-last-week.dump", now.Add(-7*24*time.Hour), StatusFailed)

	bk, err := f.backups.Run(ctx)
	if err != nil {
		t.Fatalf("Run: %v", err)
	}

	// Kept: today's, the newest of the 3 newest days (Mar 14, 13, 12), and
	// the newest of the 2 newest weeks: the week of Mar 9 (today's) and the
	// week of Mar 2, whose newest is Sunday Mar 8.
	want := map[string]bool{
		bk.Key: true,
		keyFor(time.Date(2026, 3, 13, 0, 0, 0, 0, time.UTC)): true,
		keyFor(time.Date(2026, 3, 12, 0, 0, 0, 0, time.UTC)): true,
		keyFor(time.Date(2026, 3, 8, 0, 0, 0, 0, time.UTC)):  true,
		"backups/example-site/old/failed-last-week.dump":     true,
	}
	got := map[string]bool{}
	for _, r := range f.rows(t) {
		got[r.Key] = true
		if r.Status == StatusOK {
			if _, _, ok := f.srv.Object(testBucket, r.Key); !ok {
				t.Errorf("%s is recorded but its object is gone", r.Key)
			}
		}
	}
	for k := range want {
		if !got[k] {
			t.Errorf("%s was removed, want it kept", k)
		}
	}
	for k := range got {
		if !want[k] {
			t.Errorf("%s was kept, want it removed", k)
		}
	}
	for i := 1; i <= 30; i++ {
		at := time.Date(2026, 3, 14-i, 2, 0, 0, 0, time.UTC)
		_, _, stored := f.srv.Object(testBucket, keyFor(at))
		if stored != want[keyFor(at)] {
			t.Errorf("object %s: stored = %v, want %v", keyFor(at), stored, want[keyFor(at)])
		}
	}
	if !strings.Contains(f.logs.String(), "old backup removed") {
		t.Errorf("removals were not logged")
	}
}

func TestACorruptedBackupFailsTheRestoreCheck(t *testing.T) {
	needPGTools(t)
	change := map[string]func(data []byte) []byte{
		"a changed byte": func(data []byte) []byte {
			out := append([]byte(nil), data...)
			out[len(out)/2] ^= 0xff
			return out
		},
		"a shorter file": func(data []byte) []byte { return data[:len(data)-10] },
		"a longer file":  func(data []byte) []byte { return append(append([]byte(nil), data...), "extra"...) },
		"a missing file": nil,
	}
	for name, damage := range change {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, nil)
			ctx := context.Background()
			bk, err := f.backups.Run(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if damage == nil {
				if err := f.driver.Delete(ctx, storage.Private, bk.Key); err != nil {
					t.Fatal(err)
				}
			} else {
				data, _, _ := f.srv.Object(testBucket, bk.Key)
				if err := f.driver.Put(ctx, storage.Private, bk.Key, "application/octet-stream", damage(data)); err != nil {
					t.Fatal(err)
				}
			}

			rep, err := f.backups.RestoreCheck(ctx)
			if !errors.Is(err, ErrCorrupt) {
				t.Fatalf("RestoreCheck = %v, want ErrCorrupt", err)
			}
			if rep.Backup.ID != bk.ID {
				t.Errorf("the report does not name the backup: %+v", rep)
			}
			if left := f.scratchLeft(t); len(left) != 0 {
				t.Errorf("scratch databases left behind: %v", left)
			}
			if left := f.tempLeft(t); len(left) != 0 {
				t.Errorf("files left in the temporary folder: %v", left)
			}
			// The backup no longer counts as good, so its age stops
			// hiding the problem.
			if _, err := f.backups.Latest(ctx); !errors.Is(err, ErrNoBackup) {
				t.Errorf("Latest after a corrupt backup was found: %v, want ErrNoBackup", err)
			}
			rows := f.rows(t)
			if len(rows) != 1 || rows[0].Status != StatusFailed || !strings.Contains(rows[0].Error, "restore check") {
				t.Errorf("records = %+v", rows)
			}
			f.noSecrets(t, err)
		})
	}
}

func TestABackupThatCannotBeRestoredFailsTheCheckAndLeavesNoDatabase(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx := context.Background()

	// An object that matches its record but is not a dump: the hash check
	// passes and pg_restore must be the one to refuse it.
	junk := []byte("this is not a dump, however sound its checksum")
	sum := sha256.Sum256(junk)
	key := "backups/example-site/2026/03/junk.dump"
	if err := f.driver.Put(ctx, storage.Private, key, "application/octet-stream", junk); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, `insert into keel.backups (key, size, sha256, started_at, finished_at, status) values ($1, $2, $3, now(), now(), 'ok')`,
		key, len(junk), hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}

	rep, err := f.backups.RestoreCheck(ctx)
	if err == nil {
		t.Fatal("RestoreCheck passed on a file that is not a dump")
	}
	if errors.Is(err, ErrCorrupt) || !strings.Contains(err.Error(), "pg_restore failed") {
		t.Errorf("error = %v, want pg_restore's failure", err)
	}
	if !scratchName.MatchString(rep.Database) {
		t.Errorf("the report does not name the scratch database: %+v", rep)
	}
	if left := f.scratchLeft(t); len(left) != 0 {
		t.Errorf("scratch databases left behind after a failed restore: %v", left)
	}
	if left := f.tempLeft(t); len(left) != 0 {
		t.Errorf("files left in the temporary folder: %v", left)
	}
	latest, err2 := f.backups.Latest(ctx)
	if err2 != nil || !latest.CheckedAt.IsZero() {
		t.Errorf("a failed check was recorded as passed: %+v, %v", latest, err2)
	}
	f.noSecrets(t, err)
}

func TestAMissingTableFailsTheRestoreCheck(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, func(o *BackupOptions) { o.CheckTables = []string{"public.notes", "public.orders"} })
	ctx := context.Background()
	if _, err := f.backups.Run(ctx); err != nil {
		t.Fatal(err)
	}
	_, err := f.backups.RestoreCheck(ctx)
	if err == nil || !strings.Contains(err.Error(), "public.orders") {
		t.Fatalf("RestoreCheck = %v, want a failure that names public.orders", err)
	}
	if left := f.scratchLeft(t); len(left) != 0 {
		t.Errorf("scratch databases left behind: %v", left)
	}

	bad := f.open(t, f.dbURL, BackupOptions{TempDir: f.tempDir, HTTPClient: f.srv.Client(), CheckTables: []string{`public.notes; drop table public.notes`}})
	if _, err := bad.RestoreCheck(ctx); err == nil || !strings.Contains(err.Error(), "schema.table") {
		t.Fatalf("a table name that is not a name was accepted: %v", err)
	}
}

func TestAScratchDatabaseLeftByAKilledCheckIsDropped(t *testing.T) {
	needPGTools(t)
	f := newFixture(t, nil)
	ctx := context.Background()
	if _, err := f.backups.Run(ctx); err != nil {
		t.Fatal(err)
	}
	var name string
	if err := f.pool.QueryRow(ctx, `select current_database()`).Scan(&name); err != nil {
		t.Fatal(err)
	}
	left := scratchFamily(name) + "0123456789ab"
	if _, err := f.pool.Exec(ctx, `create database `+left); err != nil {
		t.Fatal(err)
	}
	// Another site's scratch database on the same server is not ours to
	// drop.
	other := scratchFamily("some-other-site-"+name) + "0123456789ab"
	if _, err := f.pool.Exec(ctx, `create database `+other); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = f.pool.Exec(context.Background(), `drop database if exists `+other+` with (force)`) })

	if _, err := f.backups.RestoreCheck(ctx); err != nil {
		t.Fatalf("RestoreCheck: %v", err)
	}
	if got := f.scratchLeft(t); len(got) != 0 {
		t.Errorf("scratch databases left behind: %v", got)
	}
	var exists bool
	if err := f.pool.QueryRow(ctx, `select exists (select 1 from pg_database where datname = $1)`, other).Scan(&exists); err != nil || !exists {
		t.Errorf("another site's scratch database was dropped (exists=%v, err=%v)", exists, err)
	}
}

func TestOnlyScratchDatabasesAreEverDropped(t *testing.T) {
	for _, name := range []string{"keel_dev", "postgres", "keel_scratch_restore_", "keel_scratch_restore_abcdef12_0123456789ab; drop database x", "keel_scratch_restore_ABCDEF12_0123456789ab", "xkeel_scratch_restore_abcdef12_0123456789ab"} {
		if err := dropScratch(context.Background(), nil, name); err == nil {
			t.Errorf("dropScratch accepted %q", name)
		}
	}
	a, b := scratchFamily("shop"), scratchFamily("blog")
	if a == b || !strings.HasPrefix(a, scratchPrefix) {
		t.Errorf("families: %q and %q", a, b)
	}
	n, err := newScratchName(a)
	if err != nil || !scratchName.MatchString(n) || len(n) > 63 {
		t.Errorf("newScratchName = %q, %v", n, err)
	}
}

func TestBackupsRefuseAnAddressTheyCannotUse(t *testing.T) {
	pool := &pgxpool.Pool{}
	srv := s3fake.New(s3fake.Credentials{AccessKeyID: "k", SecretAccessKey: "s"}, "b")
	defer srv.Close()
	d, err := storage.NewR2(storage.R2Config{Endpoint: srv.URL, AccessKeyID: "k", SecretAccessKey: "s", Bucket: "b"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = NewBackups(pool, d, "host=localhost password=hunter2pw dbname=shop", nil, BackupOptions{})
	if err == nil || strings.Contains(err.Error(), "hunter2pw") {
		t.Fatalf("error = %v", err)
	}
	_, err = NewBackups(pool, d, "postgres://u:p@localhost/shop", nil, BackupOptions{RestoreURL: "not a url hunter2pw"})
	if err == nil || strings.Contains(err.Error(), "hunter2pw") {
		t.Fatalf("error = %v", err)
	}
	if _, err := NewBackups(nil, d, "postgres://u:p@localhost/shop", nil, BackupOptions{}); err == nil {
		t.Fatal("a nil pool was accepted")
	}
	b, err := NewBackups(pool, d, "postgres://u:p@localhost/My_Shop", nil, BackupOptions{})
	if err != nil || b.site != "my-shop" {
		t.Fatalf("site = %v, %v; want the database's name made safe", b, err)
	}
}

func TestABackupBeforeTheTableExistsSaysWhatToDo(t *testing.T) {
	pool := keeltest.NewDB(t) // no migrations applied
	f := &fixture{pool: pool, dbURL: keeltest.DatabaseURL(t, pool), tempDir: t.TempDir()}
	f.log, f.logs = newLog()
	newFixtureDriver(t, f)
	b := f.open(t, f.dbURL, BackupOptions{TempDir: f.tempDir, HTTPClient: f.srv.Client()})
	ctx := context.Background()
	if _, err := b.Run(ctx); !errors.Is(err, ErrNotMigrated) || !strings.Contains(err.Error(), "ops.Migrations") {
		t.Fatalf("Run without the table: %v, want ErrNotMigrated", err)
	}
	if reqs := f.srv.Requests(); len(reqs) != 0 {
		t.Errorf("the bucket was contacted: %v", reqs)
	}

	// The package's migrations can be applied on their own, which is how a
	// deploy backs up before it migrates the rest.
	needPGTools(t)
	if _, err := db.Migrate(ctx, pool, Migrations); err != nil {
		t.Fatal(err)
	}
	if bk, err := b.Run(ctx); err != nil || bk.Status != StatusOK {
		t.Fatalf("Run after applying only this package's migrations: %+v, %v", bk, err)
	}
}
