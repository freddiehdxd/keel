package ops

import (
	"strings"
	"testing"
	"time"

	"github.com/freddiehdxd/keel/config"
)

// loaderFor returns a Loader that reads from a map.
func loaderFor(env map[string]string) *config.Loader {
	return config.NewLoaderFrom(func(k string) (string, bool) {
		v, ok := env[k]
		return v, ok
	})
}

func TestBackupsAreOffWithoutABucket(t *testing.T) {
	l := loaderFor(map[string]string{"R2_ENDPOINT": "https://acct.r2.cloudflarestorage.com"})
	if c := LoadBackupConfig(l); c != nil {
		t.Fatalf("config = %+v, want nil", c)
	}
	if err := l.Err(); err != nil {
		t.Fatalf("problems with backups off: %v", err)
	}
}

func TestBackupSettingsDefaultToTheSitesR2Account(t *testing.T) {
	l := loaderFor(map[string]string{
		"BACKUP_R2_BUCKET":     "site-backups",
		"R2_ENDPOINT":          "https://acct.r2.cloudflarestorage.com",
		"R2_ACCESS_KEY_ID":     "site-key",
		"R2_SECRET_ACCESS_KEY": "site-secret",
		"R2_BUCKET":            "site-files",
	})
	c := LoadBackupConfig(l)
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	if c == nil || c.Bucket != "site-backups" || c.Endpoint != "https://acct.r2.cloudflarestorage.com" ||
		c.AccessKeyID != "site-key" || c.SecretAccessKey.Reveal() != "site-secret" {
		t.Fatalf("config = %+v", c)
	}
	if c.Retention != (Retention{Daily: 14, Weekly: 8, Recent: 48 * time.Hour}) {
		t.Errorf("retention = %+v", c.Retention)
	}
	if _, err := c.Driver(); err != nil {
		t.Errorf("Driver: %v", err)
	}
	if o := c.Options("shop"); o.Site != "shop" || o.Retention != c.Retention {
		t.Errorf("Options = %+v", o)
	}
}

func TestBackupSettingsOfTheirOwn(t *testing.T) {
	l := loaderFor(map[string]string{
		"BACKUP_R2_BUCKET":            "site-backups",
		"BACKUP_R2_ENDPOINT":          "https://other.r2.cloudflarestorage.com",
		"BACKUP_R2_ACCESS_KEY_ID":     "backup-key",
		"BACKUP_R2_SECRET_ACCESS_KEY": "backup-secret",
		"BACKUP_KEEP_DAILY":           "30",
		"BACKUP_KEEP_WEEKLY":          "0",
		"PG_DUMP_PATH":                "/usr/lib/postgresql/17/bin/pg_dump",
		"PG_RESTORE_PATH":             "/usr/lib/postgresql/17/bin/pg_restore",
		"BACKUP_RESTORE_DATABASE_URL": "postgres://maint:pw@localhost/postgres",
		"R2_ENDPOINT":                 "https://acct.r2.cloudflarestorage.com",
		"R2_ACCESS_KEY_ID":            "site-key",
		"R2_SECRET_ACCESS_KEY":        "site-secret",
	})
	c := LoadBackupConfig(l)
	if err := l.Err(); err != nil {
		t.Fatal(err)
	}
	if c.Endpoint != "https://other.r2.cloudflarestorage.com" || c.AccessKeyID != "backup-key" || c.SecretAccessKey.Reveal() != "backup-secret" {
		t.Fatalf("config = %+v", c)
	}
	if c.Retention.Daily != 30 || c.Retention.Weekly != 0 || c.Retention.Recent != 48*time.Hour {
		t.Errorf("retention = %+v", c.Retention)
	}
	o := c.Options("shop")
	if o.PgDumpPath != "/usr/lib/postgresql/17/bin/pg_dump" || o.PgRestorePath != "/usr/lib/postgresql/17/bin/pg_restore" || o.RestoreURL.Reveal() != "postgres://maint:pw@localhost/postgres" {
		t.Errorf("Options = %+v", o)
	}
}

func TestBackupSettingProblemsAreNamed(t *testing.T) {
	base := func() map[string]string {
		return map[string]string{
			"BACKUP_R2_BUCKET":     "site-backups",
			"R2_ENDPOINT":          "https://acct.r2.cloudflarestorage.com",
			"R2_ACCESS_KEY_ID":     "site-key",
			"R2_SECRET_ACCESS_KEY": "site-secret-value",
		}
	}
	tests := []struct {
		name   string
		change func(map[string]string)
		want   string
	}{
		{"no endpoint anywhere", func(e map[string]string) { delete(e, "R2_ENDPOINT") }, "BACKUP_R2_ENDPOINT"},
		{"no key anywhere", func(e map[string]string) { delete(e, "R2_ACCESS_KEY_ID") }, "BACKUP_R2_ACCESS_KEY_ID"},
		{"a key id without its secret", func(e map[string]string) { e["BACKUP_R2_ACCESS_KEY_ID"] = "backup-key" }, "must be set together"},
		{"a secret without its key id", func(e map[string]string) { e["BACKUP_R2_SECRET_ACCESS_KEY"] = "backup-secret-value" }, "must be set together"},
		{"the public bucket", func(e map[string]string) { e["R2_PUBLIC_BUCKET"] = "site-backups" }, "must not be the public bucket"},
		{"a plain http endpoint", func(e map[string]string) { e["BACKUP_R2_ENDPOINT"] = "http://acct.r2.cloudflarestorage.com" }, "BACKUP_R2_ENDPOINT"},
		{"no daily backups kept", func(e map[string]string) { e["BACKUP_KEEP_DAILY"] = "0" }, "BACKUP_KEEP_DAILY"},
		{"a negative number of weeks", func(e map[string]string) { e["BACKUP_KEEP_WEEKLY"] = "-1" }, "BACKUP_KEEP_WEEKLY"},
		{"a restore address that is not a URL", func(e map[string]string) { e["BACKUP_RESTORE_DATABASE_URL"] = "host=x password=restore-secret-value" }, "BACKUP_RESTORE_DATABASE_URL"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			env := base()
			tc.change(env)
			l := loaderFor(env)
			LoadBackupConfig(l)
			err := l.Err()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("problems = %v, want one that mentions %q", err, tc.want)
			}
			for _, secret := range []string{"site-secret-value", "backup-secret-value", "restore-secret-value"} {
				if strings.Contains(err.Error(), secret) {
					t.Errorf("the problem repeats a secret: %v", err)
				}
			}
		})
	}
}
