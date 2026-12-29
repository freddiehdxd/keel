// Package ops is what keeps a site running without anyone watching it:
// database backups with a restore test, alerts, and metrics.
//
// # Backups
//
// Backups.Run dumps the database with pg_dump, stores the dump in a private
// bucket and records it in keel.backups. Backups.RestoreCheck proves the
// newest backup can be restored. Run both on a schedule, the backup daily
// and the restore check weekly, and alert when the newest good backup is
// too old (CheckBackupAge).
//
// Backups are not encrypted by Keel before they are uploaded. They rely on
// the bucket being private and on its access key being limited to it.
//
// # Alerts
//
// An Alerter sends an email and, when configured, a signed JSON message to
// a webhook. It has ready hooks for panics in handlers, jobs that were
// given up and missed backups.
//
// # Metrics
//
// Metrics counts requests and serves them, with any gauges the site adds,
// in the Prometheus text format. The page is served to this machine only,
// or to a caller that sends the metrics token.
package ops

import (
	"embed"
	"io/fs"

	"github.com/freddiehdxd/keel/db"
)

//go:embed migrations/*.sql
var migrationFiles embed.FS

// Migrations is the migration source for the table this package owns,
// keel.backups. List it among the sources a site passes to db.Migrate.
var Migrations = db.Source{Name: "keel/ops", FS: mustSub(migrationFiles, "migrations")}

// mustSub returns a subtree of an embedded file system.
func mustSub(fsys fs.FS, dir string) fs.FS {
	sub, err := fs.Sub(fsys, dir)
	if err != nil {
		panic(err)
	}
	return sub
}
