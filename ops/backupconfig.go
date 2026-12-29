package ops

import (
	"github.com/freddiehdxd/keel/config"
	"github.com/freddiehdxd/keel/storage"
)

// BackupConfig is the backup settings a site reads from its environment.
type BackupConfig struct {
	// Bucket is the private bucket backups are kept in.
	Bucket string
	// Endpoint is the R2 account's S3 address.
	Endpoint string
	// AccessKeyID and SecretAccessKey are an access key that can read and
	// write Bucket. A key of its own, limited to that bucket, is best.
	AccessKeyID     string
	SecretAccessKey config.Secret
	// Retention says which backups are kept.
	Retention Retention
	// PgDumpPath and PgRestorePath are the full paths of pg_dump and
	// pg_restore. Empty means they are looked for on PATH.
	PgDumpPath, PgRestorePath string
	// RestoreURL is the connection the restore check creates its scratch
	// database with. Empty means the site's own.
	RestoreURL config.Secret
}

// LoadBackupConfig reads the backup settings. It returns nil when
// BACKUP_R2_BUCKET is not set, which leaves backups off.
//
//   - BACKUP_R2_BUCKET: the private bucket backups go to. It must not be
//     the site's public bucket.
//   - BACKUP_R2_ENDPOINT, BACKUP_R2_ACCESS_KEY_ID and
//     BACKUP_R2_SECRET_ACCESS_KEY: the account and a key for that bucket.
//     Each defaults to the site's own R2_ENDPOINT, R2_ACCESS_KEY_ID and
//     R2_SECRET_ACCESS_KEY. The key id and its secret are set together.
//   - BACKUP_KEEP_DAILY (default 14) and BACKUP_KEEP_WEEKLY (default 8):
//     how many days and weeks keep a backup. See Retention.
//   - PG_DUMP_PATH and PG_RESTORE_PATH: optional full paths of the two
//     programs, for when they are not on PATH.
//   - BACKUP_RESTORE_DATABASE_URL: optional connection for the restore
//     check, whose user may create databases.
func LoadBackupConfig(l *config.Loader) *BackupConfig {
	bucket := l.String("BACKUP_R2_BUCKET", config.Optional())
	if bucket == "" {
		return nil
	}
	c := &BackupConfig{
		Bucket:        bucket,
		Endpoint:      l.String("BACKUP_R2_ENDPOINT", config.Optional()),
		PgDumpPath:    l.String("PG_DUMP_PATH", config.Optional()),
		PgRestorePath: l.String("PG_RESTORE_PATH", config.Optional()),
		RestoreURL:    l.Secret("BACKUP_RESTORE_DATABASE_URL", config.Optional()),
		Retention:     DefaultRetention(),
	}
	c.Retention.Daily = l.Int("BACKUP_KEEP_DAILY", config.Default("14"))
	c.Retention.Weekly = l.Int("BACKUP_KEEP_WEEKLY", config.Default("8"))
	if c.Retention.Daily < 1 {
		l.Problem("BACKUP_KEEP_DAILY must be 1 or more")
	}
	if c.Retention.Weekly < 0 {
		l.Problem("BACKUP_KEEP_WEEKLY must be 0 or more")
	}

	if c.Endpoint == "" {
		c.Endpoint = l.String("R2_ENDPOINT", config.Optional())
		if c.Endpoint == "" {
			l.Problem("BACKUP_R2_ENDPOINT is required for backups when R2_ENDPOINT is not set")
		}
	}
	id := l.String("BACKUP_R2_ACCESS_KEY_ID", config.Optional())
	secret := l.Secret("BACKUP_R2_SECRET_ACCESS_KEY", config.Optional())
	switch {
	case (id == "") != (secret == ""):
		l.Problem("BACKUP_R2_ACCESS_KEY_ID and BACKUP_R2_SECRET_ACCESS_KEY must be set together or both left empty")
	case id == "":
		id = l.String("R2_ACCESS_KEY_ID", config.Optional())
		secret = l.Secret("R2_SECRET_ACCESS_KEY", config.Optional())
		if id == "" || secret == "" {
			l.Problem("BACKUP_R2_ACCESS_KEY_ID and BACKUP_R2_SECRET_ACCESS_KEY are required for backups when R2_ACCESS_KEY_ID and R2_SECRET_ACCESS_KEY are not set")
		}
	}
	c.AccessKeyID, c.SecretAccessKey = id, secret

	if public := l.String("R2_PUBLIC_BUCKET", config.Optional()); public != "" && public == bucket {
		l.Problem("BACKUP_R2_BUCKET must not be the public bucket (R2_PUBLIC_BUCKET): backups would be readable by anyone")
	}
	if c.RestoreURL != "" {
		if _, err := parseDatabaseURL(c.RestoreURL.Reveal()); err != nil {
			l.Problem("BACKUP_RESTORE_DATABASE_URL must be a URL of the form postgres://user:password@host:port/database")
		}
	}
	if c.Endpoint != "" && c.AccessKeyID != "" && c.SecretAccessKey != "" {
		if _, err := c.Driver(); err != nil {
			// With the key and the bucket present, only the address can
			// be wrong.
			l.Problem("BACKUP_R2_ENDPOINT (or R2_ENDPOINT when it is not set) must be an https address with nothing after the host")
		}
	}
	return c
}

// Driver returns the storage driver for the backup bucket. It does not
// contact R2.
func (c *BackupConfig) Driver() (storage.Driver, error) {
	return storage.NewR2(storage.R2Config{
		Endpoint:        c.Endpoint,
		AccessKeyID:     c.AccessKeyID,
		SecretAccessKey: c.SecretAccessKey,
		Bucket:          c.Bucket,
	})
}

// Options returns the settings as BackupOptions for NewBackups. site names
// the folder the backups are kept under.
func (c *BackupConfig) Options(site string) BackupOptions {
	return BackupOptions{
		Site:          site,
		Retention:     c.Retention,
		PgDumpPath:    c.PgDumpPath,
		PgRestorePath: c.PgRestorePath,
		RestoreURL:    c.RestoreURL,
	}
}
